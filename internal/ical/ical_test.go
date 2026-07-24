package ical

import (
	"strings"
	"testing"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
)

var now = time.Date(2026, 5, 4, 12, 0, 0, 0, time.Local)

func TestRenderBasics(t *testing.T) {
	bookings := []aptus.Booking{
		{DateStr: "ONS 6 MAJ", TimeSlot: "16:00 - 19:00", Group: "Grupp 2", Location: "Tvättstuga 2"},
		{DateStr: "MÅN 4 MAJ", TimeSlot: "07:00 - 10:00", Group: "Grupp 1", Location: "Tvättstuga 1", IsHistory: true},
	}
	out := Render(bookings, now)

	if got := strings.Count(out, "BEGIN:VEVENT"); got != 1 {
		t.Fatalf("expected 1 event (history skipped), got %d:\n%s", got, out)
	}
	want := time.Date(2026, 5, 6, 16, 0, 0, 0, time.Local).UTC().Format("20060102T150405Z")
	if !strings.Contains(out, "DTSTART:"+want) {
		t.Fatalf("expected DTSTART %s in:\n%s", want, out)
	}
	if !strings.Contains(out, "SUMMARY:Tvättid — Grupp 2") {
		t.Fatalf("missing summary in:\n%s", out)
	}
	if !strings.Contains(out, "LOCATION:Tvättstuga 2") {
		t.Fatalf("missing location in:\n%s", out)
	}
	if !strings.Contains(out, "\r\n") {
		t.Fatal("expected CRLF line endings")
	}
}

func TestUIDStableAcrossRenders(t *testing.T) {
	bk := aptus.Booking{DateStr: "ONS 6 MAJ", TimeSlot: "16:00 - 19:00", Group: "Grupp 2", Location: "Tvättstuga 2"}
	a := Render([]aptus.Booking{bk}, now)
	b := Render([]aptus.Booking{bk}, now.Add(48*time.Hour))
	uid := func(s string) string {
		for _, l := range strings.Split(s, "\r\n") {
			if strings.HasPrefix(l, "UID:") {
				return l
			}
		}
		return ""
	}
	if uid(a) == "" || uid(a) != uid(b) {
		t.Fatalf("UID must be stable: %q vs %q", uid(a), uid(b))
	}
}

func TestYearInferenceAcrossNewYear(t *testing.T) {
	dec := time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local)
	bookings := []aptus.Booking{{DateStr: "LÖR 2 JAN", TimeSlot: "10:00 - 13:00", Group: "Grupp 1"}}
	out := Render(bookings, dec)
	want := time.Date(2027, 1, 2, 10, 0, 0, 0, time.Local).UTC().Format("20060102T150405Z")
	if !strings.Contains(out, "DTSTART:"+want) {
		t.Fatalf("January booking seen from December should land in next year:\n%s", out)
	}
}

func TestUnparseableBookingSkipped(t *testing.T) {
	out := Render([]aptus.Booking{{DateStr: "garbage", TimeSlot: "nope"}}, now)
	if strings.Contains(out, "BEGIN:VEVENT") {
		t.Fatalf("unparseable booking must be skipped:\n%s", out)
	}
}
