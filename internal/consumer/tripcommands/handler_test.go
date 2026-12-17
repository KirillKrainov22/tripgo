package tripcommands_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"

	"github.com/KirillKrainov22/tripgo/internal/consumer/tripcommands"
)

const dlqResult = "dlq"

func validCommand() []byte {
	return []byte(`{"command_id":"3a7c1e55-2f90-4b6d-9a11-6d4e0f2b8c73","user_id":"5cb72c04-7650-45c9-a79b-bcdba0631e0c","driver_id":"8860b315-ec86-42eb-a17c-7c163d721ff5","start_point":{"latitude":0,"longitude":0},"end_point":{"latitude":1,"longitude":1},"price":0,"issued_at":"2026-08-24T12:00:00Z","future_field":true}`)
}

func TestCommandOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      []byte
		duplicate bool
		failure   error
		result    string
	}{
		{"success", validCommand(), false, nil, "ok"}, {"duplicate", validCommand(), true, nil, "duplicate"}, {"business error", validCommand(), false, errors.New("driver busy"), dlqResult}, {"invalid JSON", []byte(`{`), false, nil, dlqResult}, {"missing fields", []byte(`{}`), false, nil, dlqResult},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			c := NewMockcreator(ctrl)
			p := NewMockpublisher(ctrl)
			m := NewMockmetrics(ctrl)
			if tc.name != "invalid JSON" && tc.name != "missing fields" {
				c.EXPECT().Create(gomock.Any(), gomock.Any(), gomock.Any()).Return(tc.duplicate, tc.failure)
			}
			m.EXPECT().Consumed(gomock.Any(), tc.result)
			var published *kgo.Record
			if tc.result == dlqResult {
				p.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, record *kgo.Record) error { published = record; return nil })
			}

			h := tripcommands.New(c, p, dlqResult, m, slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewTracerProvider())
			original := &kgo.Record{Topic: "commands", Partition: 2, Offset: 13, Key: []byte("driver"), Value: tc.body, Headers: []kgo.RecordHeader{{Key: "original", Value: []byte("yes")}}}
			if err := h.Handle(context.Background(), original); err != nil {
				t.Fatal(err)
			}
			if tc.result == dlqResult {
				if published == nil || string(published.Value) != string(original.Value) || string(published.Key) != "driver" {
					t.Fatal("DLQ must preserve payload and key")
				}
				headers := map[string]string{}
				for _, header := range published.Headers {
					headers[header.Key] = string(header.Value)
				}
				for _, name := range []string{"original", "dlq.reason", "dlq.error", "dlq.original_topic", "dlq.original_partition", "dlq.original_offset", "dlq.occurred_at"} {
					if headers[name] == "" {
						t.Fatalf("missing %s", name)
					}
				}
			}
		})
	}
}

func TestDLQFailureIsNotAcknowledged(t *testing.T) {
	ctrl := gomock.NewController(t)
	creator, publisher, metrics := NewMockcreator(ctrl), NewMockpublisher(ctrl), NewMockmetrics(ctrl)
	var output bytes.Buffer
	publisher.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, *kgo.Record) error {
		if output.Len() != 0 {
			t.Fatal("DLQ success was logged before broker acknowledgement")
		}
		return errors.New("broker unavailable")
	})
	h := tripcommands.New(creator, publisher, dlqResult, metrics, slog.New(slog.NewJSONHandler(&output, nil)), noop.NewTracerProvider())
	err := h.Handle(context.Background(), &kgo.Record{Value: []byte("bad")})
	if err == nil {
		t.Fatal("DLQ failure must be returned")
	}
	if output.Len() != 0 {
		t.Fatal("failed DLQ publication was logged as sent")
	}
	// Only the already formed DLQ message is retried, not the command.
	publisher.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, *kgo.Record) error {
		if output.Len() != 0 {
			t.Fatal("DLQ retry was logged before acknowledgement")
		}
		return nil
	})
	metrics.EXPECT().Consumed(gomock.Any(), dlqResult)
	delivery, ok := err.(interface{ Retry(context.Context) error })
	if !ok {
		t.Fatal("DLQ delivery cannot be resumed")
	}
	if err := delivery.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Count(output.String(), "command sent to DLQ") != 1 || !strings.Contains(output.String(), `"level":"ERROR"`) {
		t.Fatalf("unexpected DLQ log: %s", output.String())
	}
}
