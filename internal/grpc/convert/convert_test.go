package convert_test

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
	"github.com/KirillKrainov22/tripgo/internal/grpc/convert"
)

func TestConversions(t *testing.T) {
	if _, err := convert.ID("bad"); err == nil {
		t.Fatal("invalid UUID accepted")
	}
	if _, err := convert.ID(uuid.Nil.String()); err == nil {
		t.Fatal("zero UUID accepted")
	}
	if _, err := convert.Coordinates(nil); err == nil {
		t.Fatal("missing coordinates accepted")
	}
	if _, err := convert.Coordinates(&pb.Coordinates{Latitude: math.NaN()}); err == nil {
		t.Fatal("NaN accepted")
	}
	if _, err := convert.Time(nil); err == nil {
		t.Fatal("missing time accepted")
	}
	if _, err := convert.Time(&timestamppb.Timestamp{Seconds: 253402300800}); err == nil {
		t.Fatal("invalid time accepted")
	}
	if convert.Timestamp(time.Time{}) != nil {
		t.Fatal("zero time must be absent")
	}
	now := time.Now().UTC()
	at, err := convert.Time(convert.Timestamp(now))
	if err != nil || !now.Equal(at) {
		t.Fatalf("time round trip: %v", err)
	}
	point := trip.Coordinates{Latitude: 12, Longitude: 34}
	got, err := convert.Coordinates(convert.Point(point))
	if err != nil || got != point {
		t.Fatal("coordinates round trip")
	}
	value := trip.New(uuid.New(), trip.Data{UserID: uuid.New(), DriverID: uuid.New(), StartPoint: point}, now)
	result := convert.Trip(value)
	if result.LastPositionAt != nil || result.FinishedAt != nil || result.Status != pb.TripStatus_TRIP_STATUS_ACTIVE {
		t.Fatal("active trip")
	}
	value.LastPositionAt = &now
	if err := value.Finish(now); err != nil {
		t.Fatal(err)
	}
	result = convert.Trip(value)
	if result.LastPositionAt == nil || !result.LastPositionAt.AsTime().Equal(now) || result.FinishedAt == nil || result.Status != pb.TripStatus_TRIP_STATUS_COMPLETED {
		t.Fatal("completed trip")
	}
}
