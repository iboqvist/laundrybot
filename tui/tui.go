package tui

import (
	"encoding/json"
	"fmt"
	"laundrybot/aptus"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// ── Styles ────────────────────────────────────────────────────────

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

var titleCaser = cases.Title(language.Swedish)
var bookURLRe = regexp.MustCompile(`passNo=(\d+)&passDate=([\d-]+)&bookingGroupId=(\d+)`)

const WatchesFile = "watches.json"

// ── Screens ───────────────────────────────────────────────────────

type screen int

const (
	screenMain screen = iota
	screenFirstAvailable
	screenManageBookings
	screenGroupPicker
	screenCalendar
	screenWatches
)

// ── Messages ──────────────────────────────────────────────────────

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
	remaining   []Watch
	expired     int
}

// Watch represents a slot being monitored for availability.
type Watch struct {
	GroupID    int
	GroupName  string
	PassDate  string    // week reference for API call
	DayIdx    int       // column in calendar
	TimeIdx   int       // row in calendar
	TargetDate time.Time // actual date of the slot
	TimeSlot  string    // e.g. "07:00 - 10:00"
	Desc      string    // human-readable description
}

// ── Model ─────────────────────────────────────────────────────────

type Model struct {
	client   *aptus.Client
	screen   screen
	cursor   int
	spinner  spinner.Model
	loading  bool
	message  string
	LoginErr error // exported so main can check it

	// Data
	bookings []aptus.Booking
	slots    []aptus.AvailableSlot
	groups   []aptus.BookingGroup
	days     []aptus.DaySlots

	// Calendar state
	calGroupIdx  int
	calPassDate  string
	calRow       int // row in the grid (time slot index)
	calCol       int // column in the grid (day index)
	calColTarget int // desired column after fetch (-1 = last column, >= 0 = exact)
	calRowTarget int // desired row after fetch (-1 = keep unset, >= 0 = exact)
	calBookings  []aptus.Booking // user's bookings across all rooms

	// Watches
	watches    []Watch
	watchesFile string

	// Confirmation
	confirming    bool
	confirmPrompt string
	confirmAction func() tea.Msg
}

func New(client *aptus.Client) Model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	m := Model{
		client:      client,
		screen:      screenMain,
		spinner:     s,
		loading:     true,
		watchesFile: WatchesFile,
	}
	m.watches = LoadWatches(m.watchesFile)
	return m
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.spinner.Tick, m.doLogin}
	if len(m.watches) > 0 {
		cmds = append(cmds, m.watchTicker())
	}
	return tea.Batch(cmds...)
}

func (m *Model) doLogin() tea.Msg {
	err := m.client.Login()
	return loginDoneMsg{err: err}
}

// ── Update ────────────────────────────────────────────────────────

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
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
		return m, nil
	case bookingsFetchedMsg:
		m.loading = false
		if msg.err != nil {
			m.message = errorStyle.Render("Error: " + msg.err.Error())
		} else {
			m.bookings = msg.bookings
			m.message = ""
		}
		m.cursor = 0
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
		if m.calRowTarget >= 0 {
			m.calRow = m.calRowTarget
		} else {
			m.calRow = 0
		}
		if m.calColTarget < 0 && len(m.days) > 0 {
			m.calCol = len(m.days) - 1
		} else if m.calColTarget >= 0 {
			m.calCol = m.calColTarget
		} else {
			m.calCol = 0
		}
		m.calColTarget = 0
		m.calRowTarget = -1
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
			SaveWatches(m.watchesFile, m.watches)
		}
		if len(msg.bookedDescs) > 0 {
			m.message = successStyle.Render("\a🎉 Auto-booked: " + strings.Join(msg.bookedDescs, ", "))
		}
		if msg.expired > 0 && len(msg.bookedDescs) == 0 {
			m.message = dimStyle.Render(fmt.Sprintf("%d expired watch(es) removed", msg.expired))
		}
		if len(m.watches) > 0 {
			return m, m.watchTicker()
		}
		return m, nil
	}
	return m, nil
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

	// Calendar and watches have their own navigation
	if m.screen == screenCalendar {
		return m.handleCalendarKey(key)
	}
	if m.screen == screenWatches {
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
		} else {
			// Wrap to previous week, land on last column
			m.shiftWeek(-7)
			m.calColTarget = -1
			m.loading = true
			return m, m.fetchCalendar()
		}
		return m, nil

	case "right", "l":
		if m.calCol < numCols-1 {
			m.calCol++
		} else {
			// Wrap to next week, land on first column
			m.shiftWeek(7)
			m.calColTarget = 0
			m.loading = true
			return m, m.fetchCalendar()
		}
		return m, nil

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
	if iv.Status == "free" || iv.Status == "booked" {
		// "free" can be booked directly; "booked" means it's yours — no need to watch
		m.message = dimStyle.Render("This slot is already available or yours.")
		return m, nil
	}

	groupID := 0
	groupName := ""
	if m.calGroupIdx < len(m.groups) {
		groupID = m.groups[m.calGroupIdx].ID
		groupName = m.groups[m.calGroupIdx].Name
	}

	targetDate := m.calCellDate(m.calCol)
	day := m.days[m.calCol]
	desc := fmt.Sprintf("%s %s %s — %s",
		titleCase(day.Weekday), day.DayNum, iv.TimeSlot, groupName)

	// Check if already watched
	for _, w := range m.watches {
		if w.GroupID == groupID && w.TargetDate.Equal(targetDate) && w.TimeSlot == iv.TimeSlot {
			m.message = dimStyle.Render("Already watching this slot.")
			return m, nil
		}
	}

	passDate := m.calPassDate
	if passDate == "" {
		passDate = time.Now().Format("2006-01-02")
	}

	w := Watch{
		GroupID:    groupID,
		GroupName:  groupName,
		PassDate:   passDate,
		DayIdx:     m.calCol,
		TimeIdx:    m.calRow,
		TargetDate: targetDate,
		TimeSlot:   iv.TimeSlot,
		Desc:       desc,
	}
	m.watches = append(m.watches, w)
	sortWatches(m.watches)
	m.message = ""
	SaveWatches(m.watchesFile, m.watches)

	// Start ticker if this is the first watch
	if len(m.watches) == 1 {
		return m, m.watchTicker()
	}
	return m, nil
}

func (m Model) handleWatchesKey(key string) (tea.Model, tea.Cmd) {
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
		if m.cursor > 0 {
			m.cursor--
		}
		return m, nil

	case "down", "j":
		m.cursor++
		m.clampCursor()
		return m, nil

	case "enter", "d", "backspace":
		if m.cursor < len(m.watches) {
			removed := m.watches[m.cursor]
			m.watches = append(m.watches[:m.cursor], m.watches[m.cursor+1:]...)
			m.message = dimStyle.Render("Removed watch: " + removed.Desc)
			SaveWatches(m.watchesFile, m.watches)
			m.clampCursor()
		}
		return m, nil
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
	if iv.Status != "free" {
		return m, nil
	}

	match := bookURLRe.FindStringSubmatch(iv.BookURL)
	if len(match) <= 3 {
		return m, nil
	}

	passNo, _ := strconv.Atoi(match[1])
	passDate := match[2]
	groupID, _ := strconv.Atoi(match[3])
	day := m.days[m.calCol]
	desc := fmt.Sprintf("%s %s %s", day.Weekday, day.DayNum, iv.TimeSlot)
	m.confirming = true
	m.confirmPrompt = fmt.Sprintf("Book %s?", desc)
	m.confirmAction = func() tea.Msg {
		err := m.client.BookSlot(passNo, passDate, groupID)
		return actionDoneMsg{msg: "✓ Booked " + desc, err: err}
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
		return 4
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
		case 3:
			m.screen = screenWatches
			m.cursor = 0
			m.message = ""
			return m, nil
		}

	case screenFirstAvailable:
		if m.cursor < len(m.slots) {
			s := m.slots[m.cursor]
			desc := fmt.Sprintf("%s %s @ %s", titleCase(s.DateStr), s.TimeSlot, s.Group)
			m.confirming = true
			m.confirmPrompt = fmt.Sprintf("Book %s?", desc)
			m.confirmAction = func() tea.Msg {
				err := m.client.BookFirstAvailable(s.PassNo, s.PassDate, s.BookingGroupID)
				return actionDoneMsg{msg: "✓ Booked " + desc, err: err}
			}
		}

	case screenManageBookings:
		active := m.activeBookings()
		if m.cursor < len(active) {
			b := active[m.cursor]
			desc := fmt.Sprintf("%s %s @ %s", titleCase(b.DateStr), b.TimeSlot, b.Group)
			m.confirming = true
			m.confirmPrompt = fmt.Sprintf("Cancel %s?", desc)
			m.confirmAction = func() tea.Msg {
				err := m.client.Unbook(b.BookingID)
				return actionDoneMsg{msg: "✓ Cancelled " + desc, err: err}
			}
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

func (m Model) activeBookings() []aptus.Booking {
	var active []aptus.Booking
	for _, b := range m.bookings {
		if !b.IsHistory {
			active = append(active, b)
		}
	}
	return active
}

// ── Commands ──────────────────────────────────────────────────────

func (m Model) fetchBookings() tea.Cmd {
	return func() tea.Msg {
		b, err := m.client.GetMyBookings()
		return bookingsFetchedMsg{bookings: b, err: err}
	}
}

func (m Model) fetchSlots() tea.Cmd {
	return func() tea.Msg {
		s, err := m.client.GetFirstAvailable(15)
		return slotsFetchedMsg{slots: s, err: err}
	}
}

func (m Model) fetchGroups() tea.Cmd {
	return func() tea.Msg {
		g, err := m.client.GetBookingGroups()
		return groupsFetchedMsg{groups: g, err: err}
	}
}

func (m Model) fetchCalendar() tea.Cmd {
	groupID := 0
	if m.calGroupIdx < len(m.groups) {
		groupID = m.groups[m.calGroupIdx].ID
	}
	passDate := m.calPassDate
	return func() tea.Msg {
		d, err := m.client.GetWeekCalendar(groupID, passDate)
		if err != nil {
			return calendarFetchedMsg{err: err}
		}
		b, _ := m.client.GetMyBookings()
		return calendarFetchedMsg{days: d, bookings: b}
	}
}

func (m *Model) shiftWeek(days int) {
	var d time.Time
	if m.calPassDate != "" {
		d, _ = time.Parse("2006-01-02", m.calPassDate)
	} else {
		d = time.Now()
	}
	d = d.AddDate(0, 0, days)
	m.calPassDate = d.Format("2006-01-02")
}

func (m Model) watchTicker() tea.Cmd {
	return tea.Tick(30*time.Second, func(time.Time) tea.Msg {
		return watchTickMsg{}
	})
}

func (m Model) checkWatches() tea.Cmd {
	watches := make([]Watch, len(m.watches))
	copy(watches, m.watches)
	client := m.client

	return func() tea.Msg {
		var booked []string
		var remaining []Watch
		expired := 0
		now := time.Now()

		// Cache calendar fetches by group+week to avoid redundant HTTP calls
		type calKey struct {
			groupID  int
			passDate string
		}
		calCache := map[calKey][]aptus.DaySlots{}

		for _, w := range watches {
			if WatchExpired(w, now) {
				expired++
				continue
			}

			key := calKey{w.GroupID, w.PassDate}
			days, ok := calCache[key]
			if !ok {
				var err error
				days, err = client.GetWeekCalendar(w.GroupID, w.PassDate)
				if err != nil {
					remaining = append(remaining, w)
					continue
				}
				calCache[key] = days
			}

			if w.DayIdx >= len(days) || w.TimeIdx >= len(days[w.DayIdx].Intervals) {
				remaining = append(remaining, w)
				continue
			}

			iv := days[w.DayIdx].Intervals[w.TimeIdx]
			if iv.Status == "free" && iv.BookURL != "" {
				if match := bookURLRe.FindStringSubmatch(iv.BookURL); len(match) > 3 {
					passNo, _ := strconv.Atoi(match[1])
					passDate := match[2]
					groupID, _ := strconv.Atoi(match[3])
					if err := client.BookSlot(passNo, passDate, groupID); err == nil {
						booked = append(booked, w.Desc)
						// Invalidate cache since booking changes availability
						delete(calCache, key)
						continue
					}
				}
			}
			remaining = append(remaining, w)
		}

		return watchCheckDoneMsg{bookedDescs: booked, remaining: remaining, expired: expired}
	}
}

// calCellDate computes the actual date for a calendar column.
// Returns midnight UTC for consistent comparison via Equal().
func (m Model) calCellDate(col int) time.Time {
	var ref time.Time
	if m.calPassDate != "" {
		ref, _ = time.Parse("2006-01-02", m.calPassDate)
	} else {
		ref = time.Now()
	}
	// Find Monday of the reference week
	wd := ref.Weekday()
	if wd == time.Sunday {
		ref = ref.AddDate(0, 0, -6)
	} else {
		ref = ref.AddDate(0, 0, -int(wd-time.Monday))
	}
	d := ref.AddDate(0, 0, col)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
}

func (m Model) refreshCurrentScreen() tea.Cmd {
	switch m.screen {
	case screenFirstAvailable:
		return m.fetchSlots()
	case screenManageBookings:
		return m.fetchBookings()
	case screenCalendar:
		return m.fetchCalendar()
	case screenGroupPicker:
		return m.fetchGroups()
	}
	return nil
}

// ── View ──────────────────────────────────────────────────────────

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

	if m.confirming {
		b.WriteString("\n  🧺🤖: " + m.confirmPrompt + " " + dimStyle.Render("[y/n]") + "\n")
	} else if m.message != "" {
		b.WriteString("\n  " + m.message + "\n")
	}

	b.WriteString("\n")
	footer := m.footerHints()
	if footer != "" {
		b.WriteString(dimStyle.Render("  " + footer))
		b.WriteString("\n")
	}

	return b.String()
}

func (m Model) viewMain(b *strings.Builder) {
	b.WriteString("  🧺🤖: " + headerStyle.Render("What would you like to do?") + "\n\n")
	watchLabel := "Manage watches"
	if n := len(m.watches); n > 0 {
		watchLabel = fmt.Sprintf("Manage watches (%d active)", n)
	}
	items := []string{
		"Browse calendar",
		"View available slots",
		"Manage bookings",
		watchLabel,
	}
	for i, item := range items {
		if i == m.cursor {
			b.WriteString(selectedStyle.Render("> "+item) + "\n")
		} else {
			b.WriteString("  " + item + "\n")
		}
	}
}

func (m Model) viewFirstAvailable(b *strings.Builder) {
	b.WriteString("  🧺🤖: " + headerStyle.Render("Here are the available slots.") + "\n\n")
	if len(m.slots) == 0 {
		b.WriteString("  No available slots.\n")
		return
	}
	for i, s := range m.slots {
		line := fmt.Sprintf("%-12s %-14s %-10s %s", titleCase(s.DateStr), s.TimeSlot, s.Group, s.Location)
		if i == m.cursor {
			b.WriteString(selectedStyle.Render("> "+line) + "\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
}

func (m Model) viewManageBookings(b *strings.Builder) {
	b.WriteString("  🧺🤖: " + headerStyle.Render("Here are your bookings.") + "\n\n")
	active := m.activeBookings()
	if len(active) == 0 {
		b.WriteString("  No active bookings.\n")
		return
	}
	for i, bk := range active {
		line := fmt.Sprintf("%-12s %-14s %-10s %s", titleCase(bk.DateStr), bk.TimeSlot, bk.Group, bk.Location)
		if i == m.cursor {
			b.WriteString(selectedStyle.Render("> "+line) + "\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
}

func (m Model) viewGroupPicker(b *strings.Builder) {
	b.WriteString("  🧺🤖: " + headerStyle.Render("Select a laundry room.") + "\n\n")
	for i, g := range m.groups {
		if i == m.cursor {
			b.WriteString(selectedStyle.Render("> "+g.Name) + "\n")
		} else {
			b.WriteString("  " + g.Name + "\n")
		}
	}
}

func (m Model) viewWatches(b *strings.Builder) {
	b.WriteString("  🧺🤖: " + headerStyle.Render("Here are your active watches.") + "\n\n")
	if len(m.watches) == 0 {
		b.WriteString("  No active watches.\n")
		b.WriteString("  " + dimStyle.Render("Browse the calendar and press w on a slot to watch it.") + "\n")
		return
	}
	for i, w := range m.watches {
		line := fmt.Sprintf("%-12s %-14s %s", FormatDateSv(w.TargetDate), w.TimeSlot, w.GroupName)
		if i == m.cursor {
			b.WriteString(selectedStyle.Render("> "+line) + "\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
}

func (m Model) viewCalendar(b *strings.Builder) {
	groupName := ""
	if m.calGroupIdx < len(m.groups) {
		groupName = m.groups[m.calGroupIdx].Name
	}
	b.WriteString("  " + headerStyle.Render(groupName) + "\n")

	// Month/year subtitle
	var ref time.Time
	if m.calPassDate != "" {
		ref, _ = time.Parse("2006-01-02", m.calPassDate)
	} else {
		ref = time.Now()
	}
	b.WriteString("  " + dimStyle.Render(formatMonthYear(ref)) + "\n\n")

	if len(m.days) == 0 {
		b.WriteString("  No data.\n")
		return
	}

	colWidth := 14
	timeWidth := 16

	// Day headers
	row := fmt.Sprintf("  %-*s", timeWidth, "")
	for _, d := range m.days {
		header := fmt.Sprintf("%s %s", titleCase(d.Weekday[:3]), d.DayNum)
		row += fmt.Sprintf("%-*s", colWidth, header)
	}
	b.WriteString(headerStyle.Render(row) + "\n")

	// Slot rows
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

			isCursor := m.calRow == si && m.calCol == ci
			watched := m.isWatched(ci, si)
			otherRoom := false
			var cell string

			switch iv.Status {
			case "free":
				if isCursor {
					cell = selectedStyle.Render("> free")
				} else {
					cell = freeStyle.Render("● free")
				}
			case "booked":
				if isCursor {
					cell = selectedStyle.Render("> yours")
				} else {
					cell = bookedStyle.Render("■ yours")
				}
			default:
				otherRoom = m.hasOtherRoomBooking(ci, si)
				if watched {
					if isCursor {
						cell = selectedStyle.Render("> watch")
					} else {
						cell = titleStyle.Render("◎ watch")
					}
				} else if otherRoom {
					if isCursor {
						cell = selectedStyle.Render("> other")
					} else {
						cell = otherStyle.Render("▪ other")
					}
				} else if isCursor {
					cell = selectedStyle.Render("> —")
				} else {
					cell = dimStyle.Render("—")
				}
			}

			// Pad to column width (accounting for visible length vs styled length)
			visible := visibleLen(cell)
			pad := colWidth - visible
			if pad < 0 {
				pad = 0
			}
			cellRow += cell + strings.Repeat(" ", pad)
		}
		b.WriteString(fmt.Sprintf("  %-*s%s\n", timeWidth, timeLabel, cellRow))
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
		return "↑/↓/←/→ navigate · enter book · w watch · tab room · r refresh · esc back"
	case screenWatches:
		return "↑/↓ navigate · enter/d remove · esc back"
	}
	return ""
}

// ── Helpers ───────────────────────────────────────────────────────

// titleCase converts "MÅN 6 APR" to "Mån 6 Apr"
func titleCase(s string) string {
	return titleCaser.String(strings.ToLower(s))
}

var monthNamesSv = [...]string{
	"Januari", "Februari", "Mars", "April", "Maj", "Juni",
	"Juli", "Augusti", "September", "Oktober", "November", "December",
}

var dayNamesSv = [...]string{
	"Sön", "Mån", "Tis", "Ons", "Tor", "Fre", "Lör",
}

var monthNamesSvShort = [...]string{
	"Jan", "Feb", "Mar", "Apr", "Maj", "Jun",
	"Jul", "Aug", "Sep", "Okt", "Nov", "Dec",
}

func formatMonthYear(t time.Time) string {
	return fmt.Sprintf("%s %d", monthNamesSv[t.Month()-1], t.Year())
}

func FormatDateSv(t time.Time) string {
	return fmt.Sprintf("%s %d %s", dayNamesSv[t.Weekday()], t.Day(), monthNamesSvShort[t.Month()-1])
}

// normalizeTimeSlot strips spaces around the dash for consistent comparison.
func normalizeTimeSlot(ts string) string {
	return strings.ReplaceAll(strings.ReplaceAll(ts, " ", ""), "\u00a0", "")
}

// bookingDayNum extracts the day number from a DateStr like "MÅN 6 APR".
func bookingDayNum(dateStr string) string {
	parts := strings.Fields(dateStr)
	if len(parts) >= 2 {
		return parts[1]
	}
	return ""
}

// hasOtherRoomBooking checks if the user has a booking in a different room
// at the same day+time as the given calendar cell.
func (m Model) hasOtherRoomBooking(col, row int) bool {
	if col >= len(m.days) || row >= len(m.days[col].Intervals) {
		return false
	}
	dayNum := m.days[col].DayNum
	cellTime := normalizeTimeSlot(m.days[col].Intervals[row].TimeSlot)

	for _, b := range m.calBookings {
		if b.IsHistory {
			continue
		}
		if bookingDayNum(b.DateStr) == dayNum && normalizeTimeSlot(b.TimeSlot) == cellTime {
			return true
		}
	}
	return false
}

// isWatched checks if a calendar cell has an active watch.
func (m Model) isWatched(col, row int) bool {
	groupID := 0
	if m.calGroupIdx < len(m.groups) {
		groupID = m.groups[m.calGroupIdx].ID
	}
	cellDate := m.calCellDate(col)
	for _, w := range m.watches {
		if w.GroupID == groupID && w.TargetDate.Equal(cellDate) && col < len(m.days) && row < len(m.days[col].Intervals) {
			if w.TimeSlot == m.days[col].Intervals[row].TimeSlot {
				return true
			}
		}
	}
	return false
}

// watchExpired returns true if the slot's end time has passed.
func WatchExpired(w Watch, now time.Time) bool {
	parts := strings.Split(w.TimeSlot, "-")
	if len(parts) < 2 {
		return false
	}
	endStr := strings.TrimSpace(parts[1])
	endTime, err := time.Parse("15:04", endStr)
	if err != nil {
		return false
	}
	deadline := time.Date(w.TargetDate.Year(), w.TargetDate.Month(), w.TargetDate.Day(),
		endTime.Hour(), endTime.Minute(), 0, 0, time.Local)
	return now.After(deadline)
}

func sortWatches(watches []Watch) {
	sort.Slice(watches, func(i, j int) bool {
		if !watches[i].TargetDate.Equal(watches[j].TargetDate) {
			return watches[i].TargetDate.Before(watches[j].TargetDate)
		}
		return watches[i].TimeSlot < watches[j].TimeSlot
	})
}

func LoadWatches(path string) []Watch {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var watches []Watch
	if err := json.Unmarshal(data, &watches); err != nil {
		return nil
	}
	// Prune any that have already expired
	now := time.Now()
	var active []Watch
	for _, w := range watches {
		if !WatchExpired(w, now) {
			active = append(active, w)
		}
	}
	sortWatches(active)
	return active
}

func SaveWatches(path string, watches []Watch) {
	data, err := json.Marshal(watches)
	if err != nil {
		return
	}
	os.WriteFile(path, data, 0600)
}

// visibleLen returns the number of visible characters (strips ANSI).
func visibleLen(s string) int {
	n := 0
	inEsc := false
	for _, r := range s {
		if r == '\x1b' {
			inEsc = true
			continue
		}
		if inEsc {
			if unicode.IsLetter(r) {
				inEsc = false
			}
			continue
		}
		n++
	}
	return n
}
