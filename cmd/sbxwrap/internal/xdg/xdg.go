// Package xdg locates the host-side directories sbxwrap keeps its state in.
// It follows the XDG base directory convention rather than os.UserConfigDir,
// which on macOS would scatter them under ~/Library/Application Support.
package xdg

import (
	"os"
	"path/filepath"
)

// ConfigDir returns $XDG_CONFIG_HOME (or ~/.config) joined with elem.
func ConfigDir(elem ...string) (string, error) {
	return dir("XDG_CONFIG_HOME", ".config", elem)
}

// DataDir returns $XDG_DATA_HOME (or ~/.local/share) joined with elem.
func DataDir(elem ...string) (string, error) {
	return dir("XDG_DATA_HOME", filepath.Join(".local", "share"), elem)
}

// StateDir returns $XDG_STATE_HOME (or ~/.local/state) joined with elem.
func StateDir(elem ...string) (string, error) {
	return dir("XDG_STATE_HOME", filepath.Join(".local", "state"), elem)
}

func dir(env, fallback string, elem []string) (string, error) {
	base := os.Getenv(env)
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, fallback)
	}
	return filepath.Join(append([]string{base}, elem...)...), nil
}
