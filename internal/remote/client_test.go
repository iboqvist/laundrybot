package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iboqvist/laundrybot/internal/api"
	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/state"
	"github.com/iboqvist/laundrybot/internal/watch"
)

// TestRoundTripAgainstServer runs the remote client against a real API server
// backed by a fake portal client and a file store — the exact path a TUI
// client takes against `laundrybot --serve`.
func TestRoundTripAgainstServer(t *testing.T) {
	fake := &fakeAPI{}
	dir := t.TempDir()
	store := &state.File{
		WatchesPath:  filepath.Join(dir, "watches.json"),
		SchedulePath: filepath.Join(dir, "schedule.json"),
	}
	srv := httptest.NewServer(api.New(fake, store, "sekrit").Handler())
	defer srv.Close()

	c := New(srv.URL, "sekrit")

	if err := c.Login(context.Background()); err != nil {
		t.Fatalf("Login: %v", err)
	}

	bookings, err := c.GetMyBookings(context.Background())
	if err != nil || len(bookings) != 1 || bookings[0].BookingID != 7 {
		t.Fatalf("bookings = %+v err = %v", bookings, err)
	}

	slots, err := c.GetFirstAvailable(context.Background(), 12)
	if err != nil || len(slots) != 1 || slots[0].PassNo != 12 {
		t.Fatalf("slots = %+v err = %v", slots, err)
	}

	groups, err := c.GetBookingGroups(context.Background())
	if err != nil || len(groups) != 1 || groups[0].ID != 3 {
		t.Fatalf("groups = %+v err = %v", groups, err)
	}

	days, err := c.GetWeekCalendar(context.Background(), 3, "2027-01-05")
	if err != nil || len(days) != 1 || days[0].Weekday != "2027-01-05" {
		t.Fatalf("days = %+v err = %v", days, err)
	}

	if err := c.BookSlot(context.Background(), 2, "2027-01-05", 3); err != nil {
		t.Fatalf("BookSlot: %v", err)
	}
	if len(fake.bookCalls) != 1 || fake.bookCalls[0] != [3]any{2, "2027-01-05", 3} {
		t.Fatalf("bookCalls = %+v", fake.bookCalls)
	}
	if err := c.Unbook(context.Background(), 9); err != nil {
		t.Fatalf("Unbook: %v", err)
	}
	if len(fake.unbookCalls) != 1 || fake.unbookCalls[0] != 9 {
		t.Fatalf("unbookCalls = %+v", fake.unbookCalls)
	}

	// Watches: mutate through the client, verify the server's list.
	target := watch.Watch{GroupID: 3, GroupName: "Tvättstuga A - Grupp 1", TimeSlot: "07:00 - 10:00", TargetDate: time.Now().AddDate(1, 0, 0)}
	watches, err := c.AddWatch(context.Background(), target)
	if err != nil || len(watches) != 1 || !watches[0].Equal(target) {
		t.Fatalf("AddWatch: watches = %+v err = %v", watches, err)
	}
	if watches, err = c.LoadWatches(context.Background()); err != nil || len(watches) != 1 {
		t.Fatalf("LoadWatches: watches = %+v err = %v", watches, err)
	}
	if watches, err = c.RemoveWatch(context.Background(), 0); err != nil || len(watches) != 0 {
		t.Fatalf("RemoveWatch: watches = %+v err = %v", watches, err)
	}
	if _, err = c.AddWatch(context.Background(), target); err != nil {
		t.Fatalf("AddWatch again: %v", err)
	}
	if watches, err = c.RemoveWatches(context.Background(), []watch.Watch{target}); err != nil || len(watches) != 0 {
		t.Fatalf("RemoveWatches: watches = %+v err = %v", watches, err)
	}

	// Schedule round trip.
	cfg := schedule.Default()
	cfg.Enabled = true
	cfg.Groups = []string{"Grupp 2"}
	if err := c.SaveSchedule(context.Background(), cfg); err != nil {
		t.Fatalf("SaveSchedule: %v", err)
	}
	got, err := c.LoadSchedule(context.Background())
	if err != nil || !got.Enabled || len(got.Groups) != 1 {
		t.Fatalf("schedule = %+v err = %v", got, err)
	}
}

func TestErrorsCarryMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": "portal is down"})
	}))
	defer srv.Close()

	c := New(srv.URL, "t")
	_, err := c.GetMyBookings(context.Background())
	if err == nil || !strings.Contains(err.Error(), "portal is down") {
		t.Fatalf("err = %v", err)
	}
}

func TestUnauthorizedIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sekrit" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode([]aptus.Booking{})
	}))
	defer srv.Close()

	c := New(srv.URL, "wrong-token")
	if err := c.Login(context.Background()); err == nil {
		t.Fatal("Login with wrong token succeeded")
	}
	if _, err := c.GetMyBookings(context.Background()); err == nil {
		t.Fatal("GetMyBookings with wrong token succeeded")
	}
}

func TestNetworkErrorDoesNotLeakToken(t *testing.T) {
	c := New("http://127.0.0.1:1", "tk_secret")
	err := c.Login(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "tk_secret") {
		t.Fatalf("token leaked: %v", err)
	}
}

// fakeAPI records calls and returns canned data.
type fakeAPI struct {
	aptus.API

	bookCalls   [][3]any
	unbookCalls []int
}

func (f *fakeAPI) Login(context.Context) error { return nil }
func (f *fakeAPI) GetMyBookings(context.Context) ([]aptus.Booking, error) {
	return []aptus.Booking{{BookingID: 7, TimeSlot: "07:00 - 10:00", DateStr: "2027-01-04", Group: "Grupp 1"}}, nil
}
func (f *fakeAPI) GetFirstAvailable(_ context.Context, count int) ([]aptus.AvailableSlot, error) {
	return []aptus.AvailableSlot{{PassNo: count, PassDate: "2027-01-05", BookingGroupID: 3}}, nil
}
func (f *fakeAPI) GetBookingGroups(context.Context) ([]aptus.BookingGroup, error) {
	return []aptus.BookingGroup{{ID: 3, Name: "Tvättstuga A - Grupp 1"}}, nil
}
func (f *fakeAPI) GetWeekCalendar(_ context.Context, groupID int, passDate string) ([]aptus.DaySlots, error) {
	return []aptus.DaySlots{{Weekday: passDate, DayNum: strings.TrimSpace(http.StatusText(groupID))}}, nil
}
func (f *fakeAPI) BookSlot(_ context.Context, passNo int, passDate string, groupID int) error {
	f.bookCalls = append(f.bookCalls, [3]any{passNo, passDate, groupID})
	return nil
}
func (f *fakeAPI) Unbook(_ context.Context, bookingID int) error {
	f.unbookCalls = append(f.unbookCalls, bookingID)
	return nil
}
