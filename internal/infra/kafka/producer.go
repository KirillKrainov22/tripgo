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

func NewProducer(brokers []string, timeout time.Duration, meter metric.Meter, tp trace.TracerProvider) (*Producer, error) {
	duration, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.RecordRetries(0), kgo.ProducerBatchCompression(kgo.NoCompression()))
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
	err := p.client.ProduceSync(ctx, record).FirstErr()
	p.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	if err != nil {
		span.RecordError(err)
		return fmt.Errorf("publish to %s: %w", record.Topic, err)
	}
	return nil
}
func (p *Producer) Close() { p.client.Close() }
