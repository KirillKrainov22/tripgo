package server_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/KirillKrainov22/tripgo/internal/domain/trip"
	pb "github.com/KirillKrainov22/tripgo/internal/generated/trip/v1"
	"github.com/KirillKrainov22/tripgo/internal/grpc/server"
	savehandler "github.com/KirillKrainov22/tripgo/internal/grpc/trip/addposition"
	createhandler "github.com/KirillKrainov22/tripgo/internal/grpc/trip/create"
	finishhandler "github.com/KirillKrainov22/tripgo/internal/grpc/trip/finish"
	gethandler "github.com/KirillKrainov22/tripgo/internal/grpc/trip/get"
	listhandler "github.com/KirillKrainov22/tripgo/internal/grpc/trip/listpositions"
	"github.com/KirillKrainov22/tripgo/internal/model"
)

const invalidUUID = "bad"

type realHandlersFixture struct {
	client   pb.TripServiceClient
	creator  *MocktripCreator
	getter   *MocktripGetter
	finisher *MocktripFinisher
	saver    *MockpositionSaver
	lister   *MockpositionLister
	ctx      context.Context
	trip     trip.Trip
	position trip.Position
}

func realHandlers(t *testing.T) *realHandlersFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &realHandlersFixture{creator: NewMocktripCreator(ctrl), getter: NewMocktripGetter(ctrl), finisher: NewMocktripFinisher(ctrl), saver: NewMockpositionSaver(ctrl), lister: NewMockpositionLister(ctrl)}
	f.trip = trip.New(uuid.New(), trip.Data{UserID: uuid.New(), DriverID: uuid.New(), StartPoint: trip.Coordinates{Latitude: 12, Longitude: 34}, EndPoint: trip.Coordinates{Latitude: 56, Longitude: 78}, Price: 1450}, time.Unix(1_730_000_000, 123_000_000))
	f.position = trip.Position{ID: 42, TripID: f.trip.ID, Coordinates: f.trip.StartPoint, RecordedAt: f.trip.StartedAt}
	srv, err := server.New(server.Handlers{Create: createhandler.New(f.creator).Handle, Get: gethandler.New(f.getter).Handle, Finish: finishhandler.New(f.finisher).Handle, AddPosition: savehandler.New(f.saver).Handle, ListPositions: listhandler.New(f.lister).Handle}, slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewMeterProvider().Meter("test"), tracenoop.NewTracerProvider())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.GracefulStop)
	listener := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(listener) }()
	conn, err := grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	f.client = pb.NewTripServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	f.ctx = ctx
	return f
}

func (f *realHandlersFixture) createRequest() *pb.CreateTripRequest {
	return &pb.CreateTripRequest{UserId: f.trip.UserID.String(), DriverId: f.trip.DriverID.String(), StartPoint: &pb.Coordinates{Latitude: 12, Longitude: 34}, EndPoint: &pb.Coordinates{Latitude: 56, Longitude: 78}, Price: 1450}
}

func TestRealHandlersUsecaseResults(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code codes.Code
	}{
		{"success", nil, codes.OK}, {"validation", trip.NewValidationError("invalid input"), codes.InvalidArgument}, {"not_found", trip.ErrTripNotFound, codes.NotFound}, {"completed", trip.ErrTripCompleted, codes.FailedPrecondition}, {"busy", trip.ErrDriverBusy, codes.AlreadyExists}, {"internal", errors.New("private SQL detail"), codes.Internal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := realHandlers(t)
			f.creator.EXPECT().Create(gomock.Any(), model.CreateTripInput{Data: f.trip.Data}).Return(model.CreateTripResult{Trip: f.trip}, tc.err)
			f.getter.EXPECT().Get(gomock.Any(), f.trip.ID).Return(f.trip, tc.err)
			f.finisher.EXPECT().Finish(gomock.Any(), f.trip.ID).Return(f.trip, tc.err)
			f.saver.EXPECT().Save(gomock.Any(), model.SavePositionInput{TripID: f.trip.ID, Coordinates: f.position.Coordinates, RecordedAt: f.position.RecordedAt}).Return(f.position, tc.err)
			f.lister.EXPECT().List(gomock.Any(), model.ListPositionsInput{TripID: f.trip.ID}).Return([]trip.Position{f.position}, tc.err)
			check := func(err error) {
				t.Helper()
				if status.Code(err) != tc.code {
					t.Fatalf("want %s, got %v", tc.code, err)
				}
			}
			created, err := f.client.CreateTrip(f.ctx, f.createRequest())
			check(err)
			if err == nil && (created.Id != f.trip.ID.String() || created.UserId != f.trip.UserID.String() || created.DriverId != f.trip.DriverID.String() || created.Price != 1450 || created.StartPoint.Latitude != 12 || created.EndPoint.Longitude != 78 || !created.StartedAt.AsTime().Equal(f.trip.StartedAt)) {
				t.Fatal("create response conversion")
			}
			got, err := f.client.GetTrip(f.ctx, &pb.GetTripRequest{TripId: f.trip.ID.String()})
			check(err)
			if err == nil && got.Id != f.trip.ID.String() {
				t.Fatal("get response conversion")
			}
			finished, err := f.client.FinishTrip(f.ctx, &pb.FinishTripRequest{TripId: f.trip.ID.String()})
			check(err)
			if err == nil && finished.Id != f.trip.ID.String() {
				t.Fatal("finish response conversion")
			}
			point, err := f.client.AddPosition(f.ctx, &pb.AddPositionRequest{TripId: f.trip.ID.String(), Coordinates: &pb.Coordinates{Latitude: 12, Longitude: 34}, RecordedAt: timestamppb.New(f.position.RecordedAt)})
			check(err)
			if err == nil && (point.Id != 42 || point.TripId != f.trip.ID.String() || !point.RecordedAt.AsTime().Equal(f.position.RecordedAt)) {
				t.Fatal("position response conversion")
			}
			positions, err := f.client.ListPositions(f.ctx, &pb.ListPositionsRequest{TripId: f.trip.ID.String()})
			check(err)
			if err == nil && (len(positions.Positions) != 1 || positions.Positions[0].Id != 42) {
				t.Fatal("list response conversion")
			}
		})
	}
}

func TestRealHandlersRejectMalformedRequests(t *testing.T) {
	cases := []struct {
		name string
		call func(*realHandlersFixture) error
	}{
		{"create_missing_user", func(f *realHandlersFixture) error {
			r := f.createRequest()
			r.UserId = ""
			_, err := f.client.CreateTrip(f.ctx, r)
			return err
		}},
		{"create_invalid_driver", func(f *realHandlersFixture) error {
			r := f.createRequest()
			r.DriverId = invalidUUID
			_, err := f.client.CreateTrip(f.ctx, r)
			return err
		}},
		{"create_missing_start", func(f *realHandlersFixture) error {
			r := f.createRequest()
			r.StartPoint = nil
			_, err := f.client.CreateTrip(f.ctx, r)
			return err
		}},
		{"create_missing_end", func(f *realHandlersFixture) error {
			r := f.createRequest()
			r.EndPoint = nil
			_, err := f.client.CreateTrip(f.ctx, r)
			return err
		}},
		{"create_nan", func(f *realHandlersFixture) error {
			r := f.createRequest()
			r.StartPoint.Latitude = math.NaN()
			_, err := f.client.CreateTrip(f.ctx, r)
			return err
		}},
		{"get_invalid_id", func(f *realHandlersFixture) error {
			_, err := f.client.GetTrip(f.ctx, &pb.GetTripRequest{TripId: invalidUUID})
			return err
		}},
		{"finish_invalid_id", func(f *realHandlersFixture) error {
			_, err := f.client.FinishTrip(f.ctx, &pb.FinishTripRequest{})
			return err
		}},
		{"add_invalid_id", func(f *realHandlersFixture) error {
			_, err := f.client.AddPosition(f.ctx, &pb.AddPositionRequest{TripId: invalidUUID})
			return err
		}},
		{"add_missing_point", func(f *realHandlersFixture) error {
			_, err := f.client.AddPosition(f.ctx, &pb.AddPositionRequest{TripId: f.trip.ID.String()})
			return err
		}},
		{"add_missing_time", func(f *realHandlersFixture) error {
			_, err := f.client.AddPosition(f.ctx, &pb.AddPositionRequest{TripId: f.trip.ID.String(), Coordinates: &pb.Coordinates{}})
			return err
		}},
		{"add_bad_time", func(f *realHandlersFixture) error {
			_, err := f.client.AddPosition(f.ctx, &pb.AddPositionRequest{TripId: f.trip.ID.String(), Coordinates: &pb.Coordinates{}, RecordedAt: &timestamppb.Timestamp{Nanos: -1}})
			return err
		}},
		{"list_invalid_id", func(f *realHandlersFixture) error {
			_, err := f.client.ListPositions(f.ctx, &pb.ListPositionsRequest{})
			return err
		}},
		{"list_bad_from", func(f *realHandlersFixture) error {
			_, err := f.client.ListPositions(f.ctx, &pb.ListPositionsRequest{TripId: f.trip.ID.String(), From: &timestamppb.Timestamp{Nanos: -1}})
			return err
		}},
		{"list_bad_to", func(f *realHandlersFixture) error {
			_, err := f.client.ListPositions(f.ctx, &pb.ListPositionsRequest{TripId: f.trip.ID.String(), To: &timestamppb.Timestamp{Seconds: 253402300800}})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := realHandlers(t)
			if err := tc.call(f); status.Code(err) != codes.InvalidArgument {
				t.Fatalf("expected validation before usecase, got %v", err)
			}
		})
	}
}

func TestRealHandlerForwardsRouteFilters(t *testing.T) {
	f := realHandlers(t)
	from, to := f.position.RecordedAt, f.position.RecordedAt.Add(time.Minute)
	f.lister.EXPECT().List(gomock.Any(), model.ListPositionsInput{TripID: f.trip.ID, From: &from, To: &to, Limit: 1}).Return([]trip.Position{f.position}, nil)
	result, err := f.client.ListPositions(f.ctx, &pb.ListPositionsRequest{TripId: f.trip.ID.String(), From: timestamppb.New(from), To: timestamppb.New(to), Limit: 1})
	if err != nil || len(result.GetPositions()) != 1 || result.Positions[0].Id != f.position.ID {
		t.Fatalf("route=%v err=%v", result, err)
	}
}
