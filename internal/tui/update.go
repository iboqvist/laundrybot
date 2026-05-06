package tui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/iboqvist/laundrybot/internal/aptus"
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
		return m, m.fetchBookings()

	case bookingsFetchedMsg:
		m.loading = false
		if msg.err != nil {
			if m.screen != screenMain {
				m.message = errorStyle.Render("Error: " + msg.err.Error())
			}
		} else {
			m.bookings = msg.bookings
			if m.screen != screenMain {
				m.message = ""
			}
		}
		if m.screen == screenManageBookings {
			m.cursor = 0
		}
		return m, nil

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
		if msg.err != nil {
			m.message = errorStyle.Render("Error: " + msg.err.Error())
		} else {
			m.days = msg.days
			m.calBookings = msg.bookings
			m.message = ""
		}
		m.applyCalendarTargets()
		return m, nil

	case actionDoneMsg:
		m.loading = false
		if msg.err != nil {
			m.message = errorStyle.Render("Failed: " + msg.err.Error())
		} else {
			m.message = successStyle.Render(msg.msg)
		}
		return m, m.refreshCurrentScreen()

	case watchTickMsg:
		if len(m.watches) == 0 {
			return m, nil
		}
		return m, m.checkWatches()

	case watchCheckDoneMsg:
		m.watches = msg.remaining
		if len(msg.bookedDescs) > 0 || msg.expired > 0 {
			_ = watch.Save(m.watchesPath, m.watches)
		}
		if len(msg.bookedDescs) > 0 {
			m.message = successStyle.Render("\a🎉 Auto-booked: " + strings.Join(msg.bookedDescs, ", "))
		} else if msg.expired > 0 {
			m.message = dimStyle.Render(fmt.Sprintf("%d expired watch(es) removed", msg.expired))
		}
		var cmds []tea.Cmd
		if len(msg.bookedDescs) > 0 {
			// Refresh bookings so the main menu / manage screen reflects the
			// new auto-booking. Also refresh the calendar if it's visible so
			// the booked cell flips from "watch" to "yours".
			cmds = append(cmds, m.fetchBookings())
			if m.screen == screenCalendar {
				cmds = append(cmds, m.fetchCalendar())
			}
		}
		if len(m.watches) > 0 {
			cmds = append(cmds, watchTicker())
		}
		return m, tea.Batch(cmds...)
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

	case "w":
		return m.handleCalendarWatch()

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
	iv := m.days[m.calCol].Intervals[m.calRow]
	if iv.Status == aptus.StatusFree || iv.Status == aptus.StatusBooked {
		// "free" can be booked directly; "booked" means it's already yours.
		m.message = dimStyle.Render("This slot is already available or yours.")
		return m, nil
	}

	groupID := 0
	groupName := ""
	if m.calGroupIdx < len(m.groups) {
		groupID = m.groups[m.calGroupIdx].ID
		groupName = m.groups[m.calGroupIdx].Name
	}

	w := watch.Watch{
		GroupID:    groupID,
		GroupName:  groupName,
		TargetDate: m.calCellDate(m.calCol),
		TimeSlot:   iv.TimeSlot,
	}
	for _, existing := range m.watches {
		if existing.Equal(w) {
			m.message = dimStyle.Render("Already watching this slot.")
			return m, nil
		}
	}

	m.watches = append(m.watches, w)
	watch.Sort(m.watches)
	m.message = ""
	if err := watch.Save(m.watchesPath, m.watches); err != nil {
		m.message = errorStyle.Render("Save failed: " + err.Error())
	}
	if len(m.watches) == 1 {
		return m, watchTicker()
	}
	return m, nil
}

func (m Model) handleWatchesKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "ctrl+c", "q", "esc":
		m.screen = screenMain
		m.cursor = 0
		m.watchesOffset = 0
		m.message = ""
		return m, nil

	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
		m.clampWatchesOffset()
		return m, nil

	case "down", "j":
		m.cursor++
		m.clampCursor()
		m.clampWatchesOffset()
		return m, nil

	case "pgup":
		m.cursor -= m.watchesPageSize()
		if m.cursor < 0 {
			m.cursor = 0
		}
		m.clampWatchesOffset()
		return m, nil

	case "pgdown":
		m.cursor += m.watchesPageSize()
		m.clampCursor()
		m.clampWatchesOffset()
		return m, nil

	case "home", "g":
		m.cursor = 0
		m.clampWatchesOffset()
		return m, nil

	case "end", "G":
		m.cursor = len(m.watches) - 1
		if m.cursor < 0 {
			m.cursor = 0
		}
		m.clampWatchesOffset()
		return m, nil

	case "enter", "d", "backspace":
		m.removeWatch(m.cursor)
		m.clampWatchesOffset()
		return m, nil
	}
	return m, nil
}

func (m Model) watchesPageSize() int {
	const chrome = 8 // header + blanks + message line + footer + trailing blank
	const fallback = 20
	if m.windowH <= 0 {
		return fallback
	}
	if size := m.windowH - chrome; size >= 3 {
		return size
	}
	return 3
}

func (m *Model) clampWatchesOffset() {
	if len(m.watches) == 0 {
		m.watchesOffset = 0
		return
	}
	page := m.watchesPageSize()
	maxOffset := len(m.watches) - page
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.watchesOffset > maxOffset {
		m.watchesOffset = maxOffset
	}
	if m.watchesOffset < 0 {
		m.watchesOffset = 0
	}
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
	case screenGroupPicker:
		return len(m.groups)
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
	watchesShown := min(len(m.watches), mainMenuPreviewLimit)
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
	if m.cursor >= watchStart && m.cursor < watchEnd && len(m.watches) > 0 {
		m.removeWatch(m.cursor - watchStart)
	}
	return m, nil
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

func (m *Model) removeWatch(idx int) {
	if idx < 0 || idx >= len(m.watches) {
		return
	}
	removed := m.watches[idx]
	m.watches = append(m.watches[:idx], m.watches[idx+1:]...)
	m.message = dimStyle.Render("Removed watch: " + removed.Desc())
	if err := watch.Save(m.watchesPath, m.watches); err != nil {
		m.message = errorStyle.Render("Save failed: " + err.Error())
	}
	m.clampCursor()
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
