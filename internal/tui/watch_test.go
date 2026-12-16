package tui

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/notify"
	"github.com/iboqvist/laundrybot/internal/state"
	"github.com/iboqvist/laundrybot/internal/watch"
)

func TestCalendarWatchTogglePersistsAndRenders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watches.json")
	m := Model{
		store:       &state.File{WatchesPath: path},
		calPassDate: "2099-01-05",
		groups:      []aptus.BookingGroup{{ID: 10, Name: "Laundry room 1"}},
		days: []aptus.DaySlots{{
			DayNum: "5",
			Intervals: []aptus.Interval{{
				TimeSlot: "07:00\u00a0-\u00a010:00",
				Status:   aptus.StatusUnavailable,
			}},
		}},
	}

	result, cmd := m.handleCalendarWatch()
	m = settle(t, result.(Model), cmd)
	if len(m.watches) != 1 {
		t.Fatalf("watch count = %d, want 1", len(m.watches))
	}
	persisted, err := watch.Load(path)
	if err != nil || len(persisted) != 1 {
		t.Fatalf("persisted watches = %+v, err = %v", persisted, err)
	}
	if got := m.renderCell(m.days[0].Intervals[0], 0, 0); !strings.Contains(got, "watch") {
		t.Fatalf("watched calendar cell rendered as %q", got)
	}

	result, cmd = m.handleCalendarWatch()
	m = settle(t, result.(Model), cmd)
	if len(m.watches) != 0 {
		t.Fatalf("second toggle left %d watches, want 0", len(m.watches))
	}
}

func TestCalendarWatchRejectsFreeSlot(t *testing.T) {
	m := Model{
		groups: []aptus.BookingGroup{{ID: 10, Name: "Laundry room 1"}},
		days: []aptus.DaySlots{{Intervals: []aptus.Interval{{
			TimeSlot: "07:00 - 10:00",
			Status:   aptus.StatusFree,
		}}}},
	}
	result, _ := m.handleCalendarWatch()
	got := result.(Model)
	if len(got.watches) != 0 || !strings.Contains(got.message, "already available") {
		t.Fatalf("free slot watch result = %+v", got)
	}
}

func TestNotifyBookedSendsTelegramMessage(t *testing.T) {
	var gotText string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotText = r.FormValue("text")
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	if cmd := (Model{}).notifyBooked([]string{"x"}); cmd != nil {
		t.Fatal("unconfigured notifier produced a command")
	}

	m := Model{}.WithNotifier(notify.Telegram{Token: "t", ChatID: "c", BaseURL: srv.URL})
	cmd := m.notifyBooked([]string{"Mån 5 Jan 07:00-10:00 — Laundry room 1"})
	if cmd == nil {
		t.Fatal("configured notifier produced no command")
	}
	if msg, ok := cmd().(notifyDoneMsg); !ok || msg.err != nil {
		t.Fatalf("notify result = %+v", msg)
	}
	if gotText != "Watched slot booked: Mån 5 Jan 07:00-10:00 — Laundry room 1" {
		t.Fatalf("text = %q", gotText)
	}
}
