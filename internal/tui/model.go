// Package tui implements the interactive booking interface.
//
// It's split across three files: this one defines the model (state, styles,
// messages, and the tea.Cmd factories that fire HTTP requests); update.go
// implements the bubbletea Update loop and key handlers; view.go renders.
package tui

import (
	"context"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/watch"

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

// ── Commands ──────────────────────────────────────────────────────────────

func (m Model) doLogin() tea.Msg {
	return loginDoneMsg{err: m.client.Login(context.Background())}
}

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
