package listpositions

import (
	"context"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
	"github.com/KirillKrainov22/tripgo/internal/grpc/convert"
	"github.com/KirillKrainov22/tripgo/internal/model"
)

type (
	lister interface {
		List(context.Context, model.ListPositionsInput) ([]trip.Position, error)
	}
	Handler struct{ usecase lister }
)

func New(usecase lister) *Handler { return &Handler{usecase: usecase} }
func (h *Handler) Handle(ctx context.Context, r *pb.ListPositionsRequest) (*pb.ListPositionsResponse, error) {
	id, err := convert.ID(r.GetTripId())
	if err != nil {
		return nil, err
	}
	input := model.ListPositionsInput{TripID: id, Limit: int(r.GetLimit())}
	if r.GetFrom() != nil {
		at, err := convert.Time(r.GetFrom())
		if err != nil {
			return nil, err
		}
		input.From = &at
	}
	if r.GetTo() != nil {
		at, err := convert.Time(r.GetTo())
		if err != nil {
			return nil, err
		}
		input.To = &at
	}
	values, err := h.usecase.List(ctx, input)
	if err != nil {
		return nil, err
	}
	result := &pb.ListPositionsResponse{Positions: make([]*pb.Position, 0, len(values))}
	for _, value := range values {
		result.Positions = append(result.Positions, convert.Position(value))
	}
	return result, nil
}
