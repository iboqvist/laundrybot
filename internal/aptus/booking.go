package aptus

import (
	"strconv"
	"strings"
	"time"
)

// monthsSv maps the portal's Swedish month abbreviations to months.
var monthsSv = map[string]time.Month{
	"JAN": time.January, "FEB": time.February, "MAR": time.March,
	"APR": time.April, "MAJ": time.May, "JUN": time.June,
	"JUL": time.July, "AUG": time.August, "SEP": time.September,
	"OKT": time.October, "NOV": time.November, "DEC": time.December,
}

// Times parses the booking's display strings ("MÅN 6 APR", "07:00 - 10:00")
// into concrete local start/end times. The portal omits the year, so the
// candidate year landing the date closest to now is chosen — bookings only
// ever live a few weeks around today.
func (b Booking) Times(now time.Time) (start, end time.Time, ok bool) {
	fields := strings.Fields(b.DateStr)
	if len(fields) < 3 {
		return start, end, false
	}
	day, err := strconv.Atoi(fields[1])
	if err != nil {
		return start, end, false
	}
	monthField := []rune(strings.ToUpper(fields[2]))
	if len(monthField) < 3 {
		return start, end, false
	}
	month, found := monthsSv[string(monthField[:3])]
	if !found {
		return start, end, false
	}

	from, to, found := strings.Cut(b.TimeSlot, "-")
	if !found {
		return start, end, false
	}
	startClock, err1 := time.Parse("15:04", strings.TrimSpace(from))
	endClock, err2 := time.Parse("15:04", strings.TrimSpace(to))
	if err1 != nil || err2 != nil {
		return start, end, false
	}

	var best time.Time
	for _, year := range []int{now.Year() - 1, now.Year(), now.Year() + 1} {
		cand := time.Date(year, month, day, startClock.Hour(), startClock.Minute(), 0, 0, time.Local)
		if best.IsZero() || absDuration(cand.Sub(now)) < absDuration(best.Sub(now)) {
			best = cand
		}
	}
	start = best
	end = time.Date(start.Year(), start.Month(), start.Day(), endClock.Hour(), endClock.Minute(), 0, 0, time.Local)
	if !end.After(start) {
		end = end.AddDate(0, 0, 1) // slot crossing midnight
	}
	return start, end, true
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
