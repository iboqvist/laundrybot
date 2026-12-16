package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/state"
	"github.com/iboqvist/laundrybot/internal/watch"
)

// fakeAPI records calls and returns canned data.
type fakeAPI struct {
	aptus.API // Login is a no-op via embedding of nil; only used methods matter

	bookCalls   [][3]any
	unbookCalls []int
	bookErr     error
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
	return f.bookErr
}
func (f *fakeAPI) Unbook(_ context.Context, bookingID int) error {
	f.unbookCalls = append(f.unbookCalls, bookingID)
	return nil
}

func newTestServer(t *testing.T) (*fakeAPI, *state.File, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	store := &state.File{
		WatchesPath:  filepath.Join(dir, "watches.json"),
		SchedulePath: filepath.Join(dir, "schedule.json"),
	}
	fake := &fakeAPI{}
	return fake, store, New(fake, store, "sekrit").Handler()
}

func do(t *testing.T, h http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAuthRequired(t *testing.T) {
	_, _, h := newTestServer(t)
	for _, token := range []string{"", "wrong"} {
		rec := do(t, h, http.MethodGet, "/api/bookings", token, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("token %q: code = %d, want 401", token, rec.Code)
		}
	}
	if rec := do(t, h, http.MethodGet, "/api/bookings", "sekrit", nil); rec.Code != http.StatusOK {
		t.Errorf("correct token: code = %d, want 200", rec.Code)
	}
}

func TestBookingsEndpoint(t *testing.T) {
	_, _, h := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/api/bookings", "sekrit", nil)
	var bookings []aptus.Booking
	if err := json.Unmarshal(rec.Body.Bytes(), &bookings); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(bookings) != 1 || bookings[0].BookingID != 7 {
		t.Fatalf("bookings = %+v", bookings)
	}
}

func TestSlotsCountParam(t *testing.T) {
	_, _, h := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/api/slots?count=25", "sekrit", nil)
	var slots []aptus.AvailableSlot
	if err := json.Unmarshal(rec.Body.Bytes(), &slots); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(slots) != 1 || slots[0].PassNo != 25 {
		t.Fatalf("slots = %+v", slots)
	}
}

func TestCalendarParams(t *testing.T) {
	_, _, h := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/api/calendar?group_id=3&pass_date=2027-01-05", "sekrit", nil)
	var days []aptus.DaySlots
	if err := json.Unmarshal(rec.Body.Bytes(), &days); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(days) != 1 || days[0].Weekday != "2027-01-05" {
		t.Fatalf("days = %+v", days)
	}
	if rec := do(t, h, http.MethodGet, "/api/calendar?group_id=x", "sekrit", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad group_id: code = %d, want 400", rec.Code)
	}
}

func TestBookAndUnbook(t *testing.T) {
	fake, _, h := newTestServer(t)
	rec := do(t, h, http.MethodPost, "/api/book", "sekrit",
		map[string]any{"pass_no": 2, "pass_date": "2027-01-05", "group_id": 3})
	if rec.Code != http.StatusOK {
		t.Fatalf("book: code = %d body = %s", rec.Code, rec.Body.String())
	}
	if len(fake.bookCalls) != 1 || fake.bookCalls[0] != [3]any{2, "2027-01-05", 3} {
		t.Fatalf("bookCalls = %+v", fake.bookCalls)
	}

	rec = do(t, h, http.MethodPost, "/api/unbook", "sekrit", map[string]any{"booking_id": 9})
	if rec.Code != http.StatusOK {
		t.Fatalf("unbook: code = %d", rec.Code)
	}
	if len(fake.unbookCalls) != 1 || fake.unbookCalls[0] != 9 {
		t.Fatalf("unbookCalls = %+v", fake.unbookCalls)
	}
}

func TestBookErrorSurfaces(t *testing.T) {
	fake := &fakeAPI{bookErr: os.ErrDeadlineExceeded}
	srv := New(fake, nil, "t")
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"pass_no":1,"pass_date":"2027-01-05","group_id":3}`)
	req := httptest.NewRequest(http.MethodPost, "/api/book", body)
	req.Header.Set("Authorization", "Bearer t")
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("code = %d, want 502", rec.Code)
	}
	var e struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Error == "" {
		t.Fatalf("body = %s err = %v", rec.Body.String(), err)
	}
}

func TestWatchesEndpoints(t *testing.T) {
	_, _, h := newTestServer(t)
	future := time.Now().AddDate(1, 0, 0)
	w1 := watch.Watch{GroupID: 3, GroupName: "Tvättstuga A - Grupp 1", TimeSlot: "07:00 - 10:00", TargetDate: future}
	w2 := watch.Watch{GroupID: 4, GroupName: "Tvättstuga A - Grupp 2", TimeSlot: "10:00 - 13:00", TargetDate: future}

	decode := func(rec *httptest.ResponseRecorder) []watch.Watch {
		t.Helper()
		var out []watch.Watch
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v (body %s)", err, rec.Body.String())
		}
		return out
	}

	// Add two watches; each call returns the resulting list.
	rec := do(t, h, http.MethodPost, "/api/watches", "sekrit", w1)
	if got := decode(rec); len(got) != 1 || got[0].GroupID != 3 {
		t.Fatalf("after add w1: %+v", got)
	}
	rec = do(t, h, http.MethodPost, "/api/watches", "sekrit", w2)
	if got := decode(rec); len(got) != 2 {
		t.Fatalf("after add w2: %+v", got)
	}
	// Adding an equal watch is a no-op.
	rec = do(t, h, http.MethodPost, "/api/watches", "sekrit", w1)
	if got := decode(rec); len(got) != 2 {
		t.Fatalf("after duplicate add: %+v", got)
	}

	// Remove by index.
	rec = do(t, h, http.MethodDelete, "/api/watches?index=0", "sekrit", nil)
	if got := decode(rec); len(got) != 1 || got[0].GroupID != 4 {
		t.Fatalf("after delete 0: %+v", got)
	}
	if rec := do(t, h, http.MethodDelete, "/api/watches?index=9", "sekrit", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("out-of-range delete: code = %d, want 400", rec.Code)
	}
	if rec := do(t, h, http.MethodDelete, "/api/watches?index=x", "sekrit", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad index: code = %d, want 400", rec.Code)
	}

	// Remove many (delta removal used by poll loops): unknown entries ignored.
	rec = do(t, h, http.MethodPost, "/api/watches/remove", "sekrit", []watch.Watch{w2, w1})
	if got := decode(rec); len(got) != 0 {
		t.Fatalf("after remove-many: %+v", got)
	}
}

func TestScheduleRoundTrip(t *testing.T) {
	_, store, h := newTestServer(t)
	cfg := schedule.Default()
	cfg.Enabled = true
	cfg.Groups = []string{"Grupp 2"}
	if err := store.SaveSchedule(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	rec := do(t, h, http.MethodGet, "/api/schedule", "sekrit", nil)
	var got schedule.Config
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.Enabled || len(got.Groups) != 1 {
		t.Fatalf("schedule = %+v", got)
	}

	got.Enabled = false
	rec = do(t, h, http.MethodPut, "/api/schedule", "sekrit", got)
	if rec.Code != http.StatusOK {
		t.Fatalf("put schedule: code = %d body = %s", rec.Code, rec.Body.String())
	}
	reloaded, err := store.LoadSchedule(context.Background())
	if err != nil || reloaded.Enabled {
		t.Fatalf("reloaded = %+v err = %v", reloaded, err)
	}
}

func TestPutScheduleRejectsInvalidConfig(t *testing.T) {
	_, _, h := newTestServer(t)
	rec := do(t, h, http.MethodPut, "/api/schedule", "sekrit",
		map[string]any{"targetBookings": 0, "spacingDays": 3, "earliestStart": "99:99"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400", rec.Code)
	}
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &e) != nil || !strings.Contains(e.Error, "invalid schedule") {
		t.Fatalf("body = %s", rec.Body.String())
	}

	// An unbounded searchDays would wedge the poll loop in portal requests.
	rec = do(t, h, http.MethodPut, "/api/schedule", "sekrit",
		map[string]any{"targetBookings": 1, "spacingDays": 3, "searchDays": 100000000})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("huge searchDays: code = %d, want 400", rec.Code)
	}
}
