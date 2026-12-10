//go:generate go tool mockgen -source=${GOFILE} -destination=events_mocks_test.go -package=finish_test
package finish

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
)

type (
	completedPublisher interface {
		Completed(context.Context, trip.Trip) error
	}
	eventMetrics interface{ Published(context.Context, string) }
)

type UseCase struct {
	publisher    completedPublisher
	eventMetrics eventMetrics
	trips        tripRepository
	tx           txManager
	metrics      tripMetrics
	logger       *slog.Logger
}

func New(trips tripRepository, tx txManager, metrics tripMetrics, logger *slog.Logger) *UseCase {
	return &UseCase{trips: trips, tx: tx, metrics: metrics, logger: logger}
}

func (u *UseCase) WithEvents(publisher completedPublisher, metrics eventMetrics) *UseCase {
	u.publisher = publisher
	u.eventMetrics = metrics
	return u
}

func (u *UseCase) Finish(ctx context.Context, id uuid.UUID) (trip.Trip, error) {
	var finished trip.Trip
	err := u.tx.Do(ctx, func(ctx context.Context) error {
		current, err := u.trips.GetForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if err := current.Finish(time.Now()); err != nil {
			return err
		}
		if err := u.trips.SaveFinished(ctx, current); err != nil {
			return err
		}
		from := trip.StatusActive
		change := trip.StatusChange{TripID: id, From: &from, To: trip.StatusCompleted, At: *current.FinishedAt}
		if err := u.trips.RecordStatus(ctx, change); err != nil {
			return err
		}
		finished = current
		return nil
	})
	if err != nil {
		return trip.Trip{}, fmt.Errorf("finish trip: %w", err)
	}
	if u.publisher != nil {
		result := "ok"
		if err := u.publisher.Completed(ctx, finished); err != nil {
			result = "error"
			u.logger.ErrorContext(ctx, "publish completed trip failed", "error", err, "trip_id", id.String())
		}
		u.eventMetrics.Published(ctx, result)
	}
	u.metrics.TripCompleted(ctx)
	u.logger.InfoContext(ctx, "trip completed", "trip_id", id.String())
	return finished, nil
}
