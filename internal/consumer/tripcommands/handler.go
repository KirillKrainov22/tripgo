//go:generate go tool mockgen -source=${GOFILE} -destination=mocks_test.go -package=tripcommands_test
package tripcommands

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	"github.com/KirillKrainov22/tripgo/internal/model"
)

type (
	creator interface {
		Create(context.Context, uuid.UUID, model.CreateTripInput) (bool, error)
	}
	publisher interface {
		Publish(context.Context, *kgo.Record) error
	}
	metrics interface{ Consumed(context.Context, string) }
	Handler struct {
		creator   creator
		publisher publisher
		dlq       string
		metrics   metrics
		logger    *slog.Logger
		tracer    trace.Tracer
	}
)

func New(creator creator, publisher publisher, dlq string, metrics metrics, logger *slog.Logger, tp trace.TracerProvider) *Handler {
	return &Handler{creator: creator, publisher: publisher, dlq: dlq, metrics: metrics, logger: logger, tracer: tp.Tracer("tripgo/commands")}
}

type command struct {
	CommandID  uuid.UUID    `json:"command_id"`
	UserID     uuid.UUID    `json:"user_id"`
	DriverID   uuid.UUID    `json:"driver_id"`
	StartPoint *coordinates `json:"start_point"`
	EndPoint   *coordinates `json:"end_point"`
	Price      *int64       `json:"price"`
	IssuedAt   time.Time    `json:"issued_at"`
}
type coordinates struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

func decode(value []byte) (uuid.UUID, model.CreateTripInput, error) {
	var cmd command
	if err := json.Unmarshal(value, &cmd); err != nil {
		return uuid.Nil, model.CreateTripInput{}, fmt.Errorf("decode command: %w", err)
	}
	if cmd.CommandID == uuid.Nil || cmd.Price == nil || cmd.StartPoint == nil || cmd.EndPoint == nil || cmd.StartPoint.Latitude == nil || cmd.StartPoint.Longitude == nil || cmd.EndPoint.Latitude == nil || cmd.EndPoint.Longitude == nil || cmd.IssuedAt.IsZero() {
		return uuid.Nil, model.CreateTripInput{}, trip.NewValidationError("required command fields are missing")
	}
	input := model.CreateTripInput{Data: trip.Data{UserID: cmd.UserID, DriverID: cmd.DriverID, Price: *cmd.Price, StartPoint: trip.Coordinates{Latitude: *cmd.StartPoint.Latitude, Longitude: *cmd.StartPoint.Longitude}, EndPoint: trip.Coordinates{Latitude: *cmd.EndPoint.Latitude, Longitude: *cmd.EndPoint.Longitude}}}
	return cmd.CommandID, input, input.Data.Validate()
}

func (h *Handler) Handle(ctx context.Context, record *kgo.Record) error {
	carrier := propagation.MapCarrier{}
	for _, header := range record.Headers {
		carrier.Set(header.Key, string(header.Value))
	}
	ctx = propagation.TraceContext{}.Extract(ctx, carrier)
	ctx, span := h.tracer.Start(ctx, "consume", trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	defer span.End()
	id, input, err := decode(record.Value)
	duplicate := false
	if err == nil {
		duplicate, err = h.creator.Create(ctx, id, input)
	}
	if err == nil {
		result := "ok"
		if duplicate {
			result = "duplicate"
		}
		h.metrics.Consumed(ctx, result)
		return nil
	}
	span.RecordError(err)
	headers := append([]kgo.RecordHeader(nil), record.Headers...)
	headers = append(headers, []kgo.RecordHeader{
		{Key: "dlq.reason", Value: []byte("processing_error")}, {Key: "dlq.error", Value: []byte(err.Error())}, {Key: "dlq.original_topic", Value: []byte(record.Topic)}, {Key: "dlq.original_partition", Value: []byte(strconv.FormatInt(int64(record.Partition), 10))}, {Key: "dlq.original_offset", Value: []byte(strconv.FormatInt(record.Offset, 10))}, {Key: "dlq.occurred_at", Value: []byte(time.Now().UTC().Format(time.RFC3339Nano))},
	}...)
	delivery := &deliveryError{publish: func(ctx context.Context) error {
		if publishErr := h.publisher.Publish(ctx, &kgo.Record{Topic: h.dlq, Key: record.Key, Value: record.Value, Headers: headers}); publishErr != nil {
			return publishErr
		}
		h.logger.ErrorContext(ctx, "command sent to DLQ", "error", err, "topic", record.Topic, "partition", record.Partition, "offset", record.Offset)
		return nil
	}, metrics: h.metrics}
	if err := delivery.Retry(ctx); err != nil {
		delivery.cause = err
		return delivery
	}
	return nil
}

// A failed DLQ write can be retried without executing the command again.
type deliveryError struct {
	publish func(context.Context) error
	metrics metrics
	cause   error
}

func (e *deliveryError) Error() string { return fmt.Sprintf("send command to DLQ: %v", e.cause) }
func (e *deliveryError) Unwrap() error { return e.cause }
func (e *deliveryError) Retry(ctx context.Context) error {
	if err := e.publish(ctx); err != nil {
		return err
	}
	e.metrics.Consumed(ctx, "dlq")
	return nil
}
