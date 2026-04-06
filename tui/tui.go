package tui

import (
	"fmt"
	"laundrybot/aptus"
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
	headerStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15"))
)

var titleCaser = cases.Title(language.Swedish)

// ── Screens ───────────────────────────────────────────────────────

type screen int

const (
	screenMain screen = iota
	screenFirstAvailable
	screenManageBookings
	screenGroupPicker
	screenCalendar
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
	days []aptus.DaySlots
	err  error
}
type actionDoneMsg struct {
	msg string
	err error
}

// ── Model ─────────────────────────────────────────────────────────

type Model struct {
	client  *aptus.Client
	screen  screen
	cursor  int
	spinner spinner.Model
	loading bool
	message string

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

	// Confirmation
	confirming    bool
	confirmPrompt string
	confirmAction func() tea.Msg
}

func New(client *aptus.Client) Model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	return Model{
		client:  client,
		screen:  screenMain,
		spinner: s,
		loading: true,
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.spinner.Tick, m.doLogin)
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
			m.message = errorStyle.Render("Login failed: " + msg.err.Error())
		} else {
			m.message = successStyle.Render("Logged in!")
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
			m.message = ""
		}
		m.calRow = 0
		if m.calColTarget < 0 && len(m.days) > 0 {
			m.calCol = len(m.days) - 1
		} else if m.calColTarget >= 0 {
			m.calCol = m.calColTarget
		} else {
			m.calCol = 0
		}
		m.calColTarget = 0
		return m, nil
	case actionDoneMsg:
		m.loading = false
		if msg.err != nil {
			m.message = errorStyle.Render("Failed: " + msg.err.Error())
		} else {
			m.message = successStyle.Render(msg.msg)
		}
		return m, m.refreshCurrentScreen()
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

	// Calendar has its own navigation
	if m.screen == screenCalendar {
		return m.handleCalendarKey(key)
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
			m.cursor = 0
			m.message = ""
		}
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
			// Wrap to next week
			m.shiftWeek(7)
			m.calCol = 0
			m.loading = true
			return m, m.fetchCalendar()
		}
		return m, nil

	case "enter":
		return m.handleCalendarSelect()

	case "tab":
		if len(m.groups) > 0 {
			m.calGroupIdx = (m.calGroupIdx + 1) % len(m.groups)
			m.loading = true
			return m, m.fetchCalendar()
		}

	case "shift+tab":
		if len(m.groups) > 0 {
			m.calGroupIdx = (m.calGroupIdx - 1 + len(m.groups)) % len(m.groups)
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
	if iv.Status != "free" {
		return m, nil
	}

	re := regexp.MustCompile(`passNo=(\d+)&passDate=([\d-]+)&bookingGroupId=(\d+)`)
	match := re.FindStringSubmatch(iv.BookURL)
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
		return 3
	case screenFirstAvailable:
		return len(m.slots)
	case screenManageBookings:
		return len(m.activeBookings())
	case screenGroupPicker:
		return len(m.groups)
	}
	return 0
}

func (m Model) handleSelect() (tea.Model, tea.Cmd) {
	switch m.screen {
	case screenMain:
		switch m.cursor {
		case 0:
			m.screen = screenFirstAvailable
			m.cursor = 0
			m.loading = true
			return m, m.fetchSlots()
		case 1:
			m.screen = screenGroupPicker
			m.cursor = 0
			m.loading = true
			return m, m.fetchGroups()
		case 2:
			m.screen = screenManageBookings
			m.cursor = 0
			m.loading = true
			return m, m.fetchBookings()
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
		return calendarFetchedMsg{days: d, err: err}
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

	if m.confirming {
		b.WriteString("  🧺🤖: " + m.confirmPrompt + " ")
		b.WriteString(dimStyle.Render("[y/n]"))
		b.WriteString("\n")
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
	}

	if m.message != "" {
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
	b.WriteString("  🧺🤖: What would you like to do?\n\n")
	items := []string{
		"See available slots",
		"Browse calendar",
		"Manage bookings",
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
	b.WriteString("  🧺🤖: " + headerStyle.Render("Available Slots") + "\n\n")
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
	b.WriteString("  🧺🤖: " + headerStyle.Render("Your Bookings") + "\n\n")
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
	b.WriteString("  🧺🤖: " + headerStyle.Render("Select Laundry Room") + "\n\n")
	for i, g := range m.groups {
		if i == m.cursor {
			b.WriteString(selectedStyle.Render("> "+g.Name) + "\n")
		} else {
			b.WriteString("  " + g.Name + "\n")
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
				if isCursor {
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
		return "↑/↓/←/→ navigate · enter book · tab room · r refresh · esc back"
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

func formatMonthYear(t time.Time) string {
	return fmt.Sprintf("%s %d", monthNamesSv[t.Month()-1], t.Year())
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
