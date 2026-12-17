package telemetry_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/KirillKrainov22/tripgo/internal/infra/telemetry"
)

func TestLogsIncludeTraceFields(t *testing.T) {
	for _, withSpan := range []bool{false, true} {
		var output bytes.Buffer
		logger := telemetry.NewLogger(&output, slog.LevelInfo)
		ctx := context.Background()
		if withSpan {
			ctx = trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}}))
		}
		logger.InfoContext(ctx, "test")
		var fields map[string]any
		if err := json.Unmarshal(output.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"time", "level", "msg", "service", "trace_id", "span_id"} {
			if _, ok := fields[key]; !ok {
				t.Fatalf("missing field %s", key)
			}
		}
		if withSpan && (fields["trace_id"] == "" || fields["span_id"] == "") {
			t.Fatal("valid trace context lost")
		}
	}
}
