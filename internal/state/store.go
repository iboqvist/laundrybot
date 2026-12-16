// Package state abstracts where watches and the auto-book schedule are
// stored. The File implementation persists them as JSON in the config dir;
// the remote client (internal/remote) implements the same interface against
// a laundrybot server, so the TUI and MCP server can manage state that lives
// on a server.
package state

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/watch"
)

// ErrNoSuchWatch is returned by RemoveWatch for an out-of-range index.
var ErrNoSuchWatch = errors.New("no such watch")

// Store reads and writes the persisted watches and auto-book schedule.
//
// Watch mutations are atomic read-modify-write operations so that a server
// poll loop removing resolved watches cannot clobber a watch a client added
// concurrently (and vice versa).
type Store interface {
	LoadWatches(ctx context.Context) ([]watch.Watch, error)
	// AddWatch appends w (no-op if an equal watch already exists) and
	// returns the resulting list.
	AddWatch(ctx context.Context, w watch.Watch) ([]watch.Watch, error)
	// RemoveWatch removes the watch at index and returns the resulting list.
	RemoveWatch(ctx context.Context, index int) ([]watch.Watch, error)
	// RemoveWatches removes every watch equal to one in toRemove and returns
	// the resulting list. Used by poll loops to drop resolved watches.
	RemoveWatches(ctx context.Context, toRemove []watch.Watch) ([]watch.Watch, error)
	LoadSchedule(ctx context.Context) (schedule.Config, error)
	SaveSchedule(ctx context.Context, cfg schedule.Config) error
}

// File is a Store backed by watches.json and schedule.json. Safe for
// concurrent use, so a server can expose it over HTTP while a poll loop
// reads it. Files are re-read on every operation, so external edits are
// picked up on the next poll.
type File struct {
	WatchesPath  string
	SchedulePath string

	mu sync.Mutex
}

var _ Store = (*File)(nil)

// LoadWatches reads the watch list, dropping expired entries.
func (f *File) LoadWatches(context.Context) ([]watch.Watch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return watch.Load(f.WatchesPath)
}

// AddWatch appends w unless an equal watch already exists, and persists the
// result. Watches stay sorted chronologically.
func (f *File) AddWatch(_ context.Context, w watch.Watch) ([]watch.Watch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	watches, err := watch.Load(f.WatchesPath)
	if err != nil {
		return nil, err
	}
	for _, existing := range watches {
		if existing.Equal(w) {
			return watches, nil
		}
	}
	watches = append(watches, w)
	watch.Sort(watches)
	if err := watch.Save(f.WatchesPath, watches); err != nil {
		return nil, err
	}
	return watches, nil
}

// RemoveWatch removes the watch at index and persists the result.
func (f *File) RemoveWatch(_ context.Context, index int) ([]watch.Watch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	watches, err := watch.Load(f.WatchesPath)
	if err != nil {
		return nil, err
	}
	if index < 0 || index >= len(watches) {
		return nil, fmt.Errorf("%w: index %d (have %d)", ErrNoSuchWatch, index, len(watches))
	}
	watches = append(watches[:index], watches[index+1:]...)
	if err := watch.Save(f.WatchesPath, watches); err != nil {
		return nil, err
	}
	return watches, nil
}

// RemoveWatches removes every watch equal to one in toRemove and persists
// the result.
func (f *File) RemoveWatches(_ context.Context, toRemove []watch.Watch) ([]watch.Watch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	watches, err := watch.Load(f.WatchesPath)
	if err != nil {
		return nil, err
	}
	kept := watches[:0:0]
	for _, w := range watches {
		if !containsWatch(toRemove, w) {
			kept = append(kept, w)
		}
	}
	if len(kept) == len(watches) {
		return watches, nil
	}
	if err := watch.Save(f.WatchesPath, kept); err != nil {
		return nil, err
	}
	return kept, nil
}

// LoadSchedule reads the auto-book schedule; a missing file yields the default.
func (f *File) LoadSchedule(context.Context) (schedule.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return schedule.Load(f.SchedulePath)
}

// SaveSchedule writes the auto-book schedule.
func (f *File) SaveSchedule(_ context.Context, cfg schedule.Config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return schedule.Save(f.SchedulePath, cfg)
}

func containsWatch(watches []watch.Watch, target watch.Watch) bool {
	for _, w := range watches {
		if w.Equal(target) {
			return true
		}
	}
	return false
}
