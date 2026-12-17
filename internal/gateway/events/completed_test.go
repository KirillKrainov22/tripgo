package events_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.uber.org/mock/gomock"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	"github.com/KirillKrainov22/tripgo/internal/gateway/events"
)

func TestCompletedEvent(t *testing.T) {
	p := NewMockpublisher(gomock.NewController(t))
	var record *kgo.Record
	p.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, value *kgo.Record) error { record = value; return nil })
	g := events.New(p, "trip.events.v1")
	value := trip.New(uuid.New(), trip.Data{UserID: uuid.New(), DriverID: uuid.New(), Price: 1450}, time.Now())
	if err := value.Finish(time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := g.Completed(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	var body events.CompletedEvent
	if err := json.Unmarshal(record.Value, &body); err != nil {
		t.Fatal(err)
	}
	if body.TripID != value.ID.String() || body.DriverID != value.DriverID.String() || body.UserID != value.UserID.String() || body.Price != 1450 || !body.StartedAt.Equal(value.StartedAt) || !body.FinishedAt.Equal(*value.FinishedAt) {
		t.Fatal("wrong event body")
	}
	headers := map[string]string{}
	for _, h := range record.Headers {
		headers[h.Key] = string(h.Value)
	}
	if _, err := uuid.Parse(body.EventID); err != nil {
		t.Fatal(err)
	}
	if string(record.Key) != value.ID.String() || headers["event_id"] != body.EventID || headers["event_type"] != "trip.completed" || headers["content-type"] != "application/json" {
		t.Fatal("wrong event envelope")
	}
}
