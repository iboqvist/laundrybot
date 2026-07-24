package ical

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
)

// Push mirrors the active bookings into the named Calendar.app calendar via
// AppleScript, replacing the calendar's entire contents — so the calendar
// must be dedicated to laundrybot (it is created if missing). macOS only; a
// no-op elsewhere.
//
// The first run triggers a macOS automation-permission prompt ("laundrybot
// wants to control Calendar"); a denial surfaces here as an osascript error.
func Push(ctx context.Context, calendar string, bookings []aptus.Booking, now time.Time) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	script := calendarScript(calendar, pushEvents(bookings, now))
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "osascript", "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("osascript: %v: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

type pushEvent struct {
	start, end        time.Time
	summary, location string
}

// pushEvents converts active bookings into events, mirroring Render's
// selection and labeling.
func pushEvents(bookings []aptus.Booking, now time.Time) []pushEvent {
	var evs []pushEvent
	for _, bk := range bookings {
		if bk.IsHistory {
			continue
		}
		start, end, ok := bk.Times(now)
		if !ok {
			continue
		}
		summary := "Tvättid"
		if bk.Group != "" {
			summary += " — " + bk.Group
		}
		evs = append(evs, pushEvent{start: start, end: end, summary: summary, location: strings.TrimSpace(bk.Location)})
	}
	return evs
}

// calendarScript builds the AppleScript that recreates the calendar's events.
// Dates are assembled by mutating `current date` component-wise — AppleScript
// date literals are locale-dependent and unsafe to generate. Day is reset to
// 1 before assigning year/month so component assignment can't overflow (e.g.
// day 31 with a 30-day month in between).
func calendarScript(calendar string, evs []pushEvent) string {
	cal := escapeAS(calendar)
	var b strings.Builder
	b.WriteString("tell application \"Calendar\"\n")
	fmt.Fprintf(&b, "\tif not (exists calendar \"%s\") then\n", cal)
	fmt.Fprintf(&b, "\t\tmake new calendar with properties {name:\"%s\"}\n", cal)
	b.WriteString("\tend if\n")
	fmt.Fprintf(&b, "\ttell calendar \"%s\"\n", cal)
	b.WriteString("\t\tdelete every event\n")
	for i, ev := range evs {
		writeDateVar(&b, fmt.Sprintf("s%d", i), ev.start)
		writeDateVar(&b, fmt.Sprintf("e%d", i), ev.end)
		fmt.Fprintf(&b, "\t\tmake new event with properties {summary:\"%s\", start date:s%d, end date:e%d, location:\"%s\"}\n",
			escapeAS(ev.summary), i, i, escapeAS(ev.location))
	}
	b.WriteString("\tend tell\nend tell\n")
	return b.String()
}

func writeDateVar(b *strings.Builder, name string, t time.Time) {
	fmt.Fprintf(b, "\t\tset %s to current date\n", name)
	fmt.Fprintf(b, "\t\tset day of %s to 1\n", name)
	fmt.Fprintf(b, "\t\tset year of %s to %d\n", name, t.Year())
	fmt.Fprintf(b, "\t\tset month of %s to %d\n", name, int(t.Month()))
	fmt.Fprintf(b, "\t\tset day of %s to %d\n", name, t.Day())
	fmt.Fprintf(b, "\t\tset time of %s to %d\n", name, t.Hour()*3600+t.Minute()*60+t.Second())
}

// escapeAS escapes s for use inside an AppleScript string literal.
func escapeAS(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}
