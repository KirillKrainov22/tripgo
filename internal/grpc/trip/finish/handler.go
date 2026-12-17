package finish

import (
	"context"

	"github.com/google/uuid"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
	"github.com/KirillKrainov22/tripgo/internal/grpc/convert"
)

type (
	executor interface {
		Finish(context.Context, uuid.UUID) (trip.Trip, error)
	}
	Handler struct{ usecase executor }
)

func New(usecase executor) *Handler { return &Handler{usecase: usecase} }
func (h *Handler) Handle(ctx context.Context, r *pb.FinishTripRequest) (*pb.Trip, error) {
	id, err := convert.ID(r.GetTripId())
	if err != nil {
		return nil, err
	}
	result, err := h.usecase.Finish(ctx, id)
	if err != nil {
		return nil, err
	}
	return convert.Trip(result), nil
}
