package listpositions

import (
	"context"

	"github.com/google/uuid"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
	"github.com/KirillKrainov22/tripgo/internal/grpc/convert"
)

type (
	lister interface {
		List(context.Context, uuid.UUID) ([]trip.Position, error)
	}
	Handler struct{ usecase lister }
)

func New(usecase lister) *Handler { return &Handler{usecase: usecase} }
func (h *Handler) Handle(ctx context.Context, r *pb.ListPositionsRequest) (*pb.ListPositionsResponse, error) {
	id, err := convert.ID(r.GetTripId())
	if err != nil {
		return nil, err
	}
	if r.GetLimit() < 0 {
		return nil, trip.NewValidationError("limit must be nonnegative")
	}
	if r.GetFrom() != nil {
		if _, err := convert.Time(r.GetFrom()); err != nil {
			return nil, err
		}
	}
	if r.GetTo() != nil {
		if _, err := convert.Time(r.GetTo()); err != nil {
			return nil, err
		}
	}
	if r.GetFrom() != nil && r.GetTo() != nil && r.From.AsTime().After(r.To.AsTime()) {
		return nil, trip.NewValidationError("from must not be after to")
	}
	values, err := h.usecase.List(ctx, id)
	if err != nil {
		return nil, err
	}
	result := &pb.ListPositionsResponse{Positions: make([]*pb.Position, 0, len(values))}
	for _, value := range values {
		if r.GetFrom() != nil && value.RecordedAt.Before(r.From.AsTime()) {
			continue
		}
		if r.GetTo() != nil && value.RecordedAt.After(r.To.AsTime()) {
			continue
		}
		result.Positions = append(result.Positions, convert.Position(value))
		if r.GetLimit() > 0 && len(result.Positions) >= int(r.GetLimit()) {
			break
		}
	}
	return result, nil
}
