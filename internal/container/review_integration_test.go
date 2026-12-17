//go:build integration

package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/KirillKrainov22/tripgo/internal/config"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
)

type reviewFixture struct {
	app     *App
	conn    *grpc.ClientConn
	client  pb.TripServiceClient
	ctx     context.Context
	stopped bool
}

func newReviewFixture(t *testing.T) *reviewFixture {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.HTTPAddr, cfg.GRPCAddr = ephemeralAddr, ephemeralAddr
	cfg.ConsumerGroup = "review-test-" + uuid.NewString()
	cfg.PositionCheckInterval = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	app, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	app.Start()
	f := &reviewFixture{app: app, ctx: ctx}
	t.Cleanup(func() {
		if !f.stopped {
			shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			if err := app.Shutdown(shutdown); err != nil {
				t.Error(err)
			}
		}
	})
	conn, err := grpc.NewClient(app.grpcListener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	f.conn, f.client = conn, pb.NewTripServiceClient(conn)
	return f
}

func (f *reviewFixture) checkLastPosition(t *testing.T, id string, want *time.Time) {
	t.Helper()
	value, err := f.client.GetTrip(f.ctx, &pb.GetTripRequest{TripId: id})
	if err != nil {
		t.Fatal(err)
	}
	if want == nil {
		if value.LastPositionAt != nil {
			t.Fatalf("gRPC last_position_at=%v, want absent", value.LastPositionAt)
		}
	} else if value.LastPositionAt == nil || !value.LastPositionAt.AsTime().Equal(*want) {
		t.Fatalf("gRPC last_position_at=%v, want %v", value.LastPositionAt, want)
	}
	req, err := http.NewRequestWithContext(f.ctx, http.MethodGet, fmt.Sprintf("http://%s/api/v1/trips/%s", f.app.listener.Addr(), id), nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := (&http.Client{Timeout: time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		LastPositionAt *time.Time `json:"last_position_at"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("HTTP status=%d", response.StatusCode)
	}
	if want == nil {
		if body.LastPositionAt != nil {
			t.Fatalf("HTTP last_position_at=%v, want absent", body.LastPositionAt)
		}
	} else if body.LastPositionAt == nil || !body.LastPositionAt.Equal(*want) {
		t.Fatalf("HTTP last_position_at=%v, want %v", body.LastPositionAt, want)
	}
}

func TestLastPositionAndRouteFilters(t *testing.T) {
	f := newReviewFixture(t)
	created, err := f.client.CreateTrip(f.ctx, &pb.CreateTripRequest{UserId: uuid.NewString(), DriverId: uuid.NewString(), StartPoint: &pb.Coordinates{}, EndPoint: &pb.Coordinates{}, Price: 1450})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.app.pool.Exec(context.Background(), "DELETE FROM trips WHERE id=$1", created.Id) })
	if created.LastPositionAt != nil {
		t.Fatal("new trip has last_position_at")
	}
	f.checkLastPosition(t, created.Id, nil)
	early := time.Now().UTC().Add(-3 * time.Minute).Truncate(time.Microsecond)
	latest := early.Add(time.Minute)
	save := func(at time.Time) *pb.Position {
		t.Helper()
		point, err := f.client.AddPosition(f.ctx, &pb.AddPositionRequest{TripId: created.Id, Coordinates: &pb.Coordinates{Latitude: 12, Longitude: 34}, RecordedAt: timestamppb.New(at)})
		if err != nil {
			t.Fatal(err)
		}
		return point
	}
	first := save(latest)
	f.checkLastPosition(t, created.Id, &latest)
	save(early)
	f.checkLastPosition(t, created.Id, &latest)
	save(latest)
	filtered, err := f.client.ListPositions(f.ctx, &pb.ListPositionsRequest{TripId: created.Id, From: timestamppb.New(latest), To: timestamppb.New(latest), Limit: 1})
	if err != nil || len(filtered.GetPositions()) != 1 || filtered.Positions[0].Id != first.Id {
		t.Fatalf("filtered route: %v %v", filtered, err)
	}
	for _, request := range []*pb.ListPositionsRequest{
		{TripId: created.Id, Limit: -1},
		{TripId: created.Id, From: timestamppb.New(latest), To: timestamppb.New(early)},
	} {
		if _, err := f.client.ListPositions(f.ctx, request); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid filters: %v", err)
		}
	}
	finished, err := f.client.FinishTrip(f.ctx, &pb.FinishTripRequest{TripId: created.Id})
	if err != nil {
		t.Fatal(err)
	}
	if finished.LastPositionAt == nil || !finished.LastPositionAt.AsTime().Equal(latest) {
		t.Fatal("finish lost last_position_at")
	}
	f.checkLastPosition(t, created.Id, &latest)
}

func TestShutdownTimeoutStillClosesResources(t *testing.T) {
	// Close exporter connections after each response: the SDK otherwise keeps a
	// process-wide HTTP pool alive beyond an individual provider's lifetime.
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Connection", "close")
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(sink.Close)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", sink.URL)
	ignored := goleak.IgnoreCurrent()
	t.Cleanup(func() { goleak.VerifyNone(t, ignored) })
	f := newReviewFixture(t)
	stream, err := healthpb.NewHealthClient(f.conn).Watch(f.ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	err = f.app.Shutdown(shutdown)
	select {
	case <-f.app.backgroundDone:
		f.stopped = true
	default:
		t.Fatal("gRPC timeout skipped background shutdown")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown error=%v", err)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatal("shutdown exceeded its timeout without forcing gRPC stop")
	}
	if _, err := stream.Recv(); err == nil {
		t.Fatal("health stream remained open")
	}
	cleanup, cancelCleanup := context.WithTimeout(context.Background(), time.Second)
	defer cancelCleanup()
	if err := f.app.consumer.Stop(cleanup); err != nil {
		t.Fatalf("consumer not stopped: %v", err)
	}
	if err := f.app.pool.Ping(cleanup); err == nil {
		t.Fatal("database pool remains open")
	}
}
