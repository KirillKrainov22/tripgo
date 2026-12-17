package server_test

import (
	"context"

	"github.com/google/uuid"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	"github.com/KirillKrainov22/tripgo/internal/model"
)

type (
	tripCreator interface {
		Create(context.Context, model.CreateTripInput) (model.CreateTripResult, error)
	}
	tripGetter interface {
		Get(context.Context, uuid.UUID) (trip.Trip, error)
	}
	tripFinisher interface {
		Finish(context.Context, uuid.UUID) (trip.Trip, error)
	}
	positionSaver interface {
		Save(context.Context, model.SavePositionInput) (trip.Position, error)
	}
	positionLister interface {
		List(context.Context, model.ListPositionsInput) ([]trip.Position, error)
	}
)

var (
	_ tripCreator    = (*MocktripCreator)(nil)
	_ tripGetter     = (*MocktripGetter)(nil)
	_ tripFinisher   = (*MocktripFinisher)(nil)
	_ positionSaver  = (*MockpositionSaver)(nil)
	_ positionLister = (*MockpositionLister)(nil)
)
