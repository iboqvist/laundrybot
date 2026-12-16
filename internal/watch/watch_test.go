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

func testDate(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.Local)
}

func TestExpired(t *testing.T) {
	w := Watch{TargetDate: testDate(2026, 5, 6), TimeSlot: "07:00 - 10:00"}
	if Expired(w, time.Date(2026, 5, 6, 7, 30, 0, 0, time.Local)) {
		t.Fatal("watch expired before its useful window ended")
	}
	if !Expired(w, time.Date(2026, 5, 6, 8, 30, 0, 0, time.Local)) {
		t.Fatal("watch remained active after its useful window")
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watches.json")
	want := []Watch{{GroupID: 7, GroupName: "Foo", TargetDate: testDate(2099, 1, 5), TimeSlot: "07:00 - 10:00"}}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Equal(want[0]) {
		t.Fatalf("Load() = %+v, want %+v", got, want)
	}
}

type fakeBooker struct {
	calendars map[string][]aptus.DaySlots
	fetches   int
	books     int
	bookErr   error
}

func (f *fakeBooker) GetWeekCalendar(_ context.Context, groupID int, passDate string) ([]aptus.DaySlots, error) {
	f.fetches++
	days, ok := f.calendars[strconv.Itoa(groupID)+"-"+passDate]
	if !ok {
		return nil, errors.New("not found")
	}
	return days, nil
}

func (f *fakeBooker) BookSlot(_ context.Context, _ int, _ string, _ int) error {
	f.books++
	return f.bookErr
}

func TestRunPassBooksAndDeduplicatesFetches(t *testing.T) {
	target := testDate(2026, 5, 6)
	days := []aptus.DaySlots{{
		DayNum: "6",
		Intervals: []aptus.Interval{
			{TimeSlot: "07:00 - 10:00", Status: aptus.StatusUnavailable},
			{TimeSlot: "10:00\u00a0-\u00a013:00", Status: aptus.StatusFree, BookURL: "Book?passNo=42&passDate=2026-05-06&bookingGroupId=10"},
		},
	}}
	booker := &fakeBooker{calendars: map[string][]aptus.DaySlots{"10-2026-05-06": days}}
	watches := []Watch{
		{GroupID: 10, TargetDate: target, TimeSlot: "07:00 - 10:00"},
		{GroupID: 10, TargetDate: target, TimeSlot: "10:00 - 13:00"},
	}

	result := RunPass(context.Background(), booker, watches, target)
	if len(result.Booked) != 1 || booker.books != 1 {
		t.Fatalf("expected one booking, got result=%+v book calls=%d", result, booker.books)
	}
	if booker.fetches != 1 {
		t.Fatalf("calendar fetched %d times, want 1", booker.fetches)
	}
}

func TestRunPassDropsExpired(t *testing.T) {
	expired := Watch{TargetDate: testDate(2000, 1, 1), TimeSlot: "07:00 - 10:00"}
	result := RunPass(context.Background(), &fakeBooker{}, []Watch{expired}, time.Now())
	if result.Expired != 1 || len(result.Remaining) != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}
}
