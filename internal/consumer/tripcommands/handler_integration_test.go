//go:build integration

package tripcommands_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/KirillKrainov22/tripgo/internal/consumer/tripcommands"
	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	"github.com/KirillKrainov22/tripgo/internal/infra/kafka"
	"github.com/KirillKrainov22/tripgo/internal/infra/postgres/transaction"
	"github.com/KirillKrainov22/tripgo/internal/model"
	commandrepo "github.com/KirillKrainov22/tripgo/internal/repository/command"
	keysrepo "github.com/KirillKrainov22/tripgo/internal/repository/idempotency"
	triprepo "github.com/KirillKrainov22/tripgo/internal/repository/trip"
	commanduc "github.com/KirillKrainov22/tripgo/internal/usecase/trip/command"
	"github.com/KirillKrainov22/tripgo/internal/usecase/trip/create"
)

type tripMetrics struct{}

func (tripMetrics) TripCreated(context.Context) {}
func setup(t *testing.T) (context.Context, *pgxpool.Pool, *commanduc.UseCase) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Fatal("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	tx := transaction.NewManager(pool, 3*time.Second)
	creator := create.New(triprepo.New(pool, time.Second), keysrepo.New(pool, time.Second), tx, tripMetrics{}, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour)
	return ctx, pool, commanduc.New(commandrepo.New(pool, time.Second), tx, creator, tripMetrics{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func input() model.CreateTripInput {
	return model.CreateTripInput{Data: trip.Data{UserID: uuid.New(), DriverID: uuid.New(), Price: 1450}}
}

func TestConcurrentDuplicateAndRollback(t *testing.T) {
	ctx, pool, uc := setup(t)
	data := input()
	id := uuid.New()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM trips WHERE driver_id=$1", data.Data.DriverID)
	})
	var wg sync.WaitGroup
	results := make(chan bool, 8)
	failures := make(chan error, 8)
	for range 8 {
		wg.Go(func() { duplicate, err := uc.Create(ctx, id, data); results <- duplicate; failures <- err })
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	duplicates := 0
	for duplicate := range results {
		if duplicate {
			duplicates++
		}
	}
	if duplicates != 7 {
		t.Fatalf("duplicates=%d", duplicates)
	}
	conflicting := uuid.New()
	if _, err := uc.Create(ctx, conflicting, data); err == nil {
		t.Fatal("busy driver accepted")
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM processed_commands WHERE command_id=$1", conflicting).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed command left inbox row: %d %v", count, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE trips SET status='completed',finished_at=now() WHERE driver_id=$1", data.Data.DriverID); err != nil {
		t.Fatal(err)
	}
	duplicate, err := uc.Create(ctx, id, data)
	if err != nil || !duplicate {
		t.Fatalf("duplicate after finish: %v %v", duplicate, err)
	}
}

func TestRealBrokerCommandToDatabase(t *testing.T) {
	ctx, pool, uc := setup(t)
	brokers := strings.Split(os.Getenv("BROKER_BROKERS"), ",")
	if brokers[0] == "" {
		t.Fatal("BROKER_BROKERS is required")
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	suffix := uuid.NewString()
	topic, dlq := "commands-"+suffix, "dlq-"+suffix
	admin := kadm.NewClient(client)
	responses, err := admin.CreateTopics(ctx, 2, 1, nil, topic, dlq)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range responses {
		if r.Err != nil {
			t.Fatal(r.Err)
		}
	}
	defer func() { _, _ = admin.DeleteTopics(context.Background(), topic, dlq) }()
	meter := noop.NewMeterProvider().Meter("test")
	tp := tracenoop.NewTracerProvider()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	producer, err := kafka.NewProducer(brokers, time.Second, meter, tp)
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()
	handler := tripcommands.New(uc, producer, dlq, integrationMetrics{}, logger, tp)
	consumer, err := kafka.NewConsumer(brokers, topic, "group-"+suffix, 4, 3*time.Second, 10*time.Millisecond, handler, meter, logger)
	if err != nil {
		t.Fatal(err)
	}
	errors := consumer.Start(ctx)
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := consumer.Stop(stopCtx); err != nil {
			t.Error(err)
		}
	}()
	data := input()
	second := input()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM trips WHERE driver_id IN($1,$2)", data.Data.DriverID, second.Data.DriverID)
	})
	body := func(value model.CreateTripInput) []byte {
		raw, err := json.Marshal(map[string]any{"command_id": uuid.NewString(), "user_id": value.Data.UserID, "driver_id": value.Data.DriverID, "start_point": map[string]int{"latitude": 0, "longitude": 0}, "end_point": map[string]int{"latitude": 0, "longitude": 0}, "price": value.Data.Price, "issued_at": time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	first := body(data)
	for _, value := range [][]byte{first, first, []byte("broken"), body(second)} {
		if err := producer.Publish(ctx, &kgo.Record{Topic: topic, Key: []byte("same-partition"), Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM trips WHERE driver_id IN($1,$2)", data.Data.DriverID, second.Data.DriverID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 2 {
			break
		}
		select {
		case err := <-errors:
			t.Fatalf("consumer exited: %v", err)
		case <-ctx.Done():
			t.Fatal("commands did not reach database")
		case <-ticker.C:
		}
	}
	dlqClient, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(dlq), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer dlqClient.Close()
	records := dlqClient.PollRecords(ctx, 1).Records()
	if len(records) != 1 || string(records[0].Value) != "broken" {
		t.Fatalf("DLQ records: %v", records)
	}
	t.Logf("validated duplicate, DLQ and following command in %s", topic)
}

type integrationMetrics struct{}

func (integrationMetrics) Consumed(context.Context, string) {}
