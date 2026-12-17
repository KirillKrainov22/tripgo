//go:generate go tool mockgen -source=${GOFILE} -destination=mocks_test.go -package=events_test
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
)

type (
	publisher interface {
		Publish(context.Context, *kgo.Record) error
	}
	Gateway struct {
		publisher publisher
		topic     string
	}
)

func New(publisher publisher, topic string) *Gateway {
	return &Gateway{publisher: publisher, topic: topic}
}

type CompletedEvent struct {
	EventID    string    `json:"event_id"`
	EventType  string    `json:"event_type"`
	TripID     string    `json:"trip_id"`
	UserID     string    `json:"user_id"`
	DriverID   string    `json:"driver_id"`
	Price      int64     `json:"price"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	OccurredAt time.Time `json:"occurred_at"`
}

func (g *Gateway) Completed(ctx context.Context, value trip.Trip) error {
	if value.FinishedAt == nil {
		return fmt.Errorf("completed trip has no finish time")
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("generate event id: %w", err)
	}
	body, err := json.Marshal(CompletedEvent{EventID: id.String(), EventType: "trip.completed", TripID: value.ID.String(), UserID: value.UserID.String(), DriverID: value.DriverID.String(), Price: value.Price, StartedAt: value.StartedAt.UTC(), FinishedAt: value.FinishedAt.UTC(), OccurredAt: time.Now().UTC()})
	if err != nil {
		return fmt.Errorf("encode completed event: %w", err)
	}
	return g.publisher.Publish(ctx, &kgo.Record{Topic: g.topic, Key: []byte(value.ID.String()), Value: body, Headers: []kgo.RecordHeader{{Key: "event_type", Value: []byte("trip.completed")}, {Key: "event_id", Value: []byte(id.String())}, {Key: "content-type", Value: []byte("application/json")}}})
}
