package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/notify"
	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/state"
	"github.com/iboqvist/laundrybot/internal/watch"
)

func TestLoadEnvFile(t *testing.T) {
	t.Setenv("APTUS_USERNAME", "")

	path := filepath.Join(t.TempDir(), "config.env")
	contents := []byte("# comment\nAPTUS_USERNAME=from-file\nexport APTUS_BASE_URL=https://example.test\n")
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}

	loadEnvFile(path)
	if got := os.Getenv("APTUS_USERNAME"); got != "from-file" {
		t.Fatalf("APTUS_USERNAME = %q, want from-file", got)
	}
	if got := os.Getenv("APTUS_BASE_URL"); got != "https://example.test" {
		t.Fatalf("APTUS_BASE_URL = %q, want https://example.test", got)
	}
}

func TestLoadEnvFileDoesNotOverwrite(t *testing.T) {
	t.Setenv("APTUS_USERNAME", "from-env")
	path := filepath.Join(t.TempDir(), "config.env")
	if err := os.WriteFile(path, []byte("APTUS_USERNAME=from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	loadEnvFile(path)
	if got := os.Getenv("APTUS_USERNAME"); got != "from-env" {
		t.Fatalf("APTUS_USERNAME = %q, want from-env (preserved)", got)
	}
}

func TestLoadEnvFileMissing(t *testing.T) {
	// Should not panic or error.
	loadEnvFile(filepath.Join(t.TempDir(), "does-not-exist"))
}

func TestEnvOr(t *testing.T) {
	t.Setenv("LAUNDRYBOT_TEST_KEY", "val")
	if got := envOr("LAUNDRYBOT_TEST_KEY", "fallback"); got != "val" {
		t.Fatalf("envOr() = %q, want val", got)
	}
	os.Unsetenv("LAUNDRYBOT_TEST_KEY")
	if got := envOr("LAUNDRYBOT_TEST_KEY", "fallback"); got != "fallback" {
		t.Fatalf("envOr() = %q, want fallback", got)
	}
}

func TestSaveEnvFileRoundtrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.env")

	if err := saveEnvFile(path, "https://x", "user", "pass"); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows reports POSIX-style perms as 0666 regardless of what we set;
	// the chmod in saveEnvFile is a no-op there. Skip on Windows.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("file perms %o, want 0600", perm)
		}
	}

	t.Setenv("APTUS_USERNAME", "")
	t.Setenv("APTUS_PASSWORD", "")
	t.Setenv("APTUS_BASE_URL", "")
	loadEnvFile(path)

	if got := os.Getenv("APTUS_USERNAME"); got != "user" {
		t.Fatalf("APTUS_USERNAME = %q", got)
	}
	if got := os.Getenv("APTUS_PASSWORD"); got != "pass" {
		t.Fatalf("APTUS_PASSWORD = %q", got)
	}
}

func TestSaveEnvFilePreservesExtraKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.env")
	initial := "# my config\nLAUNDRYBOT_CALENDAR=Laundrybot\nAPTUS_USERNAME=old\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := saveEnvFile(path, "https://x", "new-user", "new-pass"); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{
		"# my config",
		"LAUNDRYBOT_CALENDAR=Laundrybot",
		"APTUS_USERNAME=new-user",
		"APTUS_PASSWORD=new-pass",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("saved file missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "APTUS_USERNAME=old") {
		t.Fatalf("old credential should be replaced:\n%s", got)
	}
}

// fakeAPI satisfies aptus.API for pollLoop tests.
type fakeAPI struct {
	aptus.API
	calendarCalls int
	calendar      []aptus.DaySlots
}

func (f *fakeAPI) Login(context.Context) error { return nil }
func (f *fakeAPI) GetMyBookings(context.Context) ([]aptus.Booking, error) {
	return nil, nil
}
func (f *fakeAPI) GetWeekCalendar(context.Context, int, string) ([]aptus.DaySlots, error) {
	f.calendarCalls++
	return f.calendar, nil
}
func (f *fakeAPI) BookSlot(context.Context, int, string, int) error { return nil }

// brokenScheduleStore fails LoadSchedule but serves watches.
type brokenScheduleStore struct {
	state.Store
	watches []watch.Watch
}

func (s brokenScheduleStore) LoadSchedule(context.Context) (schedule.Config, error) {
	return schedule.Default(), errors.New("corrupt schedule")
}
func (s brokenScheduleStore) LoadWatches(context.Context) ([]watch.Watch, error) {
	return s.watches, nil
}

// TestPollLoopPollsWatchesWhenScheduleIsBroken guards against a schedule
// load error short-circuiting the watch pass.
func TestPollLoopPollsWatchesWhenScheduleIsBroken(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // pollLoop runs one pass, then exits on the cancelled context

	w := watch.Watch{
		GroupID:    1,
		GroupName:  "Tvättstuga A - Grupp 1",
		TargetDate: time.Now().AddDate(0, 0, 2),
		TimeSlot:   "07:00 - 10:00",
	}
	store := brokenScheduleStore{watches: []watch.Watch{w}}
	client := &fakeAPI{calendar: []aptus.DaySlots{{
		DayNum: strconv.Itoa(w.TargetDate.Day()),
		Intervals: []aptus.Interval{{
			TimeSlot: "07:00 - 10:00",
			Status:   aptus.StatusUnavailable,
		}},
	}}}

	pollLoop(ctx, app{client: client, store: store, icsPath: icsPath(t), notifier: notify.Multi{}}, false)

	if client.calendarCalls == 0 {
		t.Fatal("watches were not polled while the schedule was broken")
	}
}

func icsPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "bookings.ics")
}
