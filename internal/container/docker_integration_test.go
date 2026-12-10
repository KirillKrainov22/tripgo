//go:build integration

package container

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/KirillKrainov22/tripgo/internal/config"
	"github.com/KirillKrainov22/tripgo/internal/gateway/events"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
)

// TestDockerRun checks the published ports and host services used by make docker-run.
func TestDockerRun(t *testing.T) {
	addr, url := os.Getenv("DOCKER_TEST_GRPC_ADDR"), os.Getenv("DOCKER_TEST_HTTP_URL")
	if addr == "" || url == "" {
		t.Skip("set DOCKER_TEST_GRPC_ADDR and DOCKER_TEST_HTTP_URL for a running container")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := pb.NewTripServiceClient(conn)
	driver := uuid.NewString()
	defer func() { _, _ = pool.Exec(context.Background(), "DELETE FROM trips WHERE driver_id=$1", driver) }()
	created, err := client.CreateTrip(ctx, &pb.CreateTripRequest{UserId: uuid.NewString(), DriverId: driver, StartPoint: &pb.Coordinates{}, EndPoint: &pb.Coordinates{}, Price: 1450})
	if err != nil {
		t.Fatal(err)
	}
	checkDockerHTTP(t, ctx, url, created)
	finished, err := client.FinishTrip(ctx, &pb.FinishTripRequest{TripId: created.Id})
	if err != nil || finished.GetStatus() != pb.TripStatus_TRIP_STATUS_COMPLETED {
		t.Fatalf("finish: %v %v", finished, err)
	}
	checkDockerEvent(t, ctx, cfg, finished)
	checkDockerCommand(t, ctx, cfg, pool)
}

func checkDockerHTTP(t *testing.T, ctx context.Context, url string, created *pb.Trip) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/trips/%s", url, created.Id), nil) // #nosec G704 -- The Docker test URL is supplied by the test operator.
	if err != nil {
		t.Fatal(err)
	}
	response, err := (&http.Client{Timeout: time.Second}).Do(req) // #nosec G704 -- The Docker test URL is supplied by the test operator.
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		ID    string `json:"id"`
		Price int64  `json:"price"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || body.ID != created.Id || body.Price != created.Price {
		t.Fatalf("HTTP differs: %d %+v", response.StatusCode, body)
	}
}

func checkDockerEvent(t *testing.T, ctx context.Context, cfg config.Config, finished *pb.Trip) {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.ConsumeTopics(cfg.EventsTopic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for ctx.Err() == nil {
		fetched := client.PollFetches(ctx)
		if err := fetched.Err(); err != nil {
			t.Fatal(err)
		}
		for _, record := range fetched.Records() {
			if string(record.Key) != finished.Id {
				continue
			}
			var event events.CompletedEvent
			if err := json.Unmarshal(record.Value, &event); err != nil {
				t.Fatal(err)
			}
			if event.TripID != finished.Id || event.Price != finished.Price || event.EventType != "trip.completed" {
				t.Fatalf("unexpected event: %+v", event)
			}
			t.Logf("container published trip.completed for %s", finished.Id)
			return
		}
	}
	t.Fatal("container did not publish completion event")
}

func checkDockerCommand(t *testing.T, ctx context.Context, cfg config.Config, pool *pgxpool.Pool) {
	t.Helper()
	driver, commandID := uuid.NewString(), uuid.NewString()
	defer func() { _, _ = pool.Exec(context.Background(), "DELETE FROM trips WHERE driver_id=$1", driver) }()
	point := struct {
		Latitude  int `json:"latitude"`
		Longitude int `json:"longitude"`
	}{}
	command, err := json.Marshal(map[string]any{"command_id": commandID, "driver_id": driver, "user_id": uuid.NewString(), "start_point": point, "end_point": point, "price": 1450, "issued_at": time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.ProduceSync(ctx, &kgo.Record{Topic: cfg.CommandsTopic, Key: []byte(driver), Value: command}).FirstErr(); err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var found bool
		if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM processed_commands pc JOIN trips t ON t.id=pc.trip_id WHERE pc.command_id=$1 AND t.driver_id=$2)", commandID, driver).Scan(&found); err != nil {
			t.Fatal(err)
		}
		if found {
			t.Logf("container processed command %s", commandID)
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("container did not process command")
		case <-ticker.C:
		}
	}
}
