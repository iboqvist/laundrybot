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
	"github.com/iboqvist/laundrybot/internal/watch"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.windowH = msg.Height
		m.clampWatchesOffset()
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
		cmds := []tea.Cmd{m.fetchBookings()}
		if len(m.watches) > 0 {
			cmds = append(cmds, m.checkWatches())
		} else if m.schedule.Enabled {
			// Automation starts only after login succeeds; Bubble Tea batches
			// commands concurrently, so starting it in Init races authentication.
			cmds = append(cmds, m.checkSchedule())
		}
		return m, tea.Batch(cmds...)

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
		if m.screen == screenCalendar && len(m.groups) > 0 {
			m.loading = true
			return m, m.fetchCalendar()
		}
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
		// Exact watches have priority over the broad schedule. This leaves
		// booking capacity available for a watched slot when it frees up.
		if len(m.watches) > 0 {
			return m, tea.Batch(m.checkWatches(), pollTicker())
		}
		if m.schedule.Enabled {
			return m, tea.Batch(m.checkSchedule(), pollTicker())
		}
		return m, pollTicker()

	case watchCheckDoneMsg:
		var removed []watch.Watch
		if len(msg.bookedDescs) > 0 || msg.expired > 0 {
			removed = watchDiff(m.watches, msg.remaining)
		}
		m.watches = msg.remaining
		switch {
		case len(msg.bookedDescs) > 0:
			m.message = successStyle.Render("\a🎉 Watched slot booked: " + strings.Join(msg.bookedDescs, ", "))
		case msg.expired > 0:
			m.message = dimStyle.Render(fmt.Sprintf("%d expired watch(es) removed", msg.expired))
		}
		var cmds []tea.Cmd
		if len(removed) > 0 {
			cmds = append(cmds, m.removeWatches(removed))
		}
		if len(msg.bookedDescs) > 0 {
			cmds = append(cmds, m.fetchBookings(), m.notifyBooked(msg.bookedDescs))
			if m.screen == screenCalendar {
				cmds = append(cmds, m.fetchCalendar())
			}
		} else if len(m.watches) == 0 && m.schedule.Enabled {
			cmds = append(cmds, m.checkSchedule())
		}
		return m, tea.Batch(cmds...)

	case watchesSavedMsg:
		if msg.err != nil {
			m.message = errorStyle.Render("Save watches failed: " + msg.err.Error())
			return m, nil
		}
		m.watches = msg.watches
		m.clampCursor()
		m.clampWatchesOffset()
		return m, nil

	case scheduleSavedMsg:
		if msg.err != nil {
			m.message = errorStyle.Render("Save failed: " + msg.err.Error())
		}
		return m, nil

	case notifyDoneMsg:
		if msg.err != nil {
			m.message = errorStyle.Render("Notification failed: " + msg.err.Error())
		}
		return m, nil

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
	if m.calJumpToNow {
		m.calJumpToNow = false
		now := time.Now()
		if col := m.calTodayCol(now); col >= 0 {
			m.calCol = col
			m.calRow = m.calNowRow(col, now)
			m.calColTarget = 0
			m.calRowTarget = -1
			return
		}
	}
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
	case screenWatches:
		return m.handleWatchesKey(key)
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
		m.screen = screenMain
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

	case "w":
		return m.handleCalendarWatch()

	case "t":
		m.calPassDate = ""
		m.calJumpToNow = true
		m.loading = true
		return m, m.fetchCalendar()

	case "r":
		if !m.loading {
			m.loading = true
			return m, m.fetchCalendar()
		}
	}
	return m, nil
}

func (m Model) handleCalendarWatch() (tea.Model, tea.Cmd) {
	if m.calCol >= len(m.days) || m.calRow >= len(m.days[m.calCol].Intervals) {
		return m, nil
	}
	interval := m.days[m.calCol].Intervals[m.calRow]
	if interval.Status == aptus.StatusFree || interval.Status == aptus.StatusBooked {
		m.message = dimStyle.Render("This slot is already available or yours.")
		return m, nil
	}
	if m.calGroupIdx >= len(m.groups) {
		return m, nil
	}

	group := m.groups[m.calGroupIdx]
	candidate := watch.Watch{
		GroupID:    group.ID,
		GroupName:  group.Name,
		TargetDate: m.calCellDate(m.calCol),
		TimeSlot:   interval.TimeSlot,
	}
	for i, existing := range m.watches {
		if existing.Equal(candidate) {
			return m, m.removeWatch(i)
		}
	}

	next := append(append([]watch.Watch(nil), m.watches...), candidate)
	watch.Sort(next)
	m.watches = next
	m.message = successStyle.Render("Watching: " + candidate.Desc())
	store := m.store
	return m, func() tea.Msg {
		watches, err := store.AddWatch(context.Background(), candidate)
		return watchesSavedMsg{watches: watches, err: err}
	}
}

func (m Model) handleWatchesKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "ctrl+c", "q", "esc":
		m.screen = screenMain
		m.cursor = 0
		m.watchesOffset = 0
		m.message = ""
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
		m.clampWatchesOffset()
	case "down", "j":
		m.cursor++
		m.clampCursor()
		m.clampWatchesOffset()
	case "pgup":
		m.cursor -= m.watchesPageSize()
		if m.cursor < 0 {
			m.cursor = 0
		}
		m.clampWatchesOffset()
	case "pgdown":
		m.cursor += m.watchesPageSize()
		m.clampCursor()
		m.clampWatchesOffset()
	case "home", "g":
		m.cursor = 0
		m.clampWatchesOffset()
	case "end", "G":
		m.cursor = max(0, len(m.watches)-1)
		m.clampWatchesOffset()
	case "enter", "d", "backspace":
		cmd := m.removeWatch(m.cursor)
		m.clampWatchesOffset()
		return m, cmd
	}
	return m, nil
}

func (m Model) watchesPageSize() int {
	const (
		chrome   = 8
		fallback = 20
	)
	if m.windowH <= 0 {
		return fallback
	}
	return max(3, m.windowH-chrome)
}

func (m *Model) clampWatchesOffset() {
	if len(m.watches) == 0 {
		m.watchesOffset = 0
		return
	}
	page := m.watchesPageSize()
	m.watchesOffset = min(m.watchesOffset, max(0, len(m.watches)-page))
	m.watchesOffset = max(0, m.watchesOffset)
	if m.cursor < m.watchesOffset {
		m.watchesOffset = m.cursor
	}
	if m.cursor >= m.watchesOffset+page {
		m.watchesOffset = m.cursor - page + 1
	}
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
	case screenSchedSettings:
		return len(m.schedRows())
	case screenWatches:
		return len(m.watches)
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
	}
	return m, nil
}

func (m Model) handleMainSelect() (tea.Model, tea.Cmd) {
	active := m.activeBookings()
	bookingsShown := min(len(active), mainMenuPreviewLimit)
	watchesShown := min(len(m.watches), mainMenuPreviewLimit)
	const navItems = 3 // browse, slots, bookings label

	if m.cursor < navItems {
		switch m.cursor {
		case 0:
			return m.openCalendar()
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

	watchLabelIdx := bookingEnd
	if m.cursor == watchLabelIdx {
		m.screen = screenWatches
		m.cursor = 0
		m.watchesOffset = 0
		m.message = ""
		return m, nil
	}

	watchStart := watchLabelIdx + 1
	watchEnd := watchStart + watchesShown
	if m.cursor >= watchStart && m.cursor < watchEnd {
		return m, m.removeWatch(m.cursor - watchStart)
	}

	if m.cursor == watchEnd {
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

// openCalendar enters the calendar on the first room, at today's current
// slot, fetching the room list first if it isn't loaded yet.
func (m Model) openCalendar() (tea.Model, tea.Cmd) {
	m.screen = screenCalendar
	m.cursor = 0
	m.message = ""
	m.calGroupIdx = 0
	m.calPassDate = ""
	m.calRow = 0
	m.calCol = 0
	m.calJumpToNow = true
	m.loading = true
	if len(m.groups) == 0 {
		return m, m.fetchGroups()
	}
	return m, m.fetchCalendar()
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

// saveScheduleSettings applies the draft, persists it in the background, and
// returns to the main menu, running an immediate top-up pass if auto-book is
// on.
func (m Model) saveScheduleSettings() (tea.Model, tea.Cmd) {
	draft := m.schedDraft
	store := m.store
	save := func() tea.Msg {
		return scheduleSavedMsg{err: store.SaveSchedule(context.Background(), draft)}
	}
	m.schedule = draft
	m.screen = screenMain
	m.cursor = 0
	if m.schedule.Enabled {
		if len(m.watches) > 0 {
			m.message = dimStyle.Render(fmt.Sprintf("Auto-book on; paused for %d targeted watch(es).", len(m.watches)))
			return m, save
		}
		m.message = dimStyle.Render("Auto-book on: " + m.schedule.Summary())
		return m, tea.Batch(save, m.checkSchedule())
	}
	m.message = dimStyle.Render("Auto-book off.")
	return m, save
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

// removeWatch removes the watch at index optimistically and persists the
// removal in the background. The returned command delivers the server/file
// state via watchesSavedMsg.
func (m *Model) removeWatch(index int) tea.Cmd {
	if index < 0 || index >= len(m.watches) {
		return nil
	}
	removed := m.watches[index]
	next := append([]watch.Watch(nil), m.watches[:index]...)
	next = append(next, m.watches[index+1:]...)
	m.watches = next
	m.message = dimStyle.Render("Removed watch: " + removed.Desc())
	m.clampCursor()
	store := m.store
	return func() tea.Msg {
		watches, err := store.RemoveWatch(context.Background(), index)
		return watchesSavedMsg{watches: watches, err: err}
	}
}

// removeWatches persists the removal of resolved watches in the background.
func (m Model) removeWatches(toRemove []watch.Watch) tea.Cmd {
	store := m.store
	return func() tea.Msg {
		watches, err := store.RemoveWatches(context.Background(), toRemove)
		return watchesSavedMsg{watches: watches, err: err}
	}
}

// watchDiff returns the watches in before that are not in after.
func watchDiff(before, after []watch.Watch) []watch.Watch {
	var removed []watch.Watch
	for _, b := range before {
		found := false
		for _, a := range after {
			if a.Equal(b) {
				found = true
				break
			}
		}
		if !found {
			removed = append(removed, b)
		}
	}
	return removed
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
