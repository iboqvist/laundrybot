package tui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/state"
)

func settingsModel(t *testing.T) (Model, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "schedule.json")
	seed := schedule.Default() // targetBookings 1, spacingDays 3, disabled
	seed.Groups = []string{"Grupp 2"}
	if err := schedule.Save(path, seed); err != nil {
		t.Fatal(err)
	}
	m := New(nil, &state.File{SchedulePath: path, WatchesPath: filepath.Join(t.TempDir(), "watches.json")}, "", "")
	m.loading = false
	m.groups = []aptus.BookingGroup{
		{ID: 2, Name: "Tvättstuga 2 - Grupp 2"},
		{ID: 3, Name: "Tvättstuga 2 - Grupp 3"},
	}
	return m, path
}

// step feeds one settings-screen key and returns the updated model.
func step(t *testing.T, m Model, key string) Model {
	t.Helper()
	res, cmd := m.handleSchedSettingsKey(key)
	return settle(t, res.(Model), cmd)
}

// settle runs cmd and feeds resulting messages back through Update until no
// further commands are produced, so async store saves complete.
func settle(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for cmd != nil {
		msg := cmd()
		if msg == nil {
			return m
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				m = settle(t, m, c)
			}
			return m
		}
		res, next := m.Update(msg)
		m = res.(Model)
		cmd = next
	}
	return m
}

func TestSettingsAdjustSpacingAndSave(t *testing.T) {
	m, path := settingsModel(t)

	// Enter on the main menu's auto-book row (3 nav items, then watches).
	m.cursor = 4
	res, _ := m.handleMainSelect()
	m = res.(Model)
	if m.screen != screenSchedSettings {
		t.Fatalf("expected settings screen, got %v", m.screen)
	}

	// Row 2 is "Days between bookings"; dial 3 → 2.
	m.cursor = 2
	m = step(t, m, "left")
	if m.schedDraft.SpacingDays != 2 {
		t.Fatalf("SpacingDays = %d, want 2", m.schedDraft.SpacingDays)
	}
	// Draft edits must not touch the live config until saved.
	if m.schedule.SpacingDays != 3 {
		t.Fatalf("live config changed mid-edit: %d", m.schedule.SpacingDays)
	}

	m = step(t, m, "esc")
	if m.screen != screenMain || m.schedule.SpacingDays != 2 {
		t.Fatalf("esc should save and return to main, got screen=%v spacing=%d", m.screen, m.schedule.SpacingDays)
	}
	persisted, err := schedule.Load(path)
	if err != nil || persisted.SpacingDays != 2 {
		t.Fatalf("persisted spacing = %d (%v), want 2", persisted.SpacingDays, err)
	}
}

func TestSettingsGroupToggleGuardsEmptySelection(t *testing.T) {
	m, _ := settingsModel(t)
	m.schedDraft = m.schedule.Clone()
	m.screen = screenSchedSettings

	rows := m.schedRows()
	groupRow := -1
	for i, r := range rows {
		if r.kind == schedRowGroup && r.group.ID == 2 {
			groupRow = i
		}
	}
	if groupRow < 0 {
		t.Fatal("no row for group 2")
	}

	// Group 2 is the only selected room; unchecking it must be refused.
	m.cursor = groupRow
	m = step(t, m, "enter")
	if got := m.schedDraft.MatchGroups(m.groups); len(got) != 1 || got[0].ID != 2 {
		t.Fatalf("last room must stay selected, got %+v", got)
	}

	// Selecting group 3 as well normalizes to "all rooms" (empty filters).
	m.cursor = groupRow + 1
	m = step(t, m, "enter")
	if len(m.schedDraft.Groups) != 0 || len(m.schedDraft.Rooms) != 0 {
		t.Fatalf("selecting every room should clear filters, got %+v", m.schedDraft)
	}
}

func TestSettingsViewRenders(t *testing.T) {
	m, _ := settingsModel(t)
	m.schedDraft = m.schedule.Clone()
	m.screen = screenSchedSettings

	out := m.View()
	for _, want := range []string{
		"Auto-book settings",
		"Days between bookings",
		"[x] Tvättstuga 2 - Grupp 2",
		"[ ] Tvättstuga 2 - Grupp 3",
		"Mån",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("settings view missing %q:\n%s", want, out)
		}
	}
}
