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

func TestEnvAndWatchesPath(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LAUNDRYBOT_CONFIG_DIR", root)

	envPath, err := EnvPath()
	if err != nil {
		t.Fatal(err)
	}
	if envPath != filepath.Join(root, "config.env") {
		t.Fatalf("EnvPath() = %q", envPath)
	}

	wPath, err := WatchesPath()
	if err != nil {
		t.Fatal(err)
	}
	if wPath != filepath.Join(root, "watches.json") {
		t.Fatalf("WatchesPath() = %q", wPath)
	}
}
