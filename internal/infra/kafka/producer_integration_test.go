//go:build integration

package kafka_test

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/KirillKrainov22/tripgo/internal/infra/kafka"
)

// delayedAckConn forwards requests to the real broker and withholds its Produce
// acknowledgement. Observing an ACK proves the record was already sent.
type delayedAckConn struct {
	net.Conn
	mu           sync.Mutex
	pending      []byte
	hold         atomic.Bool
	release      <-chan struct{}
	observed     chan struct{}
	observedOnce *sync.Once
	closed       chan struct{}
	closeOnce    sync.Once
}

func (c *delayedAckConn) Write(data []byte) (int, error) {
	c.mu.Lock()
	c.pending = append(c.pending, data...)
	for len(c.pending) >= 6 {
		size := int(binary.BigEndian.Uint32(c.pending[:4])) + 4
		if binary.BigEndian.Uint16(c.pending[4:6]) == 0 {
			c.hold.Store(true)
		}
		if len(c.pending) < size {
			break
		}
		c.pending = c.pending[size:]
	}
	c.mu.Unlock()
	return c.Conn.Write(data)
}

func (c *delayedAckConn) Read(data []byte) (int, error) {
	n, err := c.Conn.Read(data)
	if n > 0 && c.hold.Load() {
		c.observedOnce.Do(func() { close(c.observed) })
		select {
		case <-c.release:
		case <-c.closed:
			return 0, net.ErrClosed
		}
	}
	return n, err
}

func (c *delayedAckConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

func TestPublishStopsWaitingForInFlightAck(t *testing.T) {
	for _, mode := range []string{"deadline", "cancellation"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			brokers := strings.Split(os.Getenv("BROKER_BROKERS"), ",")
			if brokers[0] == "" {
				t.Fatal("BROKER_BROKERS is required")
			}
			adminClient, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
			if err != nil {
				t.Fatal(err)
			}
			defer adminClient.Close()
			topic := "ack-timeout-" + uuid.NewString()
			admin := kadm.NewClient(adminClient)
			responses, err := admin.CreateTopics(ctx, 1, 1, nil, topic)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range responses {
				if r.Err != nil {
					t.Fatal(r.Err)
				}
			}
			defer func() { _, _ = admin.DeleteTopics(context.Background(), topic) }()
			observed, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			dialer := &net.Dialer{Timeout: time.Second}
			option := kgo.Dialer(func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := dialer.DialContext(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return &delayedAckConn{Conn: conn, release: release, observed: observed, observedOnce: &once, closed: make(chan struct{})}, nil
			})
			producer, err := kafka.NewProducer(brokers, time.Second, noop.NewMeterProvider().Meter("test"), tracenoop.NewTracerProvider(), option)
			if err != nil {
				t.Fatal(err)
			}
			defer producer.Close()
			defer close(release)
			publishCtx, stop := context.WithCancel(ctx)
			defer stop()
			result := make(chan error, 1)
			go func() {
				result <- producer.Publish(publishCtx, &kgo.Record{Topic: topic, Key: []byte("trip"), Value: []byte("event")})
			}()
			select {
			case <-observed:
			case err := <-result:
				t.Fatalf("publish ended before request reached broker: %v", err)
			case <-ctx.Done():
				t.Fatal("broker did not acknowledge Produce")
			}
			expected := context.DeadlineExceeded
			if mode == "cancellation" {
				stop()
				expected = context.Canceled
			}
			limit := time.NewTimer(2 * time.Second)
			defer limit.Stop()
			select {
			case err := <-result:
				if !errors.Is(err, expected) {
					t.Fatalf("want %v, got %v", expected, err)
				}
			case <-limit.C:
				t.Fatal("Publish continued waiting for ACK after its context expired")
			}
		})
	}
}
