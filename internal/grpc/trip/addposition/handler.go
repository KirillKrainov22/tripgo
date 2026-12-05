package addposition

import (
	"context"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
	"github.com/KirillKrainov22/tripgo/internal/grpc/convert"
	"github.com/KirillKrainov22/tripgo/internal/model"
)

type (
	saver interface {
		Save(context.Context, model.SavePositionInput) (trip.Position, error)
	}
	Handler struct{ usecase saver }
)

func New(usecase saver) *Handler { return &Handler{usecase: usecase} }
func (h *Handler) Handle(ctx context.Context, r *pb.AddPositionRequest) (*pb.Position, error) {
	id, err := convert.ID(r.GetTripId())
	if err != nil {
		return nil, err
	}
	point, err := convert.Coordinates(r.GetCoordinates())
	if err != nil {
		return nil, err
	}
	at, err := convert.Time(r.GetRecordedAt())
	if err != nil {
		return nil, err
	}
	result, err := h.usecase.Save(ctx, model.SavePositionInput{TripID: id, Coordinates: point, RecordedAt: at})
	if err != nil {
		return nil, err
	}
	return convert.Position(result), nil
}
