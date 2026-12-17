package list

import (
	"context"
	"fmt"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	"github.com/KirillKrainov22/tripgo/internal/model"
)

type UseCase struct {
	trips     tripRepository
	positions positionRepository
}

func New(trips tripRepository, positions positionRepository) *UseCase {
	return &UseCase{trips: trips, positions: positions}
}

func (u *UseCase) List(ctx context.Context, input model.ListPositionsInput) ([]trip.Position, error) {
	if input.Limit < 0 {
		return nil, trip.NewValidationError("limit must be nonnegative")
	}
	if input.From != nil && input.To != nil && input.From.After(*input.To) {
		return nil, trip.NewValidationError("from must not be after to")
	}
	if _, err := u.trips.Get(ctx, input.TripID); err != nil {
		return nil, fmt.Errorf("list positions: %w", err)
	}
	positions, err := u.positions.List(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("list positions: %w", err)
	}
	return positions, nil
}
