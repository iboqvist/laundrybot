// Package tui implements the interactive booking interface.
//
// It's split across three files: this one defines the model (state, styles,
// messages, and the tea.Cmd factories that fire HTTP requests); update.go
// implements the bubbletea Update loop and key handlers; view.go renders.
package tui

import (
	"context"
	"strings"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/ical"
	"github.com/iboqvist/laundrybot/internal/notify"
	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/state"
	"github.com/iboqvist/laundrybot/internal/watch"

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
	watchStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("11"))
	headerStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "0", Dark: "15"})
	todayStyle    = lipgloss.NewStyle().Bold(true).Reverse(true)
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
	screenCalendar
	screenSchedSettings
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
type pollTickMsg struct{}
type scheduleCheckDoneMsg struct {
	bookedDescs []string
	err         error
}
type watchCheckDoneMsg struct {
	bookedDescs []string
	remaining   []watch.Watch
	expired     int
}
type calendarPushDoneMsg struct{ err error }
type notifyDoneMsg struct{ err error }

// watchesSavedMsg carries the authoritative watch list after an async store
// mutation (add/remove/prune).
type watchesSavedMsg struct {
	watches []watch.Watch
	err     error
}

// scheduleSavedMsg reports the result of an async schedule save.
type scheduleSavedMsg struct{ err error }

// ── Model ─────────────────────────────────────────────────────────────────

type Model struct {
	client aptus.API

	// store persists watches and the auto-book schedule. It is a file
	// store in direct-portal mode and the remote client in server mode.
	store state.Store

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
	calJumpToNow bool            // after fetch, put the cursor on today's current/next slot
	calBookings  []aptus.Booking // user's bookings across all rooms

	// Auto-booking schedule. schedDraft is the working copy edited on the
	// settings screen; it's applied to schedule (and disk) on exit, so the
	// poll ticker never books against a half-edited config.
	schedule   schedule.Config
	schedDraft schedule.Config

	// Watches are exact unavailable slots to monitor. They take priority over
	// the broader schedule so auto-booking cannot consume the last portal slot
	// while a targeted watch is outstanding.
	watches       []watch.Watch
	watchesOffset int

	// iCal export; empty disables it. calendarName is the Calendar.app
	// calendar mirrored via AppleScript push (empty disables; macOS only).
	// calendarPushed tracks whether the initial push has happened, so a
	// freshly configured calendar gets populated even when the .ics file is
	// already up to date.
	icsPath        string
	calendarName   string
	calendarPushed bool

	// notifier messages the user when a watched slot is booked; nil is
	// disabled.
	notifier notify.Notifier

	// Window
	windowH int

	// Confirmation
	confirming    bool
	confirmPrompt string
	confirmAction func() tea.Msg
}

// New constructs a model. store holds the auto-booking preferences and
// targeted slot watches (local files or a remote server), icsPath is where
// the iCal export is written ("" disables it), and calendarName is the
// Calendar.app calendar to push bookings into ("" disables it).
func New(client aptus.API, store state.Store, icsPath, calendarName string) Model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	m := Model{
		client:       client,
		store:        store,
		icsPath:      icsPath,
		calendarName: calendarName,
		screen:       screenMain,
		spinner:      s,
		loading:      true,
	}
	cfg, err := store.LoadSchedule(context.Background())
	m.schedule = cfg
	if err != nil {
		m.message = errorStyle.Render("Schedule config ignored: " + err.Error())
	}
	watches, watchErr := store.LoadWatches(context.Background())
	m.watches = watches
	if watchErr != nil {
		m.message = errorStyle.Render("Watch state ignored: " + watchErr.Error())
	}
	return m
}

// WithNotifier returns a copy of the model that sends a push message
// whenever a watched slot is booked.
func (m Model) WithNotifier(n notify.Notifier) Model {
	m.notifier = n
	return m
}

func (m Model) Init() tea.Cmd {
	// The poll ticker runs for the whole session (it no-ops while auto-book
	// is off) — a single perpetual loop can't stack duplicates when the
	// feature is toggled at runtime.
	cmds := []tea.Cmd{m.spinner.Tick, m.doLogin, pollTicker()}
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

// calCellDate computes the date represented by a calendar column. Aptus
// calendars start on Monday, and watches persist the result at local midnight.
func (m Model) calCellDate(col int) time.Time {
	ref := time.Now()
	if m.calPassDate != "" {
		ref, _ = time.ParseInLocation("2006-01-02", m.calPassDate, time.Local)
	}
	offset := int(time.Monday - ref.Weekday())
	if ref.Weekday() == time.Sunday {
		offset = -6
	}
	day := ref.AddDate(0, 0, offset+col)
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
}

// calTodayCol returns the column showing now's date, or -1 when the loaded
// week doesn't include it.
func (m Model) calTodayCol(now time.Time) int {
	y, mo, d := now.Date()
	for col := range m.days {
		cy, cmo, cd := m.calCellDate(col).Date()
		if cy == y && cmo == mo && cd == d {
			return col
		}
	}
	return -1
}

// calNowRow returns the row of the slot in col that is running at now, or
// the next one to start. Once the day's last slot has ended it returns the
// last row.
func (m Model) calNowRow(col int, now time.Time) int {
	if col < 0 || col >= len(m.days) {
		return 0
	}
	intervals := m.days[col].Intervals
	clock := now.Format("15:04")
	for i, iv := range intervals {
		_, end, ok := strings.Cut(normalizeWS(iv.TimeSlot), "-")
		if !ok {
			continue
		}
		// "HH:MM" compares correctly as a string; an end of 00:00 means
		// midnight, which is after any clock time of the same day.
		if end > clock || end == "00:00" || end == "24:00" {
			return i
		}
	}
	return max(len(intervals)-1, 0)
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

func (m Model) checkWatches() tea.Cmd {
	watches := append([]watch.Watch(nil), m.watches...)
	client := m.client
	return func() tea.Msg {
		result := watch.RunPass(context.Background(), client, watches, time.Now())
		descs := make([]string, len(result.Booked))
		for i, w := range result.Booked {
			descs[i] = w.Desc()
		}
		return watchCheckDoneMsg{
			bookedDescs: descs,
			remaining:   result.Remaining,
			expired:     result.Expired,
		}
	}
}

// notifyBooked messages the user about freshly booked watched slots. It
// returns nil when no notifier is configured.
func (m Model) notifyBooked(descs []string) tea.Cmd {
	if m.notifier == nil || !m.notifier.Enabled() {
		return nil
	}
	n := m.notifier
	text := "Watched slot booked: " + strings.Join(descs, ", ")
	return func() tea.Msg {
		return notifyDoneMsg{err: n.Send(context.Background(), text)}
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
