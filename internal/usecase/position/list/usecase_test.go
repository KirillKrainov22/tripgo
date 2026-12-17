package list_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	"github.com/KirillKrainov22/tripgo/internal/model"
	"github.com/KirillKrainov22/tripgo/internal/usecase/position/list"
)

func TestListReturnsPositions(t *testing.T) {
	ctrl := gomock.NewController(t)
	trips := NewMocktripRepository(ctrl)
	positions := NewMockpositionRepository(ctrl)
	tripID := uuid.New()
	stored := []trip.Position{{ID: 1, TripID: tripID, RecordedAt: time.Now()}}
	trips.EXPECT().Get(gomock.Any(), tripID).Return(trip.Trip{ID: tripID}, nil)
	positions.EXPECT().List(gomock.Any(), model.ListPositionsInput{TripID: tripID}).Return(stored, nil)

	result, err := list.New(trips, positions).List(context.Background(), model.ListPositionsInput{TripID: tripID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 1 || result[0].ID != 1 {
		t.Fatalf("unexpected positions: %+v", result)
	}
}

func TestListUnknownTrip(t *testing.T) {
	ctrl := gomock.NewController(t)
	trips := NewMocktripRepository(ctrl)
	tripID := uuid.New()
	trips.EXPECT().Get(gomock.Any(), tripID).Return(trip.Trip{}, trip.ErrTripNotFound)

	_, err := list.New(trips, NewMockpositionRepository(ctrl)).List(context.Background(), model.ListPositionsInput{TripID: tripID})

	if !errors.Is(err, trip.ErrTripNotFound) {
		t.Fatalf("error = %v, want ErrTripNotFound", err)
	}
}

func TestListForwardsFilters(t *testing.T) {
	ctrl := gomock.NewController(t)
	trips, positions := NewMocktripRepository(ctrl), NewMockpositionRepository(ctrl)
	from := time.Now().UTC()
	to := from.Add(time.Minute)
	input := model.ListPositionsInput{TripID: uuid.New(), From: &from, To: &to, Limit: 2}
	trips.EXPECT().Get(gomock.Any(), input.TripID).Return(trip.Trip{ID: input.TripID}, nil)
	positions.EXPECT().List(gomock.Any(), input).Return([]trip.Position{{ID: 7}}, nil)
	result, err := list.New(trips, positions).List(context.Background(), input)
	if err != nil || len(result) != 1 || result[0].ID != 7 {
		t.Fatalf("result=%v err=%v", result, err)
	}
}

func TestListRejectsInvalidFiltersBeforeIO(t *testing.T) {
	from := time.Now().UTC()
	to := from.Add(-time.Minute)
	for _, input := range []model.ListPositionsInput{{Limit: -1}, {From: &from, To: &to}} {
		ctrl := gomock.NewController(t)
		_, err := list.New(NewMocktripRepository(ctrl), NewMockpositionRepository(ctrl)).List(context.Background(), input)
		var validation *trip.ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("expected validation error, got %v", err)
		}
	}
}
