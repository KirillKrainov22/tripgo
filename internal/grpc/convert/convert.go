package convert

import (
	"math"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
)

func ID(value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, trip.NewValidationError("expected a nonzero UUID")
	}
	return id, nil
}

func Coordinates(value *pb.Coordinates) (trip.Coordinates, error) {
	if value == nil || math.IsNaN(value.Latitude) || math.IsNaN(value.Longitude) {
		return trip.Coordinates{}, trip.NewValidationError("coordinates are required and must be finite")
	}
	return trip.Coordinates{Latitude: value.Latitude, Longitude: value.Longitude}, nil
}

func Time(value *timestamppb.Timestamp) (time.Time, error) {
	if value == nil {
		return time.Time{}, trip.NewValidationError("timestamp is required")
	}
	if err := value.CheckValid(); err != nil {
		return time.Time{}, trip.NewValidationError("invalid timestamp")
	}
	return value.AsTime(), nil
}

func Timestamp(value time.Time) *timestamppb.Timestamp {
	if value.IsZero() {
		return nil
	}
	return timestamppb.New(value)
}

func Point(value trip.Coordinates) *pb.Coordinates {
	return &pb.Coordinates{Latitude: value.Latitude, Longitude: value.Longitude}
}

func Trip(value trip.Trip) *pb.Trip {
	state := pb.TripStatus_TRIP_STATUS_UNSPECIFIED
	switch value.Status {
	case trip.StatusActive:
		state = pb.TripStatus_TRIP_STATUS_ACTIVE
	case trip.StatusCompleted:
		state = pb.TripStatus_TRIP_STATUS_COMPLETED
	}
	result := &pb.Trip{Id: value.ID.String(), UserId: value.UserID.String(), DriverId: value.DriverID.String(), StartPoint: Point(value.StartPoint), EndPoint: Point(value.EndPoint), Price: value.Price, Status: state, StartedAt: Timestamp(value.StartedAt)}
	if value.FinishedAt != nil {
		result.FinishedAt = Timestamp(*value.FinishedAt)
	}
	if value.LastPositionAt != nil {
		result.LastPositionAt = Timestamp(*value.LastPositionAt)
	}
	return result
}

func Position(value trip.Position) *pb.Position {
	return &pb.Position{Id: value.ID, TripId: value.TripID.String(), Coordinates: Point(value.Coordinates), RecordedAt: Timestamp(value.RecordedAt)}
}
