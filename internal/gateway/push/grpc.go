package push

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/KirillKrainov22/tripgo/internal/generated/push/v1"
)

type GRPCClient struct {
	conn     *grpc.ClientConn
	client   pb.PushServiceClient
	timeout  time.Duration
	logger   *slog.Logger
	duration metric.Float64Histogram
	tracer   trace.Tracer
}

func NewGRPC(addr string, timeout time.Duration, logger *slog.Logger, meter metric.Meter, tp trace.TracerProvider) (*GRPCClient, error) {
	duration, err := meter.Float64Histogram("rpc.client.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("create push gRPC client: %w", err)
	}
	return &GRPCClient{conn: conn, client: pb.NewPushServiceClient(conn), timeout: timeout, logger: logger, duration: duration, tracer: tp.Tracer("tripgo/push")}, nil
}

func (c *GRPCClient) RequestPosition(ctx context.Context, tripID, driverID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	ctx, span := c.tracer.Start(ctx, pb.PushService_SendPush_FullMethodName, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	md, _ := metadata.FromOutgoingContext(ctx)
	md = md.Copy()
	for key, value := range carrier {
		md.Set(key, value)
	}
	ctx = metadata.NewOutgoingContext(ctx, md)
	started := time.Now()
	_, err := c.client.SendPush(ctx, &pb.SendPushRequest{RequestId: uuid.NewString(), RecipientId: driverID.String(), Kind: pb.PushKind_PUSH_KIND_REQUEST_POSITION, Data: map[string]string{"trip_id": tripID.String()}})
	code := status.Code(err)
	c.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attribute.String("rpc.method", pb.PushService_SendPush_FullMethodName), attribute.Int("rpc.grpc.status_code", int(code))))
	if err != nil {
		c.logger.WarnContext(ctx, "push gRPC call failed", "code", code.String())
		return fmt.Errorf("request position via gRPC: %w", err)
	}
	return nil
}

func (c *GRPCClient) Close() {
	if err := c.conn.Close(); err != nil {
		c.logger.Warn("close push gRPC connection", "error", err)
	}
}
