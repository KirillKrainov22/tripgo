package create

import (
	"context"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
	"github.com/KirillKrainov22/tripgo/internal/grpc/convert"
	"github.com/KirillKrainov22/tripgo/internal/model"
)

type (
	creator interface {
		Create(context.Context, model.CreateTripInput) (model.CreateTripResult, error)
	}
	Handler struct{ usecase creator }
)

func New(usecase creator) *Handler { return &Handler{usecase: usecase} }
func (h *Handler) Handle(ctx context.Context, r *pb.CreateTripRequest) (*pb.Trip, error) {
	user, err := convert.ID(r.GetUserId())
	if err != nil {
		return nil, err
	}
	driver, err := convert.ID(r.GetDriverId())
	if err != nil {
		return nil, err
	}
	start, err := convert.Coordinates(r.GetStartPoint())
	if err != nil {
		return nil, err
	}
	end, err := convert.Coordinates(r.GetEndPoint())
	if err != nil {
		return nil, err
	}
	result, err := h.usecase.Create(ctx, model.CreateTripInput{Data: trip.Data{UserID: user, DriverID: driver, StartPoint: start, EndPoint: end, Price: r.GetPrice()}})
	if err != nil {
		return nil, err
	}
	return convert.Trip(result.Trip), nil
}
