//go:build integration

package container

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/KirillKrainov22/tripgo/internal/config"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
)

func TestHTTPAndGRPCShareUsecases(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.HTTPAddr = "127.0.0.1:0"
	cfg.GRPCAddr = "127.0.0.1:0"
	cfg.ConsumerGroup = "app-test-" + uuid.NewString()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	app, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	app.Start()
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := app.Shutdown(shutdown); err != nil {
			t.Error(err)
		}
	}()
	conn, err := grpc.NewClient(app.grpcListener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := pb.NewTripServiceClient(conn)
	driver := uuid.NewString()
	created, err := client.CreateTrip(ctx, &pb.CreateTripRequest{UserId: uuid.NewString(), DriverId: driver, StartPoint: &pb.Coordinates{}, EndPoint: &pb.Coordinates{}, Price: 1450})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = app.pool.Exec(context.Background(), "DELETE FROM trips WHERE id=$1", created.Id) }()
	fetched, err := client.GetTrip(ctx, &pb.GetTripRequest{TripId: created.Id})
	if err != nil || fetched.Price != created.Price {
		t.Fatalf("get: %v", err)
	}
	httpClient := &http.Client{Timeout: time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s/api/v1/trips/%s", app.listener.Addr(), created.Id), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		ID    string `json:"id"`
		Price int64  `json:"price"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || body.ID != created.Id || body.Price != created.Price {
		t.Fatalf("HTTP differs: %+v", body)
	}
	point, err := client.AddPosition(ctx, &pb.AddPositionRequest{TripId: created.Id, Coordinates: &pb.Coordinates{Latitude: 12, Longitude: 34}, RecordedAt: timestamppb.Now()})
	if err != nil {
		t.Fatal(err)
	}
	positions, err := client.ListPositions(ctx, &pb.ListPositionsRequest{TripId: created.Id})
	if err != nil || len(positions.Positions) != 1 || positions.Positions[0].Id != point.Id {
		t.Fatalf("positions: %v %v", positions, err)
	}
	finished, err := client.FinishTrip(ctx, &pb.FinishTripRequest{TripId: created.Id})
	if err != nil || finished.Status != pb.TripStatus_TRIP_STATUS_COMPLETED {
		t.Fatalf("finish: %v", err)
	}
	_, err = client.FinishTrip(ctx, &pb.FinishTripRequest{TripId: created.Id})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("repeated finish: %v", err)
	}
}
