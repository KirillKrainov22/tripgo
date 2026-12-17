package server_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
	"github.com/KirillKrainov22/tripgo/internal/grpc/server"
)

func TestMethodsAndErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code codes.Code
	}{
		{"success", nil, codes.OK}, {panicCaseName, nil, codes.Internal}, {"validation", trip.NewValidationError("bad input"), codes.InvalidArgument}, {"missing", trip.ErrTripNotFound, codes.NotFound}, {"completed", trip.ErrTripCompleted, codes.FailedPrecondition}, {"busy", trip.ErrDriverBusy, codes.AlreadyExists}, {"internal", errors.New("secret database detail"), codes.Internal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resultError := func() error {
				if tc.name == panicCaseName {
					panic("handler panic")
				}
				return tc.err
			}
			handlers := server.Handlers{
				Create: func(context.Context, *pb.CreateTripRequest) (*pb.Trip, error) { return &pb.Trip{}, resultError() },
				Get:    func(context.Context, *pb.GetTripRequest) (*pb.Trip, error) { return &pb.Trip{}, resultError() },
				Finish: func(context.Context, *pb.FinishTripRequest) (*pb.Trip, error) { return &pb.Trip{}, resultError() },
				AddPosition: func(context.Context, *pb.AddPositionRequest) (*pb.Position, error) {
					return &pb.Position{}, resultError()
				},
				ListPositions: func(context.Context, *pb.ListPositionsRequest) (*pb.ListPositionsResponse, error) {
					return &pb.ListPositionsResponse{}, resultError()
				},
			}
			srv, err := server.New(handlers, slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewMeterProvider().Meter("test"), tracenoop.NewTracerProvider())
			if err != nil {
				t.Fatal(err)
			}
			listener := bufconn.Listen(1 << 20)
			defer srv.GracefulStop()
			go func() { _ = srv.Serve(listener) }()
			conn, err := grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			healthClient := healthpb.NewHealthClient(conn)
			healthCtx, healthCancel := context.WithTimeout(context.Background(), time.Second)
			_, healthErr := healthClient.Check(healthCtx, &healthpb.HealthCheckRequest{Service: "unknown-service"})
			healthCancel()
			if status.Code(healthErr) != codes.NotFound {
				t.Fatalf("health protocol status changed: %v", healthErr)
			}
			client := pb.NewTripServiceClient(conn)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			calls := []func() error{
				func() error { _, err := client.CreateTrip(ctx, &pb.CreateTripRequest{}); return err },
				func() error { _, err := client.GetTrip(ctx, &pb.GetTripRequest{}); return err },
				func() error { _, err := client.FinishTrip(ctx, &pb.FinishTripRequest{}); return err },
				func() error { _, err := client.AddPosition(ctx, &pb.AddPositionRequest{}); return err },
				func() error { _, err := client.ListPositions(ctx, &pb.ListPositionsRequest{}); return err },
			}
			for i, call := range calls {
				err := call()
				if status.Code(err) != tc.code {
					t.Fatalf("method %d: %v", i, err)
				}
				if tc.code == codes.Internal && status.Convert(err).Message() != "internal error" {
					t.Fatal("internal details leaked")
				}
			}
		})
	}
}
