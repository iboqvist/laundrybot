// Package ical exports bookings as an RFC 5545 iCalendar file.
//
// The file is regenerated from the full set of active bookings whenever they
// change, with UIDs derived from the booking's (date, start, group) so
// calendar apps that re-import or subscribe see updates rather than
// duplicates.
package ical

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
)

// Render produces the VCALENDAR text for the active (non-history) bookings.
// Bookings whose date or time slot can't be parsed are skipped. now anchors
// the year inference and the DTSTAMP.
func Render(bookings []aptus.Booking, now time.Time) string {
	var b strings.Builder
	line := func(s string) {
		b.WriteString(s)
		b.WriteString("\r\n")
	}
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//laundrybot//laundrybot//EN")
	line("CALSCALE:GREGORIAN")
	line("METHOD:PUBLISH")
	line("X-WR-CALNAME:Laundry")

	type event struct {
		start, end time.Time
		bk         aptus.Booking
	}
	var events []event
	for _, bk := range bookings {
		if bk.IsHistory {
			continue
		}
		start, end, ok := bk.Times(now)
		if !ok {
			continue
		}
		events = append(events, event{start, end, bk})
	}
	sort.Slice(events, func(i, j int) bool { return events[i].start.Before(events[j].start) })

	stamp := now.UTC().Format("20060102T150405Z")
	for _, ev := range events {
		line("BEGIN:VEVENT")
		line("UID:" + eventUID(ev.start, ev.bk))
		line("DTSTAMP:" + stamp)
		line("DTSTART:" + ev.start.UTC().Format("20060102T150405Z"))
		line("DTEND:" + ev.end.UTC().Format("20060102T150405Z"))
		summary := "Tvättid"
		if ev.bk.Group != "" {
			summary += " — " + ev.bk.Group
		}
		line("SUMMARY:" + escape(summary))
		if loc := strings.TrimSpace(ev.bk.Location); loc != "" {
			line("LOCATION:" + escape(loc))
		}
		line("DESCRIPTION:" + escape("Booked via laundrybot"))
		line("END:VEVENT")
	}
	line("END:VCALENDAR")
	return b.String()
}

// Write atomically writes the calendar for bookings to path. It reports
// whether the calendar content actually changed (ignoring DTSTAMP, which
// moves on every render); unchanged content is not rewritten.
func Write(path string, bookings []aptus.Booking, now time.Time) (changed bool, err error) {
	content := Render(bookings, now)
	if old, err := os.ReadFile(path); err == nil && stripStamps(string(old)) == stripStamps(content) {
		return false, nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0600); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}

// stripStamps removes DTSTAMP lines so renders of identical bookings compare
// equal.
func stripStamps(s string) string {
	lines := strings.Split(s, "\r\n")
	out := lines[:0]
	for _, l := range lines {
		if !strings.HasPrefix(l, "DTSTAMP:") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\r\n")
}

// eventUID is stable for a given slot so re-exports update rather than
// duplicate events in subscribing calendar apps.
func eventUID(start time.Time, bk aptus.Booking) string {
	return fmt.Sprintf("%s-%s@laundrybot",
		start.Format("20060102T1504"), slug(bk.Location+"-"+bk.Group))
}

// escape applies RFC 5545 TEXT escaping.
func escape(s string) string {
	r := strings.NewReplacer("\\", "\\\\", ";", "\\;", ",", "\\,", "\n", "\\n")
	return r.Replace(s)
}

// slug reduces s to lowercase alphanumerics and dashes for use in UIDs.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
