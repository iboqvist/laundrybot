package watch

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
)

func date(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

func TestExpired(t *testing.T) {
	w := Watch{TargetDate: date(2026, 5, 6), TimeSlot: "07:00 - 10:00"}
	t.Run("before deadline", func(t *testing.T) {
		now := time.Date(2026, 5, 6, 7, 30, 0, 0, time.Local)
		if Expired(w, now) {
			t.Fatal("should not be expired 30min after start")
		}
	})
	t.Run("after deadline", func(t *testing.T) {
		now := time.Date(2026, 5, 6, 8, 30, 0, 0, time.Local)
		if !Expired(w, now) {
			t.Fatal("should be expired 90min after start")
		}
	})
	t.Run("malformed slot is never expired", func(t *testing.T) {
		bad := Watch{TargetDate: date(2020, 1, 1), TimeSlot: "garbage"}
		if Expired(bad, time.Now()) {
			t.Fatal("malformed slot should not report expired")
		}
	})
}

func TestSort(t *testing.T) {
	ws := []Watch{
		{TargetDate: date(2026, 5, 8), TimeSlot: "07:00 - 10:00"},
		{TargetDate: date(2026, 5, 6), TimeSlot: "10:00 - 13:00"},
		{TargetDate: date(2026, 5, 6), TimeSlot: "07:00 - 10:00"},
	}
	Sort(ws)
	if !ws[0].TargetDate.Equal(date(2026, 5, 6)) || ws[0].TimeSlot != "07:00 - 10:00" {
		t.Fatalf("first watch wrong: %+v", ws[0])
	}
	if !ws[2].TargetDate.Equal(date(2026, 5, 8)) {
		t.Fatalf("last watch wrong: %+v", ws[2])
	}
}

func TestSaveLoadRoundtrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "watches.json")
	in := []Watch{
		{GroupID: 7, GroupName: "Foo", TargetDate: date(2099, 1, 5), TimeSlot: "07:00 - 10:00"},
	}
	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || !out[0].Equal(in[0]) {
		t.Fatalf("roundtrip mismatch: %+v vs %+v", out, in)
	}
}

func TestLoadMissingFile(t *testing.T) {
	out, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("missing file should not error: %v", err)
	}
	if out != nil {
		t.Fatalf("expected nil, got %+v", out)
	}
}

func TestLoadDropsExpired(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "watches.json")
	in := []Watch{
		{GroupID: 1, TargetDate: date(2000, 1, 1), TimeSlot: "07:00 - 10:00"}, // long expired
		{GroupID: 2, TargetDate: date(2099, 1, 1), TimeSlot: "07:00 - 10:00"}, // future
	}
	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].GroupID != 2 {
		t.Fatalf("expected only future watch, got %+v", out)
	}
}

// fakeBooker implements the Booker interface for RunPass tests.
type fakeBooker struct {
	calendars map[string][]aptus.DaySlots // key: fmt("%d-%s", groupID, passDate)
	calls     int
	books     []bookCall
	bookErr   error
}

type bookCall struct {
	passNo, groupID int
	passDate        string
}

func (f *fakeBooker) GetWeekCalendar(_ context.Context, gid int, pd string) ([]aptus.DaySlots, error) {
	f.calls++
	key := strconv.Itoa(gid) + "-" + pd
	d, ok := f.calendars[key]
	if !ok {
		return nil, errors.New("not found")
	}
	return d, nil
}

func (f *fakeBooker) BookSlot(_ context.Context, passNo int, pd string, gid int) error {
	f.books = append(f.books, bookCall{passNo, gid, pd})
	return f.bookErr
}

func TestRunPassBooksFreeSlot(t *testing.T) {
	target := date(2026, 5, 6)
	slot := aptus.Interval{
		TimeSlot: "07:00 - 10:00",
		Status:   aptus.StatusFree,
		BookURL:  "Book?passNo=42&passDate=2026-05-06&bookingGroupId=10",
	}
	cal := []aptus.DaySlots{{
		Weekday:   "Onsdag",
		DayNum:    "6",
		Intervals: []aptus.Interval{slot},
	}}
	booker := &fakeBooker{calendars: map[string][]aptus.DaySlots{
		"10-2026-05-06": cal,
	}}
	w := Watch{GroupID: 10, TargetDate: target, TimeSlot: "07:00 - 10:00"}

	res := RunPass(context.Background(), booker, []Watch{w}, target)
	if len(res.Booked) != 1 {
		t.Fatalf("expected 1 booked, got %d", len(res.Booked))
	}
	if len(booker.books) != 1 || booker.books[0].passNo != 42 {
		t.Fatalf("unexpected book calls: %+v", booker.books)
	}
}

func TestRunPassDedupsCalendarFetch(t *testing.T) {
	target := date(2026, 5, 6)
	cal := []aptus.DaySlots{{
		Weekday: "Onsdag",
		DayNum:  "6",
		Intervals: []aptus.Interval{
			{TimeSlot: "07:00 - 10:00", Status: aptus.StatusUnavailable},
			{TimeSlot: "10:00 - 13:00", Status: aptus.StatusUnavailable},
		},
	}}
	booker := &fakeBooker{calendars: map[string][]aptus.DaySlots{
		"10-2026-05-06": cal,
	}}
	ws := []Watch{
		{GroupID: 10, TargetDate: target, TimeSlot: "07:00 - 10:00"},
		{GroupID: 10, TargetDate: target, TimeSlot: "10:00 - 13:00"},
	}

	RunPass(context.Background(), booker, ws, target)
	if booker.calls != 1 {
		t.Fatalf("expected 1 calendar fetch, got %d", booker.calls)
	}
}

func TestRunPassDropsExpired(t *testing.T) {
	expired := Watch{TargetDate: date(2000, 1, 1), TimeSlot: "07:00 - 10:00"}
	booker := &fakeBooker{}
	res := RunPass(context.Background(), booker, []Watch{expired}, time.Now())
	if res.Expired != 1 {
		t.Fatalf("expected 1 expired, got %d", res.Expired)
	}
	if len(res.Remaining) != 0 {
		t.Fatalf("expired watch should not be in remaining")
	}
}

func TestDesc(t *testing.T) {
	w := Watch{
		GroupID:    1,
		GroupName:  "Foo",
		TargetDate: date(2026, 5, 6),
		TimeSlot:   "07:00 - 10:00",
	}
	got := w.Desc()
	want := "Ons 6 Maj 07:00 - 10:00 — Foo"
	if got != want {
		t.Fatalf("Desc(): got %q want %q", got, want)
	}
}
