package command

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/KirillKrainov22/tripgo/internal/model"
)

type createdMetrics interface{ TripCreated(context.Context) }

type (
	inbox interface {
		Reserve(context.Context, uuid.UUID, uuid.UUID) (bool, error)
	}
	txManager interface {
		Do(context.Context, func(context.Context) error) error
	}
	creator interface {
		Create(context.Context, model.CreateTripInput) (model.CreateTripResult, error)
	}
	UseCase struct {
		metrics createdMetrics
		logger  *slog.Logger
		inbox   inbox
		tx      txManager
		creator creator
	}
)

func New(inbox inbox, tx txManager, creator creator, metrics createdMetrics, logger *slog.Logger) *UseCase {
	return &UseCase{inbox: inbox, tx: tx, creator: creator, metrics: metrics, logger: logger}
}

func (u *UseCase) Create(ctx context.Context, commandID uuid.UUID, input model.CreateTripInput) (duplicate bool, err error) {
	tripID, err := uuid.NewRandom()
	if err != nil {
		return false, fmt.Errorf("generate command trip id: %w", err)
	}
	err = u.tx.Do(ctx, func(ctx context.Context) error {
		claimed, err := u.inbox.Reserve(ctx, commandID, tripID)
		if err != nil {
			return err
		}
		if !claimed {
			duplicate = true
			return nil
		}
		input.TripID = tripID
		_, err = u.creator.Create(ctx, input)
		return err
	})
	if err == nil && !duplicate {
		u.metrics.TripCreated(ctx)
		u.logger.InfoContext(ctx, "trip created", "trip_id", tripID.String())
	}
	return duplicate, err
}
