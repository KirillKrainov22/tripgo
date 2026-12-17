package finish_test

import (
	"context"
	"errors"
	"testing"

	"go.uber.org/mock/gomock"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
)

func TestPublicationFailurePreservesCompletedTrip(t *testing.T) {
	f := newFixture(t)
	f.expectTransaction(nil)
	value := activeTrip()
	publisher := NewMockcompletedPublisher(gomock.NewController(t))
	events := NewMockeventMetrics(gomock.NewController(t))
	publisher.EXPECT().Completed(gomock.Any(), gomock.Any()).Return(errors.New("broker unavailable"))
	events.EXPECT().Published(gomock.Any(), "error")
	f.usecase.WithEvents(publisher, events)
	f.trips.EXPECT().GetForUpdate(f.txCtx, value.ID).Return(value, nil)
	f.trips.EXPECT().SaveFinished(f.txCtx, gomock.Any()).Return(nil)
	f.trips.EXPECT().RecordStatus(f.txCtx, gomock.Any()).Return(nil)
	f.metrics.EXPECT().TripCompleted(gomock.Any())
	result, err := f.usecase.Finish(context.Background(), value.ID)
	if err != nil || result.Status != trip.StatusCompleted {
		t.Fatalf("publication failure affected finish: %+v %v", result, err)
	}
}

func TestFailedCommitDoesNotPublish(t *testing.T) {
	f := newFixture(t)
	f.expectTransaction(errors.New("commit failed"))
	value := activeTrip()
	publisher := NewMockcompletedPublisher(gomock.NewController(t))
	f.usecase.WithEvents(publisher, NewMockeventMetrics(gomock.NewController(t)))
	f.trips.EXPECT().GetForUpdate(f.txCtx, value.ID).Return(value, nil)
	f.trips.EXPECT().SaveFinished(f.txCtx, gomock.Any()).Return(nil)
	f.trips.EXPECT().RecordStatus(f.txCtx, gomock.Any()).Return(nil)
	if _, err := f.usecase.Finish(context.Background(), value.ID); err == nil {
		t.Fatal("commit error lost")
	}
}
