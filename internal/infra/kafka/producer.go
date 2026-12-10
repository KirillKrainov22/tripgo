package kafka

import (
	"context"
	"fmt"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type Producer struct {
	client   *kgo.Client
	timeout  time.Duration
	duration metric.Float64Histogram
	tracer   trace.Tracer
}

func NewProducer(brokers []string, timeout time.Duration, meter metric.Meter, tp trace.TracerProvider, options ...kgo.Opt) (*Producer, error) {
	duration, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	opts := append([]kgo.Opt{kgo.SeedBrokers(brokers...), kgo.DisableIdempotentWrite(), kgo.RecordRetries(0), kgo.ProduceRequestTimeout(timeout), kgo.RecordDeliveryTimeout(timeout), kgo.ProducerBatchCompression(kgo.NoCompression())}, options...)
	client, err := kgo.NewClient(opts...)
	if err != nil {
		return nil, err
	}
	return &Producer{client: client, timeout: timeout, duration: duration, tracer: tp.Tracer("tripgo/kafka")}, nil
}

func (p *Producer) Publish(ctx context.Context, record *kgo.Record) error {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	ctx, span := p.tracer.Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	defer span.End()
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	headers := make([]kgo.RecordHeader, 0, len(record.Headers)+len(carrier))
	for _, header := range record.Headers {
		if header.Key != "traceparent" && header.Key != "tracestate" {
			headers = append(headers, header)
		}
	}
	for key, value := range carrier {
		headers = append(headers, kgo.RecordHeader{Key: key, Value: []byte(value)})
	}
	record.Headers = headers
	started := time.Now()
	// The buffered promise must remain non-blocking if the caller times out first.
	result := make(chan error, 1)
	p.client.TryProduce(ctx, record, func(_ *kgo.Record, err error) { result <- err })
	var err error
	select {
	case err = <-result:
	case <-ctx.Done():
		err = ctx.Err()
	}
	p.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	if err != nil {
		span.RecordError(err)
		return fmt.Errorf("publish to %s: %w", record.Topic, err)
	}
	return nil
}
func (p *Producer) Close() { p.client.Close() }
