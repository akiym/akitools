package worktree

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyEntriesCarriesFilesAndDirectories(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "node_modules", "pkg", "index.js"), "1")
	writeFile(t, filepath.Join(src, ".env"), "SECRET=1")

	if errs := copyEntries(src, dst, []string{"node_modules/", ".env"}); len(errs) != 0 {
		t.Fatalf("copyEntries: %v", errs)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "node_modules", "pkg", "index.js")); err != nil {
		t.Errorf("nested file did not come across: %v", err)
	} else if string(got) != "1" {
		t.Errorf("nested file = %q, want %q", got, "1")
	}
	if _, err := os.Stat(filepath.Join(dst, ".env")); err != nil {
		t.Errorf(".env did not come across: %v", err)
	}
}

// A file nested under a directory that does not exist in the destination yet
// must still land, so the parent has to be created first.
func TestCopyEntriesCreatesParentDirectories(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "config", "local.json"), "{}")

	if errs := copyEntries(src, dst, []string{"config/local.json"}); len(errs) != 0 {
		t.Fatalf("copyEntries: %v", errs)
	}
	if _, err := os.Stat(filepath.Join(dst, "config", "local.json")); err != nil {
		t.Errorf("nested file did not come across: %v", err)
	}
}

// `cp -R src/dir dst/dir` puts the tree *inside* dst/dir when that directory
// is already there, so a directory the branch tracks would end up with a
// dst/dir/dir copy of the main tree's. The checked-out content wins.
func TestCopyEntriesSkipsAnExistingDestinationDirectory(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "vendor", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "vendor", "pkg", "index.js"), "1")
	if err := os.MkdirAll(filepath.Join(dst, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dst, "vendor", "checked-out.js"), "2")

	errs := copyEntries(src, dst, []string{"vendor/"})

	if len(errs) != 1 {
		t.Fatalf("copyEntries returned %d errors, want 1 warning: %v", len(errs), errs)
	}
	if _, err := os.Stat(filepath.Join(dst, "vendor", "vendor")); err == nil {
		t.Error("cp nested the directory inside the existing one")
	}
	if _, err := os.Stat(filepath.Join(dst, "vendor", "pkg")); err == nil {
		t.Error("the existing directory was merged into instead of left alone")
	}
	if _, err := os.Stat(filepath.Join(dst, "vendor", "checked-out.js")); err != nil {
		t.Errorf("the checked-out content did not survive: %v", err)
	}
}

// A file the branch tracks is already in the worktree; overwriting it with
// the main tree's untracked copy would silently undo the checkout.
func TestCopyEntriesLeavesAnExistingDestinationFile(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeFile(t, filepath.Join(src, ".env"), "SECRET=main")
	writeFile(t, filepath.Join(dst, ".env"), "SECRET=branch")

	if errs := copyEntries(src, dst, []string{".env"}); len(errs) != 0 {
		t.Fatalf("copyEntries: %v", errs)
	}
	if got, err := os.ReadFile(filepath.Join(dst, ".env")); err != nil {
		t.Fatal(err)
	} else if string(got) != "SECRET=branch" {
		t.Errorf("dst/.env = %q, want %q", got, "SECRET=branch")
	}
}

// A failure to make the parent directory must name the entry too: the
// launcher prints these warnings on their own, with no other context.
func TestCopyEntriesNamesTheEntryWhenTheParentCannotBeMade(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "config", "local.json"), "{}")
	writeFile(t, filepath.Join(dst, "config"), "not a directory")

	errs := copyEntries(src, dst, []string{"config/local.json"})

	if len(errs) != 1 {
		t.Fatalf("copyEntries returned %d errors, want 1: %v", len(errs), errs)
	}
	if !strings.Contains(errs[0].Error(), "config/local.json") {
		t.Errorf("error %v should name the entry", errs[0])
	}
}

// One unreadable entry must not stop the rest from being carried over.
func TestCopyEntriesReportsPerEntryFailures(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeFile(t, filepath.Join(src, "keep.txt"), "1")

	errs := copyEntries(src, dst, []string{"missing.txt", "keep.txt"})
	if len(errs) != 1 {
		t.Fatalf("copyEntries returned %d errors, want 1: %v", len(errs), errs)
	}
	if _, err := os.Stat(filepath.Join(dst, "keep.txt")); err != nil {
		t.Errorf("a failing entry stopped the others: %v", err)
	}
}

// The branch's checkout decides what the worktree's directories are, and a
// branch can track a symlink where the main tree has a directory.
func TestCopyEntriesRefusesToWriteThroughASymlink(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "conf", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "conf", "planted"), "x")
	writeFile(t, filepath.Join(src, "conf", "deep", "planted"), "x")
	if err := os.Symlink(outside, filepath.Join(dst, "conf")); err != nil {
		t.Fatal(err)
	}

	errs := copyEntries(src, dst, []string{"conf/planted", "conf/deep/planted"})
	if len(errs) != 2 {
		t.Fatalf("copyEntries returned %d errors, want 2: %v", len(errs), errs)
	}
	for _, err := range errs {
		if !strings.Contains(err.Error(), "symlink") {
			t.Errorf("error %q does not say why", err)
		}
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("wrote outside the worktree: %v", entries)
	}
}

func TestCopyEntriesRefusesAnEntryOutsideTheTree(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "wt")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(filepath.Dir(src), "escape"), "x")

	if errs := copyEntries(src, dst, []string{"../escape"}); len(errs) != 1 {
		t.Fatalf("copyEntries returned %v, want one error", errs)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "escape")); err == nil {
		t.Error("wrote outside the worktree")
	}
}
