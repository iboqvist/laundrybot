// Package watch tracks specific laundry slots the user wants auto-booked
// if they become available. Watches are persisted as JSON and polled by the
// TUI and headless runner.
package watch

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

// Watch identifies one exact calendar slot.
type Watch struct {
	GroupID    int
	GroupName  string
	TargetDate time.Time
	TimeSlot   string
}

// Equal reports whether two watches refer to the same slot.
func (w Watch) Equal(other Watch) bool {
	return w.GroupID == other.GroupID &&
		w.TargetDate.Equal(other.TargetDate) &&
		normalizeTimeSlot(w.TimeSlot) == normalizeTimeSlot(other.TimeSlot)
}

// Desc returns a concise human-readable description.
func (w Watch) Desc() string {
	return fmt.Sprintf("%s %s — %s", FormatDateSv(w.TargetDate), w.TimeSlot, w.GroupName)
}

// Load reads, removes expired entries from, and sorts the watch file. A
// missing file is an empty watch list.
func Load(path string) ([]Watch, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var watches []Watch
	if err := json.Unmarshal(data, &watches); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return Active(watches, time.Now()), nil
}

// Save atomically writes watches to path with mode 0600.
func Save(path string, watches []Watch) error {
	data, err := json.MarshalIndent(watches, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Active returns the non-expired watches in chronological order.
func Active(watches []Watch, now time.Time) []Watch {
	active := make([]Watch, 0, len(watches))
	for _, w := range watches {
		if !Expired(w, now) {
			active = append(active, w)
		}
	}
	Sort(active)
	return active
}

// Expired reports whether the useful booking window has passed. Watches are
// retained for one hour after the slot begins because a late cancellation can
// still make the remainder useful.
func Expired(w Watch, now time.Time) bool {
	parts := strings.SplitN(w.TimeSlot, "-", 2)
	if len(parts) < 2 {
		return false
	}
	start, err := time.Parse("15:04", strings.TrimSpace(parts[0]))
	if err != nil {
		return false
	}
	deadline := time.Date(
		w.TargetDate.Year(), w.TargetDate.Month(), w.TargetDate.Day(),
		start.Hour(), start.Minute(), 0, 0, w.TargetDate.Location(),
	).Add(time.Hour)
	return now.After(deadline)
}

// Sort orders watches chronologically.
func Sort(watches []Watch) {
	sort.Slice(watches, func(i, j int) bool {
		if !watches[i].TargetDate.Equal(watches[j].TargetDate) {
			return watches[i].TargetDate.Before(watches[j].TargetDate)
		}
		return normalizeTimeSlot(watches[i].TimeSlot) < normalizeTimeSlot(watches[j].TimeSlot)
	})
}

// PassResult describes one polling cycle.
type PassResult struct {
	Booked    []Watch
	Remaining []Watch
	Expired   int
}

// Booker is the client surface used by RunPass.
type Booker interface {
	GetWeekCalendar(ctx context.Context, bookingGroupID int, passDate string) ([]aptus.DaySlots, error)
	BookSlot(ctx context.Context, passNo int, passDate string, bookingGroupID int) error
}

// RunPass checks every watch once, discards expired entries, and books the
// first watched slot found free. It stops after one successful booking to
// avoid racing the portal's active-booking limit. Calendar requests are
// deduplicated for watches in the same room and week.
func RunPass(ctx context.Context, client Booker, watches []Watch, now time.Time) PassResult {
	type calendarKey struct {
		groupID int
		week    string
	}
	calendars := make(map[calendarKey][]aptus.DaySlots)
	var result PassResult

	for i, w := range watches {
		if Expired(w, now) {
			result.Expired++
			continue
		}

		passDate := w.TargetDate.Format("2006-01-02")
		key := calendarKey{groupID: w.GroupID, week: passDate}
		days, ok := calendars[key]
		if !ok {
			var err error
			days, err = client.GetWeekCalendar(ctx, w.GroupID, passDate)
			if err != nil {
				result.Remaining = append(result.Remaining, w)
				continue
			}
			calendars[key] = days
		}

		interval, ok := findInterval(days, w.TargetDate, w.TimeSlot)
		if !ok || interval.Status != aptus.StatusFree {
			result.Remaining = append(result.Remaining, w)
			continue
		}
		passNo, bookDate, groupID, ok := interval.BookParams()
		if !ok || client.BookSlot(ctx, passNo, bookDate, groupID) != nil {
			result.Remaining = append(result.Remaining, w)
			continue
		}

		result.Booked = append(result.Booked, w)
		result.Remaining = append(result.Remaining, watches[i+1:]...)
		return result
	}
	return result
}

func findInterval(days []aptus.DaySlots, target time.Time, timeSlot string) (aptus.Interval, bool) {
	dayNum := strconv.Itoa(target.Day())
	want := normalizeTimeSlot(timeSlot)
	for _, day := range days {
		if day.DayNum != dayNum {
			continue
		}
		for _, interval := range day.Intervals {
			if normalizeTimeSlot(interval.TimeSlot) == want {
				return interval, true
			}
		}
	}
	return aptus.Interval{}, false
}

func normalizeTimeSlot(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, " ", ""), "\u00a0", "")
}

var (
	monthShortSv = [...]string{
		"Jan", "Feb", "Mar", "Apr", "Maj", "Jun",
		"Jul", "Aug", "Sep", "Okt", "Nov", "Dec",
	}
	dayShortSv = [...]string{"Sön", "Mån", "Tis", "Ons", "Tor", "Fre", "Lör"}
)

// FormatDateSv renders t as, for example, "Mån 6 Maj".
func FormatDateSv(t time.Time) string {
	return fmt.Sprintf("%s %d %s", dayShortSv[t.Weekday()], t.Day(), monthShortSv[t.Month()-1])
}
