package state

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/watch"
)

func testFile(t *testing.T) *File {
	t.Helper()
	dir := t.TempDir()
	return &File{
		WatchesPath:  filepath.Join(dir, "watches.json"),
		SchedulePath: filepath.Join(dir, "schedule.json"),
	}
}

func futureWatch(groupID int, slot string) watch.Watch {
	return watch.Watch{
		GroupID:    groupID,
		GroupName:  "Tvättstuga A - Grupp 1",
		TargetDate: time.Now().AddDate(1, 0, 0),
		TimeSlot:   slot,
	}
}

func TestAddWatchSortsAndDeduplicates(t *testing.T) {
	ctx := context.Background()
	f := testFile(t)
	later := futureWatch(2, "10:00 - 13:00")
	later.TargetDate = later.TargetDate.AddDate(0, 0, 3)
	earlier := futureWatch(1, "07:00 - 10:00")

	got, err := f.AddWatch(ctx, later)
	if err != nil || len(got) != 1 {
		t.Fatalf("AddWatch(later) = %+v, %v", got, err)
	}
	got, err = f.AddWatch(ctx, earlier)
	if err != nil || len(got) != 2 || got[0].GroupID != 1 {
		t.Fatalf("AddWatch(earlier) = %+v, %v", got, err)
	}
	// Duplicate add is a no-op.
	got, err = f.AddWatch(ctx, earlier)
	if err != nil || len(got) != 2 {
		t.Fatalf("duplicate AddWatch = %+v, %v", got, err)
	}
}

func TestRemoveWatchIndex(t *testing.T) {
	ctx := context.Background()
	f := testFile(t)
	w := futureWatch(1, "07:00 - 10:00")
	if _, err := f.AddWatch(ctx, w); err != nil {
		t.Fatal(err)
	}

	if _, err := f.RemoveWatch(ctx, 5); !errors.Is(err, ErrNoSuchWatch) {
		t.Fatalf("out-of-range RemoveWatch err = %v, want ErrNoSuchWatch", err)
	}
	got, err := f.RemoveWatch(ctx, 0)
	if err != nil || len(got) != 0 {
		t.Fatalf("RemoveWatch(0) = %+v, %v", got, err)
	}
}

// TestRemoveWatchesIsDelta guards the race fix: a poll loop removing resolved
// watches must not drop a watch that was added concurrently.
func TestRemoveWatchesIsDelta(t *testing.T) {
	ctx := context.Background()
	f := testFile(t)
	resolved := futureWatch(1, "07:00 - 10:00")
	concurrent := futureWatch(2, "10:00 - 13:00")
	if _, err := f.AddWatch(ctx, resolved); err != nil {
		t.Fatal(err)
	}
	if _, err := f.AddWatch(ctx, concurrent); err != nil {
		t.Fatal(err)
	}

	got, err := f.RemoveWatches(ctx, []watch.Watch{resolved, futureWatch(9, "00:00 - 01:00")})
	if err != nil || len(got) != 1 || got[0].GroupID != 2 {
		t.Fatalf("RemoveWatches = %+v, %v", got, err)
	}
}

func TestScheduleRoundTripAndDefault(t *testing.T) {
	ctx := context.Background()
	f := testFile(t)

	got, err := f.LoadSchedule(ctx)
	if err != nil || got.Enabled || got.TargetBookings != 1 || got.SpacingDays != 3 {
		t.Fatalf("missing schedule = %+v, %v; want default", got, err)
	}

	cfg := schedule.Default()
	cfg.Enabled = true
	cfg.Groups = []string{"Grupp 2"}
	if err := f.SaveSchedule(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	got, err = f.LoadSchedule(ctx)
	if err != nil || !got.Enabled || len(got.Groups) != 1 {
		t.Fatalf("reloaded = %+v, %v", got, err)
	}
}
