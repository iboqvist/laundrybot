// Package tui implements the interactive booking interface.
package tui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"laundrybot/internal/aptus"
	"laundrybot/internal/watch"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ── Styles ────────────────────────────────────────────────────────────────

var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	selectedStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("14"))
	dimStyle      = lipgloss.NewStyle().Faint(true)
	successStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	errorStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	freeStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	bookedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("12"))
	otherStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("13"))
	headerStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "0", Dark: "15"})
)

const (
	prompterPrefix = "🧺🤖: "
	watchPollEvery = 30 * time.Second

	// mainMenuPreviewLimit caps how many bookings/watches are listed inline on
	// the main menu. The full lists live on dedicated screens.
	mainMenuPreviewLimit = 3
)

// ── Screens ───────────────────────────────────────────────────────────────

type screen int

const (
	screenMain screen = iota
	screenFirstAvailable
	screenManageBookings
	screenGroupPicker
	screenCalendar
	screenWatches
)

// ── Messages ──────────────────────────────────────────────────────────────

type loginDoneMsg struct{ err error }
type bookingsFetchedMsg struct {
	bookings []aptus.Booking
	err      error
}
type slotsFetchedMsg struct {
	slots []aptus.AvailableSlot
	err   error
}
type groupsFetchedMsg struct {
	groups []aptus.BookingGroup
	err    error
}
type calendarFetchedMsg struct {
	days     []aptus.DaySlots
	bookings []aptus.Booking
	err      error
}
type actionDoneMsg struct {
	msg string
	err error
}
type watchTickMsg struct{}
type watchCheckDoneMsg struct {
	bookedDescs []string
	remaining   []watch.Watch
	expired     int
}

// ── Model ─────────────────────────────────────────────────────────────────

type Model struct {
	client      *aptus.Client
	watchesPath string

	screen   screen
	cursor   int
	spinner  spinner.Model
	loading  bool
	message  string
	LoginErr error // exported so the caller can decide whether to re-prompt

	// Data
	bookings []aptus.Booking
	slots    []aptus.AvailableSlot
	groups   []aptus.BookingGroup
	days     []aptus.DaySlots

	// Calendar state
	calGroupIdx  int
	calPassDate  string
	calRow       int             // row in the grid (time-slot index)
	calCol       int             // column in the grid (day index)
	calColTarget int             // desired column after fetch (-1 = last column, >= 0 = exact)
	calRowTarget int             // desired row after fetch (-1 = keep unset, >= 0 = exact)
	calBookings  []aptus.Booking // user's bookings across all rooms

	// Watches
	watches       []watch.Watch
	watchesOffset int

	// Window
	windowH int

	// Confirmation
	confirming    bool
	confirmPrompt string
	confirmAction func() tea.Msg
}

// New constructs a model. watchesPath is where watches are persisted.
func New(client *aptus.Client, watchesPath string) Model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	m := Model{
		client:      client,
		watchesPath: watchesPath,
		screen:      screenMain,
		spinner:     s,
		loading:     true,
	}
	ws, _ := watch.Load(watchesPath)
	m.watches = ws
	return m
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.spinner.Tick, m.doLogin}
	if len(m.watches) > 0 {
		cmds = append(cmds, watchTicker())
	}
	return tea.Batch(cmds...)
}

func (m Model) doLogin() tea.Msg {
	return loginDoneMsg{err: m.client.Login(context.Background())}
}

// ── Update ────────────────────────────────────────────────────────────────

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
		if len(m.watches) > 0 {
			return m, watchTicker()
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

// ── Commands ──────────────────────────────────────────────────────────────

func (m Model) fetchBookings() tea.Cmd {
	client := m.client
	return func() tea.Msg {
		b, err := client.GetMyBookings(context.Background())
		return bookingsFetchedMsg{bookings: b, err: err}
	}
}

func (m Model) fetchSlots() tea.Cmd {
	client := m.client
	return func() tea.Msg {
		s, err := client.GetFirstAvailable(context.Background(), 15)
		return slotsFetchedMsg{slots: s, err: err}
	}
}

func (m Model) fetchGroups() tea.Cmd {
	client := m.client
	return func() tea.Msg {
		g, err := client.GetBookingGroups(context.Background())
		return groupsFetchedMsg{groups: g, err: err}
	}
}

func (m Model) fetchCalendar() tea.Cmd {
	groupID := 0
	if m.calGroupIdx < len(m.groups) {
		groupID = m.groups[m.calGroupIdx].ID
	}
	passDate := m.calPassDate
	client := m.client
	return func() tea.Msg {
		ctx := context.Background()
		d, err := client.GetWeekCalendar(ctx, groupID, passDate)
		if err != nil {
			return calendarFetchedMsg{err: err}
		}
		b, _ := client.GetMyBookings(ctx)
		return calendarFetchedMsg{days: d, bookings: b}
	}
}

func (m *Model) shiftWeek(days int) {
	d := time.Now()
	if m.calPassDate != "" {
		d, _ = time.Parse("2006-01-02", m.calPassDate)
	}
	m.calPassDate = d.AddDate(0, 0, days).Format("2006-01-02")
}

func watchTicker() tea.Cmd {
	return tea.Tick(watchPollEvery, func(time.Time) tea.Msg {
		return watchTickMsg{}
	})
}

func (m Model) checkWatches() tea.Cmd {
	watches := append([]watch.Watch(nil), m.watches...)
	client := m.client
	return func() tea.Msg {
		res := watch.RunPass(context.Background(), client, watches, time.Now())
		descs := make([]string, len(res.Booked))
		for i, w := range res.Booked {
			descs[i] = w.Desc()
		}
		return watchCheckDoneMsg{bookedDescs: descs, remaining: res.Remaining, expired: res.Expired}
	}
}

// calCellDate computes the actual date for a calendar column.
// Returns midnight local time so comparisons via Equal() are stable.
func (m Model) calCellDate(col int) time.Time {
	ref := time.Now()
	if m.calPassDate != "" {
		ref, _ = time.Parse("2006-01-02", m.calPassDate)
	}
	// Snap to Monday of the reference week (ISO week starts Monday).
	wd := ref.Weekday()
	offset := int(time.Monday - wd)
	if wd == time.Sunday {
		offset = -6
	}
	monday := ref.AddDate(0, 0, offset)
	d := monday.AddDate(0, 0, col)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.Local)
}

func (m Model) refreshCurrentScreen() tea.Cmd {
	switch m.screen {
	case screenMain, screenManageBookings:
		return m.fetchBookings()
	case screenFirstAvailable:
		return m.fetchSlots()
	case screenCalendar:
		return m.fetchCalendar()
	case screenGroupPicker:
		return m.fetchGroups()
	}
	return nil
}

// ── View ──────────────────────────────────────────────────────────────────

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
