// Package config locates the on-disk paths for configuration and state.
//
// Paths are resolved in order:
//  1. $LAUNDRYBOT_CONFIG_DIR (escape hatch for tests / non-standard setups)
//  2. $XDG_CONFIG_HOME/laundrybot (Linux) or os.UserConfigDir()/laundrybot
//
// The directory is created on first call with mode 0700 so credentials are
// not world-readable.
package config

import (
	"fmt"
	"os"
	"path/filepath"
)

const dirName = "laundrybot"

// Dir returns the config directory, creating it if needed.
func Dir() (string, error) {
	if d := os.Getenv("LAUNDRYBOT_CONFIG_DIR"); d != "" {
		return d, os.MkdirAll(d, 0o700)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config dir: %w", err)
	}
	d := filepath.Join(base, dirName)
	return d, os.MkdirAll(d, 0o700)
}

// EnvPath returns the path to the credentials file.
func EnvPath() (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "config.env"), nil
}

// WatchesPath returns the path to the watches state file.
func WatchesPath() (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "watches.json"), nil
}
