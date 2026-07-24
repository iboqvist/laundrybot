package ical

import (
	"strings"
	"testing"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
)

func TestCalendarScript(t *testing.T) {
	bookings := []aptus.Booking{
		{DateStr: "TIS 28 JUL", TimeSlot: "16:00 - 18:00", Group: "Grupp 3", Location: "Tvättstuga 2"},
		{DateStr: "MÅN 20 JUL", TimeSlot: "07:00 - 10:00", Group: "Grupp 1", IsHistory: true},
	}
	ref := time.Date(2026, 7, 24, 12, 0, 0, 0, time.Local)
	script := calendarScript("Laundrybot", pushEvents(bookings, ref))

	for _, want := range []string{
		`if not (exists calendar "Laundrybot")`,
		"delete every event",
		"set year of s0 to 2026",
		"set month of s0 to 7",
		"set day of s0 to 28",
		"set time of s0 to 57600", // 16:00
		"set time of e0 to 64800", // 18:00
		`summary:"Tvättid — Grupp 3"`,
		`location:"Tvättstuga 2"`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "Grupp 1") {
		t.Fatalf("history booking must be excluded:\n%s", script)
	}
	// Day is reset to 1 before year/month assignment to avoid overflow.
	if !strings.Contains(script, "set day of s0 to 1\n") {
		t.Fatalf("missing overflow guard:\n%s", script)
	}
}

func TestEscapeAS(t *testing.T) {
	if got := escapeAS(`a "b" \c`); got != `a \"b\" \\c` {
		t.Fatalf("escapeAS = %q", got)
	}
}

func TestWriteReportsChanged(t *testing.T) {
	path := t.TempDir() + "/bookings.ics"
	bk := []aptus.Booking{{DateStr: "TIS 28 JUL", TimeSlot: "16:00 - 18:00", Group: "Grupp 3"}}
	ref := time.Date(2026, 7, 24, 12, 0, 0, 0, time.Local)

	changed, err := Write(path, bk, ref)
	if err != nil || !changed {
		t.Fatalf("first write: changed=%v err=%v", changed, err)
	}
	// Same bookings, later timestamp: DTSTAMP differs but content is equal.
	changed, err = Write(path, bk, ref.Add(time.Hour))
	if err != nil || changed {
		t.Fatalf("identical rewrite: changed=%v err=%v", changed, err)
	}
	changed, err = Write(path, nil, ref)
	if err != nil || !changed {
		t.Fatalf("emptied calendar: changed=%v err=%v", changed, err)
	}
}
