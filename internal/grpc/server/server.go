//go:generate go tool mockgen -source=contracts_test.go -destination=mocks_test.go -package=server_test
package server

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
	"github.com/KirillKrainov22/tripgo/internal/grpc/domainerror"
)

type Handlers struct {
	Create        func(context.Context, *pb.CreateTripRequest) (*pb.Trip, error)
	Get           func(context.Context, *pb.GetTripRequest) (*pb.Trip, error)
	Finish        func(context.Context, *pb.FinishTripRequest) (*pb.Trip, error)
	AddPosition   func(context.Context, *pb.AddPositionRequest) (*pb.Position, error)
	ListPositions func(context.Context, *pb.ListPositionsRequest) (*pb.ListPositionsResponse, error)
}
type service struct {
	pb.UnimplementedTripServiceServer
	handlers Handlers
}

func New(handlers Handlers, logger *slog.Logger, meter metric.Meter, tp trace.TracerProvider) (*grpc.Server, error) {
	duration, err := meter.Float64Histogram("rpc.server.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	interceptor := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (resp any, err error) {
		md, _ := metadata.FromIncomingContext(ctx)
		carrier := propagation.MapCarrier{}
		for _, key := range (propagation.TraceContext{}).Fields() {
			if values := md.Get(key); len(values) > 0 {
				carrier.Set(key, values[0])
			}
		}
		ctx = propagation.TraceContext{}.Extract(ctx, carrier)
		ctx, span := tp.Tracer("tripgo/grpc").Start(ctx, info.FullMethod, trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()
		started := time.Now()
		defer func() {
			if value := recover(); value != nil {
				logger.ErrorContext(ctx, "gRPC handler panic", "panic", value, "stack", string(debug.Stack()))
				span.RecordError(fmt.Errorf("handler panic: %v", value), trace.WithStackTrace(true))
				err = status.Error(codes.Internal, "internal error")
			}
			if err != nil {
				span.SetStatus(otelcodes.Error, status.Code(err).String())
			}
			code := status.Code(err)
			duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attribute.String("rpc.method", info.FullMethod), attribute.Int("rpc.grpc.status_code", int(code))))
			logger.InfoContext(ctx, "gRPC request", "method", info.FullMethod, "code", code.String())
		}()
		resp, err = next(ctx, req)
		if err != nil {
			span.RecordError(err)
			logger.ErrorContext(ctx, "gRPC request failed", "error", err)
			err = domainerror.Status(err)
		}
		return resp, err
	}
	server := grpc.NewServer(grpc.UnaryInterceptor(interceptor))
	pb.RegisterTripServiceServer(server, &service{handlers: handlers})
	healthServer := health.NewServer()
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus(pb.TripService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(server, healthServer)
	reflection.Register(server)
	return server, nil
}

func (s *service) CreateTrip(ctx context.Context, r *pb.CreateTripRequest) (*pb.Trip, error) {
	return s.handlers.Create(ctx, r)
}

func (s *service) GetTrip(ctx context.Context, r *pb.GetTripRequest) (*pb.Trip, error) {
	return s.handlers.Get(ctx, r)
}

func (s *service) FinishTrip(ctx context.Context, r *pb.FinishTripRequest) (*pb.Trip, error) {
	return s.handlers.Finish(ctx, r)
}

func (s *service) AddPosition(ctx context.Context, r *pb.AddPositionRequest) (*pb.Position, error) {
	return s.handlers.AddPosition(ctx, r)
}

func (s *service) ListPositions(ctx context.Context, r *pb.ListPositionsRequest) (*pb.ListPositionsResponse, error) {
	return s.handlers.ListPositions(ctx, r)
}
