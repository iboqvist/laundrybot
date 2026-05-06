package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/watch"

	"github.com/charmbracelet/lipgloss"
)

func (m Model) View() string {
	var b strings.Builder

	b.WriteString("\n")
	if m.loading {
		b.WriteString("  " + m.spinner.View() + " Loading...\n")
		return b.String()
	}

	switch m.screen {
	case screenMain:
		m.viewMain(&b)
	case screenFirstAvailable:
		m.viewFirstAvailable(&b)
	case screenManageBookings:
		m.viewManageBookings(&b)
	case screenGroupPicker:
		m.viewGroupPicker(&b)
	case screenCalendar:
		m.viewCalendar(&b)
	case screenWatches:
		m.viewWatches(&b)
	}

	switch {
	case m.confirming:
		b.WriteString("\n  " + prompterPrefix + m.confirmPrompt + " " + dimStyle.Render("[y/n]") + "\n")
	case m.message != "":
		b.WriteString("\n  " + m.message + "\n")
	}

	b.WriteString("\n")
	if footer := m.footerHints(); footer != "" {
		b.WriteString(dimStyle.Render("  "+footer) + "\n")
	}
	return b.String()
}

func (m Model) viewMain(b *strings.Builder) {
	b.WriteString("  " + prompterPrefix + headerStyle.Render("What would you like to do?") + "\n\n")
	for i, line := range m.mainMenuItems(m.activeBookings()) {
		writeRow(b, line, i == m.cursor)
	}
}

func (m Model) mainMenuItems(active []aptus.Booking) []string {
	items := []string{"Browse calendar", "View available slots"}
	if len(active) > 0 {
		items = append(items, fmt.Sprintf("Manage bookings (%d)", len(active)))
	} else {
		items = append(items, "Manage bookings")
	}
	for _, bk := range active[:min(len(active), mainMenuPreviewLimit)] {
		items = append(items, bookedStyle.Render(fmt.Sprintf("■ %-12s %-14s %s - %s",
			titleCase(bk.DateStr), prettyTimeSlot(bk.TimeSlot), bk.Location, bk.Group)))
	}
	if len(m.watches) > 0 {
		items = append(items, fmt.Sprintf("Manage watches (%d active)", len(m.watches)))
	} else {
		items = append(items, "Manage watches")
	}
	for _, w := range m.watches[:min(len(m.watches), mainMenuPreviewLimit)] {
		items = append(items, titleStyle.Render(fmt.Sprintf("◎ %-12s %-14s %s",
			watch.FormatDateSv(w.TargetDate), prettyTimeSlot(w.TimeSlot), w.GroupName)))
	}
	return items
}

func (m Model) viewFirstAvailable(b *strings.Builder) {
	b.WriteString("  " + prompterPrefix + headerStyle.Render("Here are the available slots.") + "\n\n")
	if len(m.slots) == 0 {
		b.WriteString("  No available slots.\n")
		return
	}
	for i, s := range m.slots {
		line := fmt.Sprintf("%-12s %-14s %s - %s", titleCase(s.DateStr), prettyTimeSlot(s.TimeSlot), s.Location, s.Group)
		writeRow(b, line, i == m.cursor)
	}
}

func (m Model) viewManageBookings(b *strings.Builder) {
	b.WriteString("  " + prompterPrefix + headerStyle.Render("Here are your bookings.") + "\n\n")
	active := m.activeBookings()
	if len(active) == 0 {
		b.WriteString("  No active bookings.\n")
		return
	}
	for i, bk := range active {
		line := fmt.Sprintf("%-12s %-14s %s - %s", titleCase(bk.DateStr), prettyTimeSlot(bk.TimeSlot), bk.Location, bk.Group)
		writeRow(b, line, i == m.cursor)
	}
}

func (m Model) viewGroupPicker(b *strings.Builder) {
	b.WriteString("  " + prompterPrefix + headerStyle.Render("Select a laundry room.") + "\n\n")
	for i, g := range m.groups {
		writeRow(b, g.Name, i == m.cursor)
	}
}

func (m Model) viewWatches(b *strings.Builder) {
	b.WriteString("  " + prompterPrefix + headerStyle.Render("Here are your active watches.") + "\n\n")
	if len(m.watches) == 0 {
		b.WriteString("  No active watches.\n")
		b.WriteString("  " + dimStyle.Render("Browse the calendar and press w on a slot to watch it.") + "\n")
		return
	}
	page := m.watchesPageSize()
	start := m.watchesOffset
	end := start + page
	if end > len(m.watches) {
		end = len(m.watches)
	}
	if start > 0 {
		b.WriteString("  " + dimStyle.Render(fmt.Sprintf("↑ %d more above", start)) + "\n")
	}
	for i := start; i < end; i++ {
		w := m.watches[i]
		line := fmt.Sprintf("%-12s %-14s %s", watch.FormatDateSv(w.TargetDate), w.TimeSlot, w.GroupName)
		writeRow(b, line, i == m.cursor)
	}
	if end < len(m.watches) {
		b.WriteString("  " + dimStyle.Render(fmt.Sprintf("↓ %d more below", len(m.watches)-end)) + "\n")
	}
}

func (m Model) viewCalendar(b *strings.Builder) {
	groupName := ""
	if m.calGroupIdx < len(m.groups) {
		groupName = m.groups[m.calGroupIdx].Name
	}
	b.WriteString("  " + headerStyle.Render(groupName) + "\n")

	ref := time.Now()
	if m.calPassDate != "" {
		ref, _ = time.Parse("2006-01-02", m.calPassDate)
	}
	b.WriteString("  " + dimStyle.Render(formatMonthYear(ref)) + "\n\n")

	if len(m.days) == 0 {
		b.WriteString("  No data.\n")
		return
	}

	const colWidth = 14
	const timeWidth = 16

	row := fmt.Sprintf("  %-*s", timeWidth, "")
	for _, d := range m.days {
		header := fmt.Sprintf("%s %s", titleCase(firstRunes(d.Weekday, 3)), d.DayNum)
		row += fmt.Sprintf("%-*s", colWidth, header)
	}
	b.WriteString(headerStyle.Render(row) + "\n")

	numRows := m.calNumRows()
	for si := 0; si < numRows; si++ {
		timeLabel := ""
		cellRow := ""
		for ci, d := range m.days {
			if si >= len(d.Intervals) {
				cellRow += fmt.Sprintf("%-*s", colWidth, "")
				continue
			}
			iv := d.Intervals[si]
			if timeLabel == "" {
				timeLabel = iv.TimeSlot
			}
			cell := m.renderCell(iv, ci, si)
			cellRow += cell + strings.Repeat(" ", colWidth-lipgloss.Width(cell))
		}
		b.WriteString(fmt.Sprintf("  %-*s%s\n", timeWidth, timeLabel, cellRow))
	}
}

func (m Model) renderCell(iv aptus.Interval, col, row int) string {
	isCursor := m.calRow == row && m.calCol == col

	switch iv.Status {
	case aptus.StatusFree:
		if isCursor {
			return selectedStyle.Render("> free")
		}
		return freeStyle.Render("● free")

	case aptus.StatusBooked:
		if isCursor {
			return selectedStyle.Render("> yours")
		}
		return bookedStyle.Render("■ yours")
	}

	// Unavailable: distinguish watched vs. booked-elsewhere.
	switch {
	case m.isWatched(col, row):
		if isCursor {
			return selectedStyle.Render("> watch")
		}
		return titleStyle.Render("◎ watch")
	case m.hasOtherRoomBooking(col, row):
		if isCursor {
			return selectedStyle.Render("> other")
		}
		return otherStyle.Render("▪ other")
	case isCursor:
		return selectedStyle.Render("> —")
	default:
		return dimStyle.Render("—")
	}
}

func (m Model) footerHints() string {
	switch m.screen {
	case screenMain:
		return "↑/↓ navigate · enter select · q quit"
	case screenFirstAvailable:
		return "↑/↓ navigate · enter book · r refresh · esc back"
	case screenManageBookings:
		return "↑/↓ navigate · enter cancel · r refresh · esc back"
	case screenGroupPicker:
		return "↑/↓ navigate · enter select · esc back"
	case screenCalendar:
		return "↑/↓/←/→ navigate · enter book/cancel · w watch · tab room · r refresh · esc back"
	case screenWatches:
		return "↑/↓ navigate · pgup/pgdn · g/G top/bottom · enter/d remove · esc back"
	}
	return ""
}

func writeRow(b *strings.Builder, line string, selected bool) {
	if selected {
		b.WriteString(selectedStyle.Render("> "+line) + "\n")
	} else {
		b.WriteString("  " + line + "\n")
	}
}

// ── Helpers ───────────────────────────────────────────────────────────────

// titleCase lowercases s then uppercases the first rune of each word.
// Rune-aware so Swedish characters survive.
func titleCase(s string) string {
	words := strings.Fields(strings.ToLower(s))
	for i, w := range words {
		if w == "" {
			continue
		}
		runes := []rune(w)
		runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
		words[i] = string(runes)
	}
	return strings.Join(words, " ")
}

// firstRunes returns the first n runes of s, never slicing mid-codepoint.
func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

var monthNamesSv = [...]string{
	"Januari", "Februari", "Mars", "April", "Maj", "Juni",
	"Juli", "Augusti", "September", "Oktober", "November", "December",
}

func formatMonthYear(t time.Time) string {
	return fmt.Sprintf("%s %d", monthNamesSv[t.Month()-1], t.Year())
}

// prettyTimeSlot formats a time slot as "HH:MM - HH:MM" regardless of input
// whitespace.
func prettyTimeSlot(ts string) string {
	parts := strings.Split(normalizeWS(ts), "-")
	if len(parts) == 2 {
		return parts[0] + " - " + parts[1]
	}
	return ts
}

// bookingDayNum extracts the day number from a DateStr like "MÅN 6 APR".
func bookingDayNum(dateStr string) string {
	parts := strings.Fields(dateStr)
	if len(parts) >= 2 {
		return parts[1]
	}
	return ""
}

func (m Model) hasOtherRoomBooking(col, row int) bool {
	if col >= len(m.days) || row >= len(m.days[col].Intervals) {
		return false
	}
	dayNum := m.days[col].DayNum
	cellTime := normalizeWS(m.days[col].Intervals[row].TimeSlot)
	for _, b := range m.calBookings {
		if b.IsHistory {
			continue
		}
		if bookingDayNum(b.DateStr) == dayNum && normalizeWS(b.TimeSlot) == cellTime {
			return true
		}
	}
	return false
}

func (m Model) isWatched(col, row int) bool {
	if col >= len(m.days) || row >= len(m.days[col].Intervals) {
		return false
	}
	groupID := 0
	if m.calGroupIdx < len(m.groups) {
		groupID = m.groups[m.calGroupIdx].ID
	}
	cell := watch.Watch{
		GroupID:    groupID,
		TargetDate: m.calCellDate(col),
		TimeSlot:   m.days[col].Intervals[row].TimeSlot,
	}
	for _, w := range m.watches {
		if w.Equal(cell) {
			return true
		}
	}
	return false
}

func normalizeWS(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, " ", ""), " ", "")
}
