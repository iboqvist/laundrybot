// Package state abstracts where watches and the auto-book schedule are
// stored. The File implementation persists them as JSON in the config dir;
// the remote client (internal/remote) implements the same interface against
// a laundrybot server, so the TUI and MCP server can manage state that lives
// on a server.
package state

import (
	"sync"

	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/watch"
)

// Store reads and writes the persisted watches and auto-book schedule.
type Store interface {
	LoadWatches() ([]watch.Watch, error)
	SaveWatches(watches []watch.Watch) error
	LoadSchedule() (schedule.Config, error)
	SaveSchedule(cfg schedule.Config) error
}

// File is a Store backed by watches.json and schedule.json. Safe for
// concurrent use, so a server can expose it over HTTP while a poll loop
// reads it. Files are re-read on every Load, so external edits are picked
// up on the next poll. Note: the mutex serializes individual Load/Save
// calls; a Load→modify→Save sequence is not atomic across calls.
type File struct {
	WatchesPath  string
	SchedulePath string

	mu sync.Mutex
}

var _ Store = (*File)(nil)

// LoadWatches reads the watch list, dropping expired entries.
func (f *File) LoadWatches() ([]watch.Watch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return watch.Load(f.WatchesPath)
}

// SaveWatches atomically writes the watch list.
func (f *File) SaveWatches(watches []watch.Watch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return watch.Save(f.WatchesPath, watches)
}

// LoadSchedule reads the auto-book schedule; a missing file yields the default.
func (f *File) LoadSchedule() (schedule.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return schedule.Load(f.SchedulePath)
}

// SaveSchedule writes the auto-book schedule.
func (f *File) SaveSchedule(cfg schedule.Config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return schedule.Save(f.SchedulePath, cfg)
}
