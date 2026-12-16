package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirRespectsOverride(t *testing.T) {
	override := filepath.Join(t.TempDir(), "custom")
	t.Setenv("LAUNDRYBOT_CONFIG_DIR", override)

	d, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if d != override {
		t.Fatalf("Dir() = %q, want %q", d, override)
	}
	info, err := os.Stat(d)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatalf("Dir() did not create %q", d)
	}
}

func TestFilePaths(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LAUNDRYBOT_CONFIG_DIR", root)

	for _, tt := range []struct {
		name string
		fn   func() (string, error)
		want string
	}{
		{"EnvPath", EnvPath, "config.env"},
		{"SchedulePath", SchedulePath, "schedule.json"},
		{"WatchesPath", WatchesPath, "watches.json"},
		{"IcsPath", IcsPath, "bookings.ics"},
	} {
		got, err := tt.fn()
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got != filepath.Join(root, tt.want) {
			t.Fatalf("%s() = %q, want %q", tt.name, got, filepath.Join(root, tt.want))
		}
	}
}
