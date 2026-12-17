package atomicfs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileCreatesParentAndAppliesMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "file")

	if err := WriteFile(path, []byte("x"), 0o640); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "x" {
		t.Errorf("content = %q, want %q", got, "x")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want -rw-r-----", info.Mode())
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("%d entries beside the file, want 1 (no temp file left): %v", len(entries), entries)
	}
}

func TestDirFillsThenRenames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "base", "content")

	err := Dir(dir, func(tmp string) error {
		return os.WriteFile(filepath.Join(tmp, "f"), []byte("1"), 0o644)
	})
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "f")); err != nil {
		t.Errorf("filled file is missing: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v, want -rwxr-xr-x", info.Mode())
	}
	entries, err := os.ReadDir(filepath.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("%d entries beside the directory, want 1 (no staging left): %v", len(entries), entries)
	}
}

func TestDirSkipsFillWhenPresent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "content")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	err := Dir(dir, func(string) error { return errors.New("fill must not run") })
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
}

func TestDirRemovesStagingOnFailure(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "content")
	fail := errors.New("boom")

	if err := Dir(dir, func(string) error { return fail }); !errors.Is(err, fail) {
		t.Fatalf("Dir error = %v, want %v", err, fail)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("entries after a failed fill = %v, want none", entries)
	}
}

// A caller that loses the rename race to one that wrote the same content
// still ends up with the directory.
func TestDirToleratesLosingTheRace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "content")

	// A non-empty directory, so the rename really fails instead of
	// replacing an empty one.
	err := Dir(dir, func(tmp string) error {
		if err := os.Mkdir(dir, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "f"), []byte("1"), 0o644)
	})
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
}
