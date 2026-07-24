package tui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/schedule"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.windowH = msg.Height
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case loginDoneMsg:
		m.loading = false
		if msg.err != nil {
			m.LoginErr = msg.err
			return m, tea.Quit
		}
		return m, m.fetchBookings()

	case bookingsFetchedMsg:
		m.loading = false
		var cmd tea.Cmd
		if msg.err != nil {
			if m.screen != screenMain {
				m.message = errorStyle.Render("Error: " + msg.err.Error())
			}
		} else {
			m.bookings = msg.bookings
			cmd = m.exportIcs(m.bookings)
			if m.screen != screenMain {
				m.message = ""
			}
		}
		if m.screen == screenManageBookings {
			m.cursor = 0
		}
		return m, cmd

	case slotsFetchedMsg:
		m.loading = false
		if msg.err != nil {
			m.message = errorStyle.Render("Error: " + msg.err.Error())
		} else {
			m.slots = msg.slots
			m.message = ""
		}
		m.cursor = 0
		return m, nil

	case groupsFetchedMsg:
		m.loading = false
		if msg.err != nil {
			m.message = errorStyle.Render("Error: " + msg.err.Error())
		} else {
			m.groups = msg.groups
			sort.Slice(m.groups, func(i, j int) bool {
				return m.groups[i].Name < m.groups[j].Name
			})
			m.message = ""
		}
		m.cursor = 0
		return m, nil

	case calendarFetchedMsg:
		m.loading = false
		var cmd tea.Cmd
		if msg.err != nil {
			m.message = errorStyle.Render("Error: " + msg.err.Error())
		} else {
			m.days = msg.days
			m.calBookings = msg.bookings
			cmd = m.exportIcs(m.calBookings)
			m.message = ""
		}
		m.applyCalendarTargets()
		return m, cmd

	case actionDoneMsg:
		m.loading = false
		if msg.err != nil {
			m.message = errorStyle.Render("Failed: " + msg.err.Error())
		} else {
			m.message = successStyle.Render(msg.msg)
		}
		cmds := []tea.Cmd{m.refreshCurrentScreen()}
		if m.screen == screenFirstAvailable {
			// The slots screen doesn't refetch bookings on its own; do it so
			// the main menu and the iCal export pick up the new booking.
			cmds = append(cmds, m.fetchBookings())
		}
		return m, tea.Batch(cmds...)

	case pollTickMsg:
		// Perpetual loop started in Init; runs the schedule pass only while
		// auto-book is on.
		if m.schedule.Enabled {
			return m, tea.Batch(m.checkSchedule(), pollTicker())
		}
		return m, pollTicker()

	case scheduleCheckDoneMsg:
		if msg.err != nil || len(msg.bookedDescs) == 0 {
			// Transient errors are retried on the next tick; stay quiet.
			return m, nil
		}
		m.message = successStyle.Render("\a🗓️ Scheduled: " + strings.Join(msg.bookedDescs, ", "))
		cmds := []tea.Cmd{m.fetchBookings()}
		if m.screen == screenCalendar {
			cmds = append(cmds, m.fetchCalendar())
		}
		return m, tea.Batch(cmds...)

	case calendarPushDoneMsg:
		if msg.err != nil {
			// Most likely a denied automation permission; make it visible so
			// the user knows to allow laundrybot → Calendar in System Settings.
			m.message = errorStyle.Render("Calendar push failed: " + msg.err.Error())
		}
		return m, nil
	}
	return m, nil
}

// applyCalendarTargets resolves the row/column targets queued before a fetch.
func (m *Model) applyCalendarTargets() {
	if m.calRowTarget >= 0 {
		m.calRow = m.calRowTarget
	} else {
		m.calRow = 0
	}
	switch {
	case m.calColTarget < 0 && len(m.days) > 0:
		m.calCol = len(m.days) - 1
	case m.calColTarget >= 0:
		m.calCol = m.calColTarget
	default:
		m.calCol = 0
	}
	m.calColTarget = 0
	m.calRowTarget = -1
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.confirming {
		switch key {
		case "y", "Y":
			m.confirming = false
			m.loading = true
			action := m.confirmAction
			return m, func() tea.Msg { return action() }
		default:
			m.confirming = false
			m.message = dimStyle.Render("Cancelled.")
			return m, nil
		}
	}

	switch m.screen {
	case screenCalendar:
		return m.handleCalendarKey(key)
	case screenSchedSettings:
		return m.handleSchedSettingsKey(key)
	}

	switch key {
	case "ctrl+c", "q":
		if m.screen == screenMain {
			return m, tea.Quit
		}
		m.screen = screenMain
		m.cursor = 0
		m.message = ""
		return m, nil

	case "esc":
		if m.screen != screenMain {
			m.screen = screenMain
		}
		m.cursor = 0
		m.message = ""
		return m, nil

	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
		return m, nil

	case "down", "j":
		m.cursor++
		m.clampCursor()
		return m, nil

	case "enter":
		return m.handleSelect()

	case "r":
		if !m.loading {
			m.loading = true
			return m, m.refreshCurrentScreen()
		}
	}
	return m, nil
}

func (m Model) handleCalendarKey(key string) (tea.Model, tea.Cmd) {
	numRows := m.calNumRows()
	numCols := len(m.days)

	switch key {
	case "ctrl+c", "q":
		m.screen = screenMain
		m.cursor = 0
		m.message = ""
		return m, nil

	case "esc":
		m.screen = screenGroupPicker
		m.cursor = 0
		m.message = ""
		return m, nil

	case "up", "k":
		if m.calRow > 0 {
			m.calRow--
		}
		return m, nil

	case "down", "j":
		if m.calRow < numRows-1 {
			m.calRow++
		}
		return m, nil

	case "left", "h":
		if m.calCol > 0 {
			m.calCol--
			return m, nil
		}
		m.shiftWeek(-7)
		m.calColTarget = -1
		m.calRowTarget = m.calRow
		m.loading = true
		return m, m.fetchCalendar()

	case "right", "l":
		if m.calCol < numCols-1 {
			m.calCol++
			return m, nil
		}
		m.shiftWeek(7)
		m.calColTarget = 0
		m.calRowTarget = m.calRow
		m.loading = true
		return m, m.fetchCalendar()

	case "enter":
		return m.handleCalendarSelect()

	case "tab":
		if len(m.groups) > 0 {
			m.calGroupIdx = (m.calGroupIdx + 1) % len(m.groups)
			m.calColTarget = m.calCol
			m.calRowTarget = m.calRow
			m.loading = true
			return m, m.fetchCalendar()
		}

	case "shift+tab":
		if len(m.groups) > 0 {
			m.calGroupIdx = (m.calGroupIdx - 1 + len(m.groups)) % len(m.groups)
			m.calColTarget = m.calCol
			m.calRowTarget = m.calRow
			m.loading = true
			return m, m.fetchCalendar()
		}

	case "r":
		if !m.loading {
			m.loading = true
			return m, m.fetchCalendar()
		}
	}
	return m, nil
}

func (m Model) calNumRows() int {
	if len(m.days) == 0 {
		return 0
	}
	return len(m.days[0].Intervals)
}

func (m Model) handleCalendarSelect() (tea.Model, tea.Cmd) {
	if m.calCol >= len(m.days) || m.calRow >= len(m.days[m.calCol].Intervals) {
		return m, nil
	}
	iv := m.days[m.calCol].Intervals[m.calRow]
	day := m.days[m.calCol]
	desc := fmt.Sprintf("%s %s %s", day.Weekday, day.DayNum, iv.TimeSlot)

	switch iv.Status {
	case aptus.StatusFree:
		passNo, passDate, groupID, ok := iv.BookParams()
		if !ok {
			return m, nil
		}
		client := m.client
		m.confirming = true
		m.confirmPrompt = fmt.Sprintf("Book %s?", desc)
		m.confirmAction = func() tea.Msg {
			err := client.BookSlot(context.Background(), passNo, passDate, groupID)
			return actionDoneMsg{msg: "✓ Booked " + desc, err: err}
		}

	case aptus.StatusBooked:
		bookingID, _ := strconv.Atoi(iv.BookingID)
		if bookingID == 0 {
			return m, nil
		}
		client := m.client
		m.confirming = true
		m.confirmPrompt = fmt.Sprintf("Cancel %s?", desc)
		m.confirmAction = func() tea.Msg {
			err := client.Unbook(context.Background(), bookingID)
			return actionDoneMsg{msg: "✓ Cancelled " + desc, err: err}
		}
	}
	return m, nil
}

func (m *Model) clampCursor() {
	mx := m.maxCursor()
	if m.cursor >= mx {
		m.cursor = mx - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m Model) maxCursor() int {
	switch m.screen {
	case screenMain:
		return len(m.mainMenuItems(m.activeBookings()))
	case screenFirstAvailable:
		return len(m.slots)
	case screenManageBookings:
		return len(m.activeBookings())
	case screenGroupPicker:
		return len(m.groups)
	case screenSchedSettings:
		return len(m.schedRows())
	}
	return 0
}

func (m Model) handleSelect() (tea.Model, tea.Cmd) {
	switch m.screen {
	case screenMain:
		return m.handleMainSelect()

	case screenFirstAvailable:
		if m.cursor < len(m.slots) {
			s := m.slots[m.cursor]
			desc := fmt.Sprintf("%s %s @ %s", titleCase(s.DateStr), s.TimeSlot, s.Group)
			client := m.client
			m.confirming = true
			m.confirmPrompt = fmt.Sprintf("Book %s?", desc)
			m.confirmAction = func() tea.Msg {
				err := client.BookSlot(context.Background(), s.PassNo, s.PassDate, s.BookingGroupID)
				return actionDoneMsg{msg: "✓ Booked " + desc, err: err}
			}
		}

	case screenManageBookings:
		active := m.activeBookings()
		if m.cursor < len(active) {
			m.confirmCancelBooking(active[m.cursor])
		}

	case screenGroupPicker:
		if m.cursor < len(m.groups) {
			m.calGroupIdx = m.cursor
			m.calPassDate = ""
			m.screen = screenCalendar
			m.calRow = 0
			m.calCol = 0
			m.loading = true
			return m, m.fetchCalendar()
		}
	}
	return m, nil
}

func (m Model) handleMainSelect() (tea.Model, tea.Cmd) {
	active := m.activeBookings()
	bookingsShown := min(len(active), mainMenuPreviewLimit)
	const navItems = 3 // browse, slots, bookings label

	if m.cursor < navItems {
		switch m.cursor {
		case 0:
			m.screen = screenGroupPicker
			m.cursor = 0
			m.loading = true
			return m, m.fetchGroups()
		case 1:
			m.screen = screenFirstAvailable
			m.cursor = 0
			m.loading = true
			return m, m.fetchSlots()
		case 2:
			m.screen = screenManageBookings
			m.cursor = 0
			m.loading = true
			return m, m.fetchBookings()
		}
	}

	bookingStart := navItems
	bookingEnd := bookingStart + bookingsShown
	if m.cursor >= bookingStart && m.cursor < bookingEnd && len(active) > 0 {
		m.confirmCancelBooking(active[m.cursor-bookingStart])
		return m, nil
	}

	if m.cursor == bookingEnd {
		return m.openScheduleSettings()
	}
	return m, nil
}

// ── Auto-book settings screen ─────────────────────────────────────────────

type schedRowKind int

const (
	schedRowEnabled schedRowKind = iota
	schedRowTarget
	schedRowSpacing
	schedRowEarliest
	schedRowLatest
	schedRowGroup
	schedRowWeekday
)

type schedRow struct {
	kind    schedRowKind
	group   aptus.BookingGroup // schedRowGroup only
	weekday time.Weekday       // schedRowWeekday only
}

// schedRows lists the settings screen's selectable rows: the fixed parameters,
// one row per discovered room, and one per weekday.
func (m Model) schedRows() []schedRow {
	rows := []schedRow{
		{kind: schedRowEnabled},
		{kind: schedRowTarget},
		{kind: schedRowSpacing},
		{kind: schedRowEarliest},
		{kind: schedRowLatest},
	}
	for _, g := range m.groups {
		rows = append(rows, schedRow{kind: schedRowGroup, group: g})
	}
	for _, wd := range schedule.WeekOrder {
		rows = append(rows, schedRow{kind: schedRowWeekday, weekday: wd})
	}
	return rows
}

// openScheduleSettings enters the settings editor on a draft copy of the
// config, fetching the room list first if it isn't loaded yet.
func (m Model) openScheduleSettings() (tea.Model, tea.Cmd) {
	m.schedDraft = m.schedule.Clone()
	m.screen = screenSchedSettings
	m.cursor = 0
	m.message = ""
	if len(m.groups) == 0 {
		m.loading = true
		return m, m.fetchGroups()
	}
	return m, nil
}

func (m Model) handleSchedSettingsKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "ctrl+c", "q", "esc":
		return m.saveScheduleSettings()

	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
		return m, nil

	case "down", "j":
		m.cursor++
		m.clampCursor()
		return m, nil

	case "left", "h":
		m.adjustSchedRow(-1)
		return m, nil

	case "right", "l":
		m.adjustSchedRow(+1)
		return m, nil

	case "enter", " ", "space":
		m.toggleSchedRow()
		return m, nil

	case "d", "backspace":
		m.clearSchedRow()
		return m, nil
	}
	return m, nil
}

// adjustSchedRow tweaks the value under the cursor by delta steps.
func (m *Model) adjustSchedRow(delta int) {
	rows := m.schedRows()
	if m.cursor >= len(rows) {
		return
	}
	switch rows[m.cursor].kind {
	case schedRowEnabled:
		m.schedDraft.Enabled = delta > 0
	case schedRowTarget:
		m.schedDraft.TargetBookings = clamp(m.schedDraft.TargetBookings+delta, 1, aptus.MaxActiveBookings)
	case schedRowSpacing:
		m.schedDraft.SpacingDays = clamp(m.schedDraft.SpacingDays+delta, 0, 14)
	case schedRowEarliest:
		m.schedDraft.EarliestStart = adjustClock(m.schedDraft.EarliestStart, delta, 16*60)
	case schedRowLatest:
		m.schedDraft.LatestStart = adjustClock(m.schedDraft.LatestStart, delta, 22*60)
	default:
		m.toggleSchedRow()
	}
}

// toggleSchedRow flips the toggle under the cursor. Emptying a selection is
// refused rather than silently meaning "match everything".
func (m *Model) toggleSchedRow() {
	rows := m.schedRows()
	if m.cursor >= len(rows) {
		return
	}
	row := rows[m.cursor]
	switch row.kind {
	case schedRowEnabled:
		m.schedDraft.Enabled = !m.schedDraft.Enabled

	case schedRowGroup:
		selected := map[int]bool{}
		for _, g := range m.schedDraft.MatchGroups(m.groups) {
			selected[g.ID] = true
		}
		if selected[row.group.ID] && len(selected) == 1 {
			m.message = dimStyle.Render("At least one room must stay selected.")
			return
		}
		selected[row.group.ID] = !selected[row.group.ID]
		m.schedDraft.SetSelectedGroups(m.groups, selected)
		m.message = ""

	case schedRowWeekday:
		selected := m.schedDraft.SelectedWeekdays()
		if selected[row.weekday] {
			count := 0
			for _, on := range selected {
				if on {
					count++
				}
			}
			if count == 1 {
				m.message = dimStyle.Render("At least one day must stay selected.")
				return
			}
		}
		selected[row.weekday] = !selected[row.weekday]
		m.schedDraft.SetSelectedWeekdays(selected)
		m.message = ""

	default:
		m.adjustSchedRow(+1)
	}
}

// clearSchedRow removes the time bound under the cursor ("any").
func (m *Model) clearSchedRow() {
	rows := m.schedRows()
	if m.cursor >= len(rows) {
		return
	}
	switch rows[m.cursor].kind {
	case schedRowEarliest:
		m.schedDraft.EarliestStart = ""
	case schedRowLatest:
		m.schedDraft.LatestStart = ""
	}
}

// saveScheduleSettings applies the draft, persists it, and returns to the
// main menu, running an immediate top-up pass if auto-book is on.
func (m Model) saveScheduleSettings() (tea.Model, tea.Cmd) {
	if err := schedule.Save(m.schedulePath, m.schedDraft); err != nil {
		m.message = errorStyle.Render("Save failed: " + err.Error())
		return m, nil
	}
	m.schedule = m.schedDraft
	m.screen = screenMain
	m.cursor = 0
	if m.schedule.Enabled {
		m.message = dimStyle.Render("Auto-book on: " + m.schedule.Summary())
		return m, m.checkSchedule()
	}
	m.message = dimStyle.Render("Auto-book off.")
	return m, nil
}

// adjustClock steps a "HH:MM" bound by hours, starting from def when unset.
func adjustClock(s string, deltaHours, def int) string {
	min, ok := schedule.ClockMinutes(s)
	if !ok {
		return schedule.FormatClock(def)
	}
	return schedule.FormatClock(clamp(min+deltaHours*60, 0, 23*60+59))
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (m *Model) confirmCancelBooking(bk aptus.Booking) {
	desc := fmt.Sprintf("%s %s @ %s", titleCase(bk.DateStr), bk.TimeSlot, bk.Group)
	m.confirming = true
	m.confirmPrompt = fmt.Sprintf("Cancel %s?", desc)
	client := m.client
	m.confirmAction = func() tea.Msg {
		return actionDoneMsg{msg: "✓ Cancelled " + desc, err: client.Unbook(context.Background(), bk.BookingID)}
	}
}

func (m Model) activeBookings() []aptus.Booking {
	var active []aptus.Booking
	for _, b := range m.bookings {
		if !b.IsHistory {
			active = append(active, b)
		}
	}
	return active
}
