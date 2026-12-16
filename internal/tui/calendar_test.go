package tui

import (
	"testing"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
)

func calendarWeek() []aptus.DaySlots {
	slots := []string{"07:00 - 10:00", "10:00 - 13:00", "13:00 - 16:00", "19:00 - 22:00"}
	days := make([]aptus.DaySlots, 7)
	for i := range days {
		for _, s := range slots {
			days[i].Intervals = append(days[i].Intervals, aptus.Interval{TimeSlot: s})
		}
	}
	return days
}

func TestCalTodayColFindsTodayInLoadedWeek(t *testing.T) {
	// 2026-12-09 is a Wednesday: column 2 of the week starting Monday 7th.
	m := Model{calPassDate: "2026-12-09", days: calendarWeek()}
	now := time.Date(2026, 12, 9, 11, 0, 0, 0, time.Local)
	if got := m.calTodayCol(now); got != 2 {
		t.Fatalf("calTodayCol = %d, want 2", got)
	}

	m.calPassDate = "2026-12-16"
	if got := m.calTodayCol(now); got != -1 {
		t.Fatalf("calTodayCol for next week = %d, want -1", got)
	}
}

func TestCalNowRowPicksRunningOrNextSlot(t *testing.T) {
	m := Model{days: calendarWeek()}
	cases := []struct {
		clock string
		want  int
	}{
		{"06:00", 0}, // before the first slot
		{"08:30", 0}, // during the first slot
		{"10:00", 1}, // first slot just ended
		{"17:00", 3}, // between slots
		{"23:00", 3}, // all slots done
	}
	for _, c := range cases {
		now, _ := time.ParseInLocation("2006-01-02 15:04", "2026-12-09 "+c.clock, time.Local)
		if got := m.calNowRow(0, now); got != c.want {
			t.Errorf("calNowRow at %s = %d, want %d", c.clock, got, c.want)
		}
	}
}

func TestBrowseCalendarOpensFirstRoomDirectly(t *testing.T) {
	m := Model{calGroupIdx: 3, calPassDate: "2026-01-05"}
	result, cmd := m.openCalendar()
	m = result.(Model)
	if m.screen != screenCalendar || !m.loading || cmd == nil {
		t.Fatalf("openCalendar: screen = %v, loading = %v, cmd nil = %v", m.screen, m.loading, cmd == nil)
	}
	if m.calGroupIdx != 0 || m.calPassDate != "" || !m.calJumpToNow {
		t.Fatalf("openCalendar did not reset to first room and today: %+v", m)
	}

	// Rooms arrive unsorted; the calendar opens on the first by name.
	result, cmd = m.Update(groupsFetchedMsg{groups: []aptus.BookingGroup{
		{ID: 2, Name: "Laundry room 2"},
		{ID: 1, Name: "Laundry room 1"},
	}})
	m = result.(Model)
	if cmd == nil || !m.loading || m.screen != screenCalendar {
		t.Fatalf("groups fetched: expected a calendar fetch on the calendar screen")
	}
	if m.groups[m.calGroupIdx].ID != 1 {
		t.Fatalf("calendar room = %+v, want Laundry room 1", m.groups[m.calGroupIdx])
	}

	// No rooms: stay put instead of fetching a calendar for a missing room.
	m = Model{screen: screenCalendar}
	if _, cmd = m.Update(groupsFetchedMsg{}); cmd != nil {
		t.Fatal("empty room list still triggered a calendar fetch")
	}
}
