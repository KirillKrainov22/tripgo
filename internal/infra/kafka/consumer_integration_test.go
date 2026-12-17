//go:build integration

package kafka_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/KirillKrainov22/tripgo/internal/infra/kafka"
)

func TestSlowPartitionDoesNotBlockOthers(t *testing.T) {
	ignored := goleak.IgnoreCurrent()
	t.Cleanup(func() { goleak.VerifyNone(t, ignored) })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	brokers := strings.Split(os.Getenv("BROKER_BROKERS"), ",")
	if brokers[0] == "" {
		t.Fatal("BROKER_BROKERS is required")
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.RecordPartitioner(kgo.ManualPartitioner()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	topic, group := "independent-"+uuid.NewString(), "independent-"+uuid.NewString()
	admin := kadm.NewClient(client)
	responses, err := admin.CreateTopics(ctx, 2, 1, nil, topic)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range responses {
		if r.Err != nil {
			t.Fatal(r.Err)
		}
	}
	defer func() { _, _ = admin.DeleteTopics(context.Background(), topic) }()
	slowStarted, release := make(chan struct{}), make(chan struct{})
	releaseSlow := sync.OnceFunc(func() { close(release) })
	defer releaseSlow()
	fast := make(chan string, 3)
	handler := NewMockhandler(gomock.NewController(t))
	handler.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, record *kgo.Record) error {
		if record.Partition == 0 {
			close(slowStarted)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		fast <- string(record.Value)
		return nil
	}).Times(4)
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	consumer, err := kafka.NewConsumer(brokers, topic, group, 2, 10*time.Second, 20*time.Millisecond, handler, provider.Meter("test"), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	failures := consumer.Start(ctx)
	defer func() {
		releaseSlow()
		cancel()
		stop, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := consumer.Stop(stop); err != nil {
			t.Error(err)
		}
	}()
	if err := client.ProduceSync(ctx, &kgo.Record{Topic: topic, Partition: 0, Value: []byte("slow")}).FirstErr(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-slowStarted:
	case <-ctx.Done():
		t.Fatal("slow partition did not start")
	}
	for _, value := range []string{"first", "second", "third"} {
		if err := client.ProduceSync(ctx, &kgo.Record{Topic: topic, Partition: 1, Value: []byte(value)}).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"first", "second", "third"} {
		select {
		case got := <-fast:
			if got != want {
				t.Fatalf("partition order: got %q want %q", got, want)
			}
		case err := <-failures:
			t.Fatalf("consumer exited: %v", err)
		case <-ctx.Done():
			t.Fatal("fast partition blocked behind slow partition")
		}
	}
	lag := readLag(t, ctx, reader)
	if lag < 1 {
		t.Fatalf("blocked uncommitted record missing from group lag: %d", lag)
	}
	releaseSlow()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for readLag(t, ctx, reader) != 0 {
		select {
		case <-ctx.Done():
			t.Fatal("group lag did not reach zero")
		case <-ticker.C:
		}
	}
}

func readLag(t *testing.T, ctx context.Context, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &metrics); err != nil {
		t.Fatal(err)
	}
	for _, scope := range metrics.ScopeMetrics {
		for _, value := range scope.Metrics {
			if value.Name == "tripgo.consumer.lag" {
				gauge, ok := value.Data.(metricdata.Gauge[int64])
				if !ok || len(gauge.DataPoints) != 1 {
					t.Fatalf("invalid lag metric: %+v", value)
				}
				return gauge.DataPoints[0].Value
			}
		}
	}
	t.Fatal("consumer lag metric missing")
	return 0
}
