// Package schedule maintains a rolling chain of bookings: keep TargetBookings
// upcoming slots, each at least SpacingDays after the previous one. A slot
// stops counting the moment it starts (the portal's concurrency limit only
// covers not-yet-started bookings), which is exactly when the next link in
// the chain gets booked.
//
// Example with TargetBookings=2, SpacingDays=3: it's Friday and your next
// slot is Saturday → a slot is booked for Tuesday. When Saturday's slot
// starts → a slot is booked for the following Friday. And so on.
//
// Preferences live in a JSON config file (see Config) so they can be edited
// by hand; the TUI only toggles Enabled.
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
)

// Config holds the auto-booking preferences.
//
// Empty filter fields mean "no constraint": an empty Rooms list matches every
// room, an empty EarliestStart puts no lower bound on the start time, etc.
type Config struct {
	Enabled bool `json:"enabled"`

	// TargetBookings is how many upcoming (not yet started) bookings to
	// maintain. Keep it within the portal's concurrency limit.
	TargetBookings int `json:"targetBookings"`

	// SpacingDays is the minimum number of days between the date of the last
	// upcoming booking and the next one booked. The first booking (when none
	// are upcoming) is simply the earliest matching slot.
	SpacingDays int `json:"spacingDays"`

	// SearchDays is how far past a target date to search before giving up
	// for the current pass (retried on the next poll). 0 means 14.
	SearchDays int `json:"searchDays,omitempty"`

	// Rooms/Groups filter by laundry-room and group name. Matching is
	// case-insensitive: an entry matches if it equals or is contained in the
	// room's full name, e.g. "Tvättstuga 2" or "Grupp 3".
	Rooms  []string `json:"rooms"`
	Groups []string `json:"groups"`

	// EarliestStart/LatestStart bound the slot's start time, inclusive.
	// Accepts "16:00" or just "16".
	EarliestStart string `json:"earliestStart"`
	LatestStart   string `json:"latestStart"`

	// Weekdays restricts which days may be booked. Accepts English or Swedish
	// day names ("mon", "tuesday", "lör", ...). Empty = any day.
	Weekdays []string `json:"weekdays"`
}

// Default returns a disabled config that keeps one upcoming booking with
// three days' spacing and no other constraints.
func Default() Config {
	return Config{TargetBookings: 1, SpacingDays: 3}
}

func (c Config) searchDays() int {
	if c.SearchDays <= 0 {
		return 14
	}
	return c.SearchDays
}

// Load reads the config from path. A missing file returns Default().
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Default(), nil
		}
		return Default(), err
	}
	cfg := Default()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Default(), fmt.Errorf("parse %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return Default(), fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// Save writes the config as human-editable JSON with mode 0600.
func Save(path string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Validation bounds: generous enough for any real deployment, small enough
// that a bad config cannot wedge the poll loop or flood the portal.
const (
	maxSpacingDays = 365
	maxSearchDays  = 365
)

func (c Config) Validate() error {
	if c.TargetBookings < 1 || c.TargetBookings > aptus.MaxActiveBookings {
		return fmt.Errorf("targetBookings must be between 1 and %d", aptus.MaxActiveBookings)
	}
	if c.SpacingDays < 0 || c.SpacingDays > maxSpacingDays {
		return fmt.Errorf("spacingDays must be between 0 and %d", maxSpacingDays)
	}
	if c.SearchDays < 0 || c.SearchDays > maxSearchDays {
		return fmt.Errorf("searchDays must be between 0 and %d (0 means default)", maxSearchDays)
	}
	for _, d := range c.Weekdays {
		if _, ok := parseWeekday(d); !ok {
			return fmt.Errorf("unknown weekday %q", d)
		}
	}
	for _, clock := range []string{c.EarliestStart, c.LatestStart} {
		if clock != "" {
			if _, ok := parseClock(clock); !ok {
				return fmt.Errorf("bad time %q (use e.g. \"16:00\")", clock)
			}
		}
	}
	return nil
}

// Summary renders a short human-readable description of the configuration.
func (c Config) Summary() string {
	parts := []string{fmt.Sprintf("%d upcoming, %dd apart", c.TargetBookings, c.SpacingDays)}
	if len(c.Rooms) > 0 {
		parts = append(parts, strings.Join(c.Rooms, "/"))
	}
	if len(c.Groups) > 0 {
		parts = append(parts, strings.Join(c.Groups, "/"))
	}
	switch {
	case c.EarliestStart != "" && c.LatestStart != "":
		parts = append(parts, c.EarliestStart+"–"+c.LatestStart)
	case c.EarliestStart != "":
		parts = append(parts, "from "+c.EarliestStart)
	case c.LatestStart != "":
		parts = append(parts, "until "+c.LatestStart)
	}
	if len(c.Weekdays) > 0 {
		parts = append(parts, strings.Join(c.Weekdays, ","))
	}
	return strings.Join(parts, ", ")
}

// Clone returns a copy of the config that shares no slices with the
// original, so a settings editor can mutate a draft safely.
func (c Config) Clone() Config {
	c.Rooms = append([]string(nil), c.Rooms...)
	c.Groups = append([]string(nil), c.Groups...)
	c.Weekdays = append([]string(nil), c.Weekdays...)
	return c
}

// MatchGroups returns the subset of groups passing the Rooms/Groups filters.
func (c Config) MatchGroups(groups []aptus.BookingGroup) []aptus.BookingGroup {
	var out []aptus.BookingGroup
	for _, g := range groups {
		if len(c.Rooms) > 0 && !matchAny(c.Rooms, g.Name) {
			continue
		}
		if len(c.Groups) > 0 && !matchAny(c.Groups, g.Name) {
			continue
		}
		out = append(out, g)
	}
	return out
}

// SetSelectedGroups replaces the Rooms/Groups filters with an explicit
// selection out of all known groups. Selecting every group stores an empty
// filter, which also covers rooms discovered later.
func (c *Config) SetSelectedGroups(all []aptus.BookingGroup, selected map[int]bool) {
	c.Rooms = nil
	c.Groups = nil
	count := 0
	for _, g := range all {
		if selected[g.ID] {
			count++
		}
	}
	if count == len(all) {
		return
	}
	for _, g := range all {
		if selected[g.ID] {
			c.Groups = append(c.Groups, g.Name)
		}
	}
}

// SelectedWeekdays expands the Weekdays filter into a per-day set. An empty
// filter selects every day.
func (c Config) SelectedWeekdays() map[time.Weekday]bool {
	sel := map[time.Weekday]bool{}
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		sel[wd] = len(c.Weekdays) == 0 || weekdayAllowed(c.Weekdays, wd)
	}
	return sel
}

// SetSelectedWeekdays stores the day selection, normalizing "all days" back
// to an empty filter.
func (c *Config) SetSelectedWeekdays(sel map[time.Weekday]bool) {
	c.Weekdays = nil
	all := true
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		if !sel[wd] {
			all = false
		}
	}
	if all {
		return
	}
	for _, wd := range WeekOrder {
		if sel[wd] {
			c.Weekdays = append(c.Weekdays, strings.ToLower(dayShortSv[wd]))
		}
	}
}

// WeekOrder is Monday-first display order for weekday listings.
var WeekOrder = [...]time.Weekday{
	time.Monday, time.Tuesday, time.Wednesday, time.Thursday,
	time.Friday, time.Saturday, time.Sunday,
}

// ClockMinutes parses "16:00" or "16" as minutes since midnight.
func ClockMinutes(s string) (int, bool) { return parseClock(s) }

// FormatClock renders minutes since midnight as "HH:MM".
func FormatClock(min int) string { return fmt.Sprintf("%02d:%02d", min/60, min%60) }

// FormatWeekdaySv renders wd as e.g. "Mån".
func FormatWeekdaySv(wd time.Weekday) string { return dayShortSv[wd] }

// Booked describes a slot RunPass booked.
type Booked struct {
	Date      time.Time
	TimeSlot  string
	GroupName string
}

// Desc returns a human-readable one-liner used for status messages.
func (b Booked) Desc() string {
	return fmt.Sprintf("%s %s — %s", FormatDateSv(b.Date), b.TimeSlot, b.GroupName)
}

// Client is the subset of *aptus.Client used by RunPass, split out so tests
// can inject a fake.
type Client interface {
	GetMyBookings(ctx context.Context) ([]aptus.Booking, error)
	GetBookingGroups(ctx context.Context) ([]aptus.BookingGroup, error)
	GetWeekCalendar(ctx context.Context, bookingGroupID int, passDate string) ([]aptus.DaySlots, error)
	BookSlot(ctx context.Context, passNo int, passDate string, bookingGroupID int) error
}

// maxAttemptsPerLink caps how many candidate slots are tried per chain link
// per pass; failures are retried on the next poll anyway.
const maxAttemptsPerLink = 3

// RunPass runs one maintenance cycle of the booking chain: while fewer than
// TargetBookings upcoming bookings exist, book the earliest matching slot at
// least SpacingDays after the last upcoming booking (or the earliest matching
// slot at all if none are upcoming).
func RunPass(ctx context.Context, client Client, cfg Config, now time.Time) ([]Booked, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	bookings, err := client.GetMyBookings(ctx)
	if err != nil {
		return nil, err
	}

	var anchor time.Time // start of the latest upcoming booking
	upcoming := 0
	taken := map[string]bool{} // "YYYY-MM-DD|slot" for upcoming bookings
	for _, b := range bookings {
		if b.IsHistory {
			continue
		}
		start, _, ok := b.Times(now)
		if !ok {
			// Can't place it in time; count it toward the target so we never
			// over-book, but it can't anchor the chain.
			upcoming++
			continue
		}
		if !start.After(now) {
			continue // ongoing or stale: doesn't count toward the limit
		}
		upcoming++
		if start.After(anchor) {
			anchor = start
		}
		taken[slotKey(start, b.TimeSlot)] = true
	}
	deficit := cfg.TargetBookings - upcoming
	if deficit <= 0 {
		return nil, nil
	}

	groups, err := matchingGroups(ctx, client, cfg)
	if err != nil {
		return nil, err
	}
	if len(groups) == 0 {
		return nil, fmt.Errorf("no laundry rooms match the configured filters")
	}

	var booked []Booked
	for deficit > 0 {
		from := midnight(now)
		if !anchor.IsZero() {
			from = midnight(anchor).AddDate(0, 0, cfg.SpacingDays)
		}
		candidates := findCandidates(ctx, client, groups, cfg, from, from.AddDate(0, 0, cfg.searchDays()), taken, now)

		var got *candidate
		for i, cand := range candidates {
			if i >= maxAttemptsPerLink {
				break
			}
			passNo, passDate, gid, ok := cand.iv.BookParams()
			if !ok {
				continue
			}
			if err := client.BookSlot(ctx, passNo, passDate, gid); err != nil {
				continue // e.g. lost a race for the slot; try the next one
			}
			got = &candidates[i]
			break
		}
		if got == nil {
			break // nothing bookable in the search window; retry next pass
		}
		booked = append(booked, Booked{Date: got.date, TimeSlot: got.iv.TimeSlot, GroupName: got.group.Name})
		taken[slotKey(got.date, got.iv.TimeSlot)] = true
		anchor = got.date
		deficit--
	}
	return booked, nil
}

// matchingGroups fetches the booking groups and filters them through the
// config's Rooms and Groups filters.
func matchingGroups(ctx context.Context, client Client, cfg Config) ([]aptus.BookingGroup, error) {
	groups, err := client.GetBookingGroups(ctx)
	if err != nil {
		return nil, err
	}
	return cfg.MatchGroups(groups), nil
}

type candidate struct {
	date  time.Time
	iv    aptus.Interval
	group aptus.BookingGroup
}

// findCandidates collects free slots in [from, until] across groups that pass
// the time-window/weekday filters and don't clash with taken slots, sorted by
// (date, start time). Calendar fetch errors skip that week/group — the pass
// simply sees fewer candidates and retries later.
func findCandidates(ctx context.Context, client Client, groups []aptus.BookingGroup, cfg Config, from, until time.Time, taken map[string]bool, now time.Time) []candidate {
	var out []candidate
	for _, g := range groups {
		for wk := mondayOf(from); !wk.After(until); wk = wk.AddDate(0, 0, 7) {
			days, err := client.GetWeekCalendar(ctx, g.ID, wk.Format("2006-01-02"))
			if err != nil {
				continue
			}
			for col, d := range days {
				date := wk.AddDate(0, 0, col)
				if strconv.Itoa(date.Day()) != d.DayNum {
					continue // column/date mismatch; don't book blind
				}
				if date.Before(from) || date.After(until) {
					continue
				}
				if len(cfg.Weekdays) > 0 && !weekdayAllowed(cfg.Weekdays, date.Weekday()) {
					continue
				}
				for _, iv := range d.Intervals {
					if iv.Status != aptus.StatusFree {
						continue
					}
					start, ok := slotStartMinutes(iv.TimeSlot)
					if !ok {
						continue
					}
					if sameDay(date, now) && start <= now.Hour()*60+now.Minute() {
						continue // already started today
					}
					if c := cfg.EarliestStart; c != "" {
						if lo, ok := parseClock(c); ok && start < lo {
							continue
						}
					}
					if c := cfg.LatestStart; c != "" {
						if hi, ok := parseClock(c); ok && start > hi {
							continue
						}
					}
					if taken[slotKey(date, iv.TimeSlot)] {
						continue
					}
					out = append(out, candidate{date: date, iv: iv, group: g})
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].date.Equal(out[j].date) {
			return out[i].date.Before(out[j].date)
		}
		si, _ := slotStartMinutes(out[i].iv.TimeSlot)
		sj, _ := slotStartMinutes(out[j].iv.TimeSlot)
		return si < sj
	})
	return out
}

// ── Helpers ───────────────────────────────────────────────────────────────

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

func sameDay(a, b time.Time) bool {
	return a.Year() == b.Year() && a.YearDay() == b.YearDay()
}

// mondayOf returns midnight of the Monday of t's ISO week.
func mondayOf(t time.Time) time.Time {
	wd := t.Weekday()
	offset := int(time.Monday - wd)
	if wd == time.Sunday {
		offset = -6
	}
	return midnight(t.AddDate(0, 0, offset))
}

// slotKey normalizes a (date, timeslot) pair for clash detection.
func slotKey(date time.Time, timeSlot string) string {
	return date.Format("2006-01-02") + "|" + normalize(timeSlot)
}

func normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(s, " ", " "))), " ")
}

// matchAny reports whether name equals or contains any entry, case-insensitive.
func matchAny(entries []string, name string) bool {
	n := normalize(name)
	for _, e := range entries {
		e = normalize(e)
		if e != "" && (n == e || strings.Contains(n, e)) {
			return true
		}
	}
	return false
}

// slotStartMinutes parses the start of a "HH:MM - HH:MM" slot as minutes
// since midnight.
func slotStartMinutes(ts string) (int, bool) {
	start, _, _ := strings.Cut(ts, "-")
	return parseClock(strings.TrimSpace(start))
}

// parseClock parses "16:00" or "16" as minutes since midnight.
func parseClock(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if h, m, ok := strings.Cut(s, ":"); ok {
		hh, err1 := strconv.Atoi(h)
		mm, err2 := strconv.Atoi(m)
		if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
			return 0, false
		}
		return hh*60 + mm, true
	}
	hh, err := strconv.Atoi(s)
	if err != nil || hh < 0 || hh > 23 {
		return 0, false
	}
	return hh * 60, true
}

// weekdayNames maps three-letter English and Swedish day prefixes to weekdays.
var weekdayNames = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday,
	"wed": time.Wednesday, "thu": time.Thursday, "fri": time.Friday,
	"sat": time.Saturday,
	"sön": time.Sunday, "mån": time.Monday, "tis": time.Tuesday,
	"ons": time.Wednesday, "tor": time.Thursday, "fre": time.Friday,
	"lör": time.Saturday,
}

func parseWeekday(s string) (time.Weekday, bool) {
	r := []rune(strings.ToLower(strings.TrimSpace(s)))
	if len(r) < 3 {
		return 0, false
	}
	wd, ok := weekdayNames[string(r[:3])]
	return wd, ok
}

func weekdayAllowed(entries []string, wd time.Weekday) bool {
	for _, e := range entries {
		if got, ok := parseWeekday(e); ok && got == wd {
			return true
		}
	}
	return false
}

// ── Date formatting (Swedish) ─────────────────────────────────────────────

var (
	monthShortSv = [...]string{
		"Jan", "Feb", "Mar", "Apr", "Maj", "Jun",
		"Jul", "Aug", "Sep", "Okt", "Nov", "Dec",
	}
	dayShortSv = [...]string{"Sön", "Mån", "Tis", "Ons", "Tor", "Fre", "Lör"}
)

// FormatDateSv renders t as e.g. "Mån 6 Maj".
func FormatDateSv(t time.Time) string {
	return fmt.Sprintf("%s %d %s", dayShortSv[t.Weekday()], t.Day(), monthShortSv[t.Month()-1])
}
