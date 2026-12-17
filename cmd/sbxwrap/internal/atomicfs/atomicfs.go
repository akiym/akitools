// Package atomicfs writes files and directories through a sibling staging
// path and a rename, so another process never reads a half-written result
// and a crash mid-write leaves the original in place.
package atomicfs

import (
	"os"
	"path/filepath"
)

// WriteFile writes data to path with mode, creating the parent directory.
// mode is applied explicitly because CreateTemp hands out 0600 regardless.
func WriteFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Dir materialises dir by letting fill populate a fresh staging directory
// beside it — named <base>.tmp-<random> — and renaming that into place. An
// existing dir is taken as already holding the same content: it is returned
// untouched, and losing the final rename to a concurrent caller counts as
// success for the same reason. The staging directory is always removed,
// except when the process dies mid-fill; callers that care sweep those.
func Dir(dir string, fill func(tmp string) error) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	base := filepath.Dir(dir)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(base, filepath.Base(dir)+".tmp-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := fill(tmp); err != nil {
		return err
	}
	// MkdirTemp creates 0700 and Rename carries the mode over, which would
	// leave the directory owner-only while everything inside it is 0755.
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		if _, statErr := os.Stat(dir); statErr == nil {
			return nil
		}
		return err
	}
	return nil
}
