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
	"github.com/iboqvist/laundrybot/internal/ical"
	"github.com/iboqvist/laundrybot/internal/schedule"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ── Styles ────────────────────────────────────────────────────────────────

var (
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
	pollEvery      = 30 * time.Second

	// mainMenuPreviewLimit caps how many bookings are listed inline on the
	// main menu. The full list lives on the manage screen.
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
	screenSchedSettings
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
type pollTickMsg struct{}
type scheduleCheckDoneMsg struct {
	bookedDescs []string
	err         error
}
type calendarPushDoneMsg struct{ err error }

// ── Model ─────────────────────────────────────────────────────────────────

type Model struct {
	client *aptus.Client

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

	// Auto-booking schedule. schedDraft is the working copy edited on the
	// settings screen; it's applied to schedule (and disk) on exit, so the
	// poll ticker never books against a half-edited config.
	schedule     schedule.Config
	schedDraft   schedule.Config
	schedulePath string

	// iCal export; empty disables it. calendarName is the Calendar.app
	// calendar mirrored via AppleScript push (empty disables; macOS only).
	// calendarPushed tracks whether the initial push has happened, so a
	// freshly configured calendar gets populated even when the .ics file is
	// already up to date.
	icsPath        string
	calendarName   string
	calendarPushed bool

	// Window
	windowH int

	// Confirmation
	confirming    bool
	confirmPrompt string
	confirmAction func() tea.Msg
}

// New constructs a model. schedulePath holds the auto-booking preferences;
// icsPath is where the iCal export is written ("" disables it); calendarName
// is the Calendar.app calendar to push bookings into ("" disables it).
func New(client *aptus.Client, schedulePath, icsPath, calendarName string) Model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	m := Model{
		client:       client,
		schedulePath: schedulePath,
		icsPath:      icsPath,
		calendarName: calendarName,
		screen:       screenMain,
		spinner:      s,
		loading:      true,
	}
	cfg, err := schedule.Load(schedulePath)
	m.schedule = cfg
	if err != nil {
		m.message = errorStyle.Render("Schedule config ignored: " + err.Error())
	}
	return m
}

func (m Model) Init() tea.Cmd {
	// The poll ticker runs for the whole session (it no-ops while auto-book
	// is off) — a single perpetual loop can't stack duplicates when the
	// feature is toggled at runtime.
	cmds := []tea.Cmd{m.spinner.Tick, m.doLogin, pollTicker()}
	if m.schedule.Enabled {
		// Run a top-up pass right away so a used-up booking is replaced as
		// soon as the app opens, not 30s later.
		cmds = append(cmds, m.checkSchedule())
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

func pollTicker() tea.Cmd {
	return tea.Tick(pollEvery, func(time.Time) tea.Msg {
		return pollTickMsg{}
	})
}

func (m Model) checkSchedule() tea.Cmd {
	cfg := m.schedule
	client := m.client
	return func() tea.Msg {
		booked, err := schedule.RunPass(context.Background(), client, cfg, time.Now())
		descs := make([]string, len(booked))
		for i, b := range booked {
			descs[i] = b.Desc()
		}
		return scheduleCheckDoneMsg{bookedDescs: descs, err: err}
	}
}

// exportIcs rewrites the iCal file from the given bookings and returns a
// command that pushes them into Calendar.app when configured — on the first
// export of the session, and after that only when the bookings changed.
// Write failures are non-fatal: the export is a convenience mirror.
func (m *Model) exportIcs(bookings []aptus.Booking) tea.Cmd {
	if m.icsPath == "" {
		return nil
	}
	changed, err := ical.Write(m.icsPath, bookings, time.Now())
	if err != nil || m.calendarName == "" || (!changed && m.calendarPushed) {
		return nil
	}
	m.calendarPushed = true
	name := m.calendarName
	snapshot := append([]aptus.Booking(nil), bookings...)
	return func() tea.Msg {
		return calendarPushDoneMsg{err: ical.Push(context.Background(), name, snapshot, time.Now())}
	}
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

// scheduleSummaryItem renders the main-menu line for the auto-book toggle.
func (m Model) scheduleSummaryItem() string {
	if m.schedule.Enabled {
		return "Auto-book: " + successStyle.Render("ON") + dimStyle.Render(" — "+m.schedule.Summary())
	}
	return "Auto-book: " + dimStyle.Render("OFF")
}
