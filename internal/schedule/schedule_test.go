package schedule

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
)

// fridayNoon is the reference "now": Friday 2026-07-24 12:00 local.
var fridayNoon = time.Date(2026, 7, 24, 12, 0, 0, 0, time.Local)

func date(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// fakeClient implements Client. Free slots are declared per (groupID, date,
// timeSlot); week calendars are synthesized on demand around any passDate.
type fakeClient struct {
	bookings []aptus.Booking
	groups   []aptus.BookingGroup
	free     map[string]bool // "gid|YYYY-MM-DD|slot"
	bookErr  error
	books    []string // keys booked, in order
}

func freeKey(gid int, d time.Time, slot string) string {
	return fmt.Sprintf("%d|%s|%s", gid, d.Format("2006-01-02"), slot)
}

func (f *fakeClient) GetMyBookings(context.Context) ([]aptus.Booking, error) {
	return f.bookings, nil
}

func (f *fakeClient) GetBookingGroups(context.Context) ([]aptus.BookingGroup, error) {
	return f.groups, nil
}

func (f *fakeClient) GetWeekCalendar(_ context.Context, gid int, passDate string) ([]aptus.DaySlots, error) {
	start, err := time.ParseInLocation("2006-01-02", passDate, time.Local)
	if err != nil {
		return nil, err
	}
	monday := mondayOf(start)
	var days []aptus.DaySlots
	for col := 0; col < 7; col++ {
		d := monday.AddDate(0, 0, col)
		day := aptus.DaySlots{Weekday: d.Weekday().String(), DayNum: strconv.Itoa(d.Day())}
		for _, slot := range []string{"07:00 - 10:00", "16:00 - 19:00", "19:00 - 22:00"} {
			iv := aptus.Interval{TimeSlot: slot, Status: aptus.StatusUnavailable}
			if f.free[freeKey(gid, d, slot)] {
				iv.Status = aptus.StatusFree
				iv.BookURL = fmt.Sprintf("Book?passNo=1&passDate=%s&bookingGroupId=%d", d.Format("2006-01-02"), gid)
			}
			day.Intervals = append(day.Intervals, iv)
		}
		days = append(days, day)
	}
	return days, nil
}

func (f *fakeClient) BookSlot(_ context.Context, _ int, passDate string, gid int) error {
	if f.bookErr != nil {
		return f.bookErr
	}
	f.books = append(f.books, fmt.Sprintf("%d|%s", gid, passDate))
	return nil
}

func testConfig() Config {
	return Config{
		Enabled:        true,
		TargetBookings: 2,
		SpacingDays:    3,
		Rooms:          []string{"Tvättstuga 2"},
		Groups:         []string{"Grupp 2", "Grupp 3"},
		EarliestStart:  "16:00",
		LatestStart:    "22:00",
	}
}

func testGroups() []aptus.BookingGroup {
	return []aptus.BookingGroup{
		{ID: 1, Name: "Tvättstuga 2 - Grupp 1"},
		{ID: 2, Name: "Tvättstuga 2 - Grupp 2"},
		{ID: 3, Name: "Tvättstuga 2 - Grupp 3"},
		{ID: 9, Name: "Tvättstuga 1 - Grupp 2"},
	}
}

// The user's canonical scenario: it's Friday, the next slot is Saturday →
// book the earliest matching slot from Tuesday on.
func TestRunPassChainsFromLastUpcoming(t *testing.T) {
	client := &fakeClient{
		bookings: []aptus.Booking{{DateStr: "LÖR 25 JUL", TimeSlot: "18:00 - 20:00"}},
		groups:   testGroups(),
		free: map[string]bool{
			freeKey(2, date(2026, 7, 26), "16:00 - 19:00"): true, // Sunday: too soon
			freeKey(3, date(2026, 7, 28), "19:00 - 22:00"): true, // Tuesday ← expected
			freeKey(2, date(2026, 7, 30), "16:00 - 19:00"): true, // Thursday: later
		},
	}
	booked, err := RunPass(context.Background(), client, testConfig(), fridayNoon)
	if err != nil {
		t.Fatal(err)
	}
	if len(booked) != 1 {
		t.Fatalf("expected 1 booking, got %+v", booked)
	}
	if !booked[0].Date.Equal(date(2026, 7, 28)) || booked[0].GroupName != "Tvättstuga 2 - Grupp 3" {
		t.Fatalf("expected Tuesday in Grupp 3, got %+v", booked[0])
	}
}

// Once Saturday's slot has started it stops counting, so the chain re-anchors
// on Tuesday and books Friday.
func TestRunPassIgnoresOngoingBooking(t *testing.T) {
	saturdayEvening := time.Date(2026, 7, 25, 18, 30, 0, 0, time.Local)
	client := &fakeClient{
		bookings: []aptus.Booking{
			{DateStr: "LÖR 25 JUL", TimeSlot: "18:00 - 20:00"}, // ongoing right now
			{DateStr: "TIS 28 JUL", TimeSlot: "19:00 - 22:00"}, // upcoming anchor
		},
		groups: testGroups(),
		free: map[string]bool{
			freeKey(2, date(2026, 7, 29), "16:00 - 19:00"): true, // Wednesday: too soon after Tuesday
			freeKey(2, date(2026, 7, 31), "16:00 - 19:00"): true, // Friday ← expected
		},
	}
	booked, err := RunPass(context.Background(), client, testConfig(), saturdayEvening)
	if err != nil {
		t.Fatal(err)
	}
	if len(booked) != 1 || !booked[0].Date.Equal(date(2026, 7, 31)) {
		t.Fatalf("expected Friday 31 Jul booked, got %+v", booked)
	}
}

func TestRunPassNoDeficit(t *testing.T) {
	client := &fakeClient{
		bookings: []aptus.Booking{
			{DateStr: "LÖR 25 JUL", TimeSlot: "18:00 - 20:00"},
			{DateStr: "TIS 28 JUL", TimeSlot: "19:00 - 22:00"},
		},
		groups: testGroups(),
		free:   map[string]bool{freeKey(2, date(2026, 7, 31), "16:00 - 19:00"): true},
	}
	booked, err := RunPass(context.Background(), client, testConfig(), fridayNoon)
	if err != nil || len(booked) != 0 {
		t.Fatalf("expected no bookings at target, got %v, %v", booked, err)
	}
}

// With no bookings at all, both chain links are booked in one pass: earliest
// matching slot, then the earliest ≥ 3 days later.
func TestRunPassBuildsFullChain(t *testing.T) {
	client := &fakeClient{
		groups: testGroups(),
		free: map[string]bool{
			freeKey(2, date(2026, 7, 25), "16:00 - 19:00"): true, // Saturday ← link 1
			freeKey(3, date(2026, 7, 26), "16:00 - 19:00"): true, // Sunday: within spacing
			freeKey(2, date(2026, 7, 29), "19:00 - 22:00"): true, // Wednesday ← link 2 (Sat+3=Tue, first free ≥ Tue)
		},
	}
	booked, err := RunPass(context.Background(), client, testConfig(), fridayNoon)
	if err != nil {
		t.Fatal(err)
	}
	if len(booked) != 2 {
		t.Fatalf("expected 2 bookings, got %+v", booked)
	}
	if !booked[0].Date.Equal(date(2026, 7, 25)) || !booked[1].Date.Equal(date(2026, 7, 29)) {
		t.Fatalf("expected Sat 25 + Wed 29, got %+v", booked)
	}
}

func TestRunPassRespectsFilters(t *testing.T) {
	client := &fakeClient{
		groups: testGroups(),
		free: map[string]bool{
			freeKey(1, date(2026, 7, 28), "16:00 - 19:00"): true, // Grupp 1: filtered out
			freeKey(9, date(2026, 7, 28), "16:00 - 19:00"): true, // Tvättstuga 1: filtered out
			freeKey(2, date(2026, 7, 28), "07:00 - 10:00"): true, // too early in the day
			freeKey(2, date(2026, 7, 29), "16:00 - 19:00"): true, // ← the only valid one
		},
	}
	cfg := testConfig()
	cfg.TargetBookings = 1
	booked, err := RunPass(context.Background(), client, cfg, fridayNoon)
	if err != nil {
		t.Fatal(err)
	}
	if len(booked) != 1 || !booked[0].Date.Equal(date(2026, 7, 29)) {
		t.Fatalf("expected only the Wed 29 16:00 slot, got %+v", booked)
	}
}

func TestRunPassWeekdayFilter(t *testing.T) {
	client := &fakeClient{
		groups: testGroups(),
		free: map[string]bool{
			freeKey(2, date(2026, 7, 27), "16:00 - 19:00"): true, // Monday
			freeKey(2, date(2026, 7, 29), "16:00 - 19:00"): true, // Wednesday ← expected
		},
	}
	cfg := testConfig()
	cfg.TargetBookings = 1
	cfg.Weekdays = []string{"ons", "sat"}
	booked, err := RunPass(context.Background(), client, cfg, fridayNoon)
	if err != nil {
		t.Fatal(err)
	}
	if len(booked) != 1 || booked[0].Date.Weekday() != time.Wednesday {
		t.Fatalf("expected a Wednesday booking, got %+v", booked)
	}
}

func TestRunPassDisabled(t *testing.T) {
	client := &fakeClient{
		groups: testGroups(),
		free:   map[string]bool{freeKey(2, date(2026, 7, 28), "16:00 - 19:00"): true},
	}
	cfg := testConfig()
	cfg.Enabled = false
	booked, err := RunPass(context.Background(), client, cfg, fridayNoon)
	if err != nil || booked != nil || len(client.books) != 0 {
		t.Fatalf("disabled schedule must be a no-op, got %v, %v", booked, err)
	}
}

func TestSaveLoadRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "schedule.json")
	in := testConfig()
	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if out.TargetBookings != 2 || out.SpacingDays != 3 || !out.Enabled ||
		len(out.Rooms) != 1 || len(out.Groups) != 2 || out.EarliestStart != "16:00" {
		t.Fatalf("roundtrip mismatch: %+v", out)
	}
}

func TestLoadMissingFileReturnsDefault(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("missing file should not error: %v", err)
	}
	if cfg.Enabled || cfg.TargetBookings != 1 || cfg.SpacingDays != 3 {
		t.Fatalf("expected default config, got %+v", cfg)
	}
}

func TestSetSelectedGroups(t *testing.T) {
	all := testGroups()
	cfg := testConfig() // rooms "Tvättstuga 2", groups "Grupp 2"/"Grupp 3"

	matched := cfg.MatchGroups(all)
	if len(matched) != 2 || matched[0].ID != 2 || matched[1].ID != 3 {
		t.Fatalf("substring filters should match groups 2 and 3, got %+v", matched)
	}

	// Toggle group 1 in: selection becomes exact names, rooms filter cleared.
	cfg.SetSelectedGroups(all, map[int]bool{1: true, 2: true, 3: true})
	if len(cfg.Rooms) != 0 || len(cfg.Groups) != 3 {
		t.Fatalf("expected 3 exact names and no rooms filter, got %+v", cfg)
	}
	if got := cfg.MatchGroups(all); len(got) != 3 {
		t.Fatalf("exact names should match 3 groups, got %+v", got)
	}

	// Selecting everything normalizes to an empty filter (= any room).
	cfg.SetSelectedGroups(all, map[int]bool{1: true, 2: true, 3: true, 9: true})
	if len(cfg.Groups) != 0 || len(cfg.Rooms) != 0 {
		t.Fatalf("all-selected should store empty filters, got %+v", cfg)
	}
}

func TestSelectedWeekdaysRoundtrip(t *testing.T) {
	var cfg Config // empty = every day
	sel := cfg.SelectedWeekdays()
	for wd, on := range sel {
		if !on {
			t.Fatalf("empty filter must select %v", wd)
		}
	}

	sel[time.Monday] = false
	cfg.SetSelectedWeekdays(sel)
	if len(cfg.Weekdays) != 6 {
		t.Fatalf("expected 6 stored days, got %v", cfg.Weekdays)
	}
	if got := cfg.SelectedWeekdays(); got[time.Monday] || !got[time.Tuesday] {
		t.Fatalf("Monday should be off after roundtrip, got %v", got)
	}

	// Re-selecting Monday normalizes back to the empty filter.
	sel = cfg.SelectedWeekdays()
	sel[time.Monday] = true
	cfg.SetSelectedWeekdays(sel)
	if len(cfg.Weekdays) != 0 {
		t.Fatalf("all-days should store empty filter, got %v", cfg.Weekdays)
	}
}

func TestCloneIsIndependent(t *testing.T) {
	orig := testConfig()
	dup := orig.Clone()
	dup.Groups[0] = "changed"
	dup.SpacingDays = 9
	if orig.Groups[0] == "changed" || orig.SpacingDays == 9 {
		t.Fatalf("Clone must not share state: %+v", orig)
	}
}

func TestClockHelpers(t *testing.T) {
	if min, ok := ClockMinutes("16:30"); !ok || min != 990 {
		t.Fatalf("ClockMinutes(16:30) = %d, %v", min, ok)
	}
	if got := FormatClock(990); got != "16:30" {
		t.Fatalf("FormatClock(990) = %q", got)
	}
}

func TestLoadRejectsBadConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "schedule.json")
	bad := testConfig()
	bad.Weekdays = []string{"noday"}
	if err := Save(path, bad); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for unknown weekday")
	}
}

func TestValidateBounds(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"targetBookings above portal limit", func(c *Config) { c.TargetBookings = aptus.MaxActiveBookings + 1 }},
		{"targetBookings zero", func(c *Config) { c.TargetBookings = 0 }},
		{"spacingDays negative", func(c *Config) { c.SpacingDays = -1 }},
		{"spacingDays huge", func(c *Config) { c.SpacingDays = 100000 }},
		{"searchDays negative", func(c *Config) { c.SearchDays = -1 }},
		{"searchDays huge", func(c *Config) { c.SearchDays = 100000000 }},
	}
	for _, tc := range cases {
		c := Default()
		tc.mutate(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: Validate accepted %+v", tc.name, c)
		}
	}
}
