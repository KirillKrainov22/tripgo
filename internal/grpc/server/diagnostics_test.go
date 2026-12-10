package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric/noop"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
	"github.com/KirillKrainov22/tripgo/internal/grpc/server"
)

const panicCaseName = "panic"

func TestFailureDiagnostics(t *testing.T) {
	for _, panics := range []bool{false, true} {
		t.Run(map[bool]string{false: "error", true: panicCaseName}[panics], func(t *testing.T) {
			var output bytes.Buffer
			recorder := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			t.Cleanup(func() {
				if err := tp.Shutdown(context.Background()); err != nil {
					t.Error(err)
				}
			})
			srv, err := server.New(server.Handlers{Get: func(context.Context, *pb.GetTripRequest) (*pb.Trip, error) {
				if panics {
					panic("private panic detail")
				}
				return nil, errors.New("private SQL detail")
			}}, slog.New(slog.NewJSONHandler(&output, nil)), noop.NewMeterProvider().Meter("test"), tp)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(srv.GracefulStop)
			listener := bufconn.Listen(1 << 20)
			go func() { _ = srv.Serve(listener) }()
			conn, err := grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, err = pb.NewTripServiceClient(conn).GetTrip(ctx, &pb.GetTripRequest{})
			if status.Code(err) != codes.Internal || status.Convert(err).Message() != "internal error" {
				t.Fatalf("private error leaked: %v", err)
			}
			spans := recorder.Ended()
			if len(spans) != 1 || spans[0].Status().Code != otelcodes.Error {
				t.Fatalf("gRPC span not marked as failed: %+v", spans)
			}
			events := spans[0].Events()
			if len(events) != 1 || events[0].Name != "exception" {
				t.Fatalf("missing error event: %+v", events)
			}
			if panics {
				found := false
				for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
					var fields map[string]any
					if err := json.Unmarshal([]byte(line), &fields); err != nil {
						t.Fatal(err)
					}
					if fields["msg"] == "gRPC handler panic" {
						stack, ok := fields["stack"].(string)
						if !ok || !strings.Contains(stack, "runtime/debug.Stack") {
							t.Fatal("panic stack missing from logs")
						}
						found = true
					}
				}
				if !found {
					t.Fatal("panic log missing")
				}
			}
		})
	}
}
