// Package watch tracks laundry slots the user wants the system to auto-book
// once they free up. Watches are stored as a JSON file and polled on a timer.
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

// Watch records a slot to monitor. Equality across watches is defined by
// (GroupID, TargetDate, TimeSlot).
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

// Desc returns a human-readable one-liner used for status messages.
func (w Watch) Desc() string {
	return fmt.Sprintf("%s %s — %s", FormatDateSv(w.TargetDate), w.TimeSlot, w.GroupName)
}

// Load reads watches from path, drops ones that have already expired, and
// sorts the result. A missing file returns (nil, nil).
func Load(path string) ([]Watch, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var ws []Watch
	if err := json.Unmarshal(data, &ws); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return Active(ws, time.Now()), nil
}

// Save atomically writes watches to path with mode 0600.
func Save(path string, ws []Watch) error {
	data, err := json.Marshal(ws)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Active returns the subset of watches that haven't expired by now, sorted.
func Active(ws []Watch, now time.Time) []Watch {
	out := make([]Watch, 0, len(ws))
	for _, w := range ws {
		if !Expired(w, now) {
			out = append(out, w)
		}
	}
	Sort(out)
	return out
}

// Expired reports whether the watch's slot has passed (1h after start).
// One hour in is past the point of being usefully bookable.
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
		start.Hour(), start.Minute(), 0, 0, time.Local,
	).Add(time.Hour)
	return now.After(deadline)
}

// Sort orders watches chronologically.
func Sort(ws []Watch) {
	sort.Slice(ws, func(i, j int) bool {
		if !ws[i].TargetDate.Equal(ws[j].TargetDate) {
			return ws[i].TargetDate.Before(ws[j].TargetDate)
		}
		return ws[i].TimeSlot < ws[j].TimeSlot
	})
}

// PassResult is the outcome of a single polling cycle.
type PassResult struct {
	Booked    []Watch
	Remaining []Watch
	Expired   int
}

// Booker is the subset of *aptus.Client used by RunPass. Defining it here lets
// tests inject a fake without depending on a real HTTP client.
type Booker interface {
	GetWeekCalendar(ctx context.Context, bookingGroupID int, passDate string) ([]aptus.DaySlots, error)
	BookSlot(ctx context.Context, passNo int, passDate string, bookingGroupID int) error
}

// RunPass evaluates all watches once: drops expired, attempts to book any that
// are now free, and stops after the first successful booking. Calendar fetches
// are deduplicated within the pass per (groupID, week).
func RunPass(ctx context.Context, client Booker, watches []Watch, now time.Time) PassResult {
	type key struct {
		groupID  int
		passDate string
	}
	cal := map[key][]aptus.DaySlots{}
	var res PassResult

	for i, w := range watches {
		if Expired(w, now) {
			res.Expired++
			continue
		}

		passDate := w.TargetDate.Format("2006-01-02")
		k := key{w.GroupID, passDate}
		days, ok := cal[k]
		if !ok {
			var err error
			days, err = client.GetWeekCalendar(ctx, w.GroupID, passDate)
			if err != nil {
				res.Remaining = append(res.Remaining, w)
				continue
			}
			cal[k] = days
		}

		iv, ok := findInterval(days, w.TargetDate, w.TimeSlot)
		if !ok {
			res.Remaining = append(res.Remaining, w)
			continue
		}

		if iv.Status == aptus.StatusFree {
			if passNo, passDate, gid, ok := iv.BookParams(); ok {
				if err := client.BookSlot(ctx, passNo, passDate, gid); err == nil {
					res.Booked = append(res.Booked, w)
					res.Remaining = append(res.Remaining, watches[i+1:]...)
					return res
				}
			}
		}
		res.Remaining = append(res.Remaining, w)
	}
	return res
}

// findInterval locates the calendar cell matching target's day and time slot.
func findInterval(days []aptus.DaySlots, target time.Time, timeSlot string) (aptus.Interval, bool) {
	dayNum := strconv.Itoa(target.Day())
	want := normalizeTimeSlot(timeSlot)
	for _, d := range days {
		if d.DayNum != dayNum {
			continue
		}
		for _, iv := range d.Intervals {
			if normalizeTimeSlot(iv.TimeSlot) == want {
				return iv, true
			}
		}
	}
	return aptus.Interval{}, false
}

func normalizeTimeSlot(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, " ", ""), " ", "")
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
