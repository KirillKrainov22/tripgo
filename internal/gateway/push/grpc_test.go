package push_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/KirillKrainov22/tripgo/internal/gateway/push"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/push/v1"
)

type pushServer struct {
	pb.UnimplementedPushServiceServer
	code  codes.Code
	calls chan *pb.SendPushRequest
}

func (s *pushServer) SendPush(ctx context.Context, r *pb.SendPushRequest) (*pb.SendPushResponse, error) {
	s.calls <- r
	if s.code == codes.DeadlineExceeded {
		<-ctx.Done()
		return nil, status.Error(codes.DeadlineExceeded, "timeout")
	}
	return &pb.SendPushResponse{}, status.Error(s.code, "push result")
}

func TestGRPCGateway(t *testing.T) {
	for _, code := range []codes.Code{codes.OK, codes.Unavailable, codes.ResourceExhausted, codes.DeadlineExceeded} {
		t.Run(code.String(), func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			srv := grpc.NewServer()
			stub := &pushServer{code: code, calls: make(chan *pb.SendPushRequest, 2)}
			pb.RegisterPushServiceServer(srv, stub)
			go func() { _ = srv.Serve(listener) }()
			defer srv.GracefulStop()
			client, err := push.NewGRPC(listener.Addr().String(), 100*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewMeterProvider().Meter("test"), tracenoop.NewTracerProvider())
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			tripID, driverID := uuid.New(), uuid.New()
			for range 2 {
				err = client.RequestPosition(context.Background(), tripID, driverID)
				if status.Code(err) != code {
					t.Fatalf("want %v, got %v", code, err)
				}
			}
			first, second := <-stub.calls, <-stub.calls
			if first.RequestId == second.RequestId || first.RecipientId != driverID.String() || first.Data["trip_id"] != tripID.String() || first.Kind != pb.PushKind_PUSH_KIND_REQUEST_POSITION {
				t.Fatal("wrong push request")
			}
		})
	}
}
