package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestParseEntries(t *testing.T) {
	// git ls-files -z separates with NUL and does not terminate the last
	// entry, so a naive split leaves an empty final element.
	got := parseEntries([]byte("node_modules/\x00.env\x00"))
	want := []string{"node_modules/", ".env"}
	if !slices.Equal(got, want) {
		t.Errorf("parseEntries() = %v, want %v", got, want)
	}
}

func TestParseEntriesEmpty(t *testing.T) {
	if got := parseEntries(nil); got != nil {
		t.Errorf("parseEntries(nil) = %v, want nil", got)
	}
}

func TestFilterEntries(t *testing.T) {
	tests := []struct {
		name    string
		entries []string
		nocopy  []string
		want    []string
	}{
		{
			name:    "no patterns keeps everything",
			entries: []string{"node_modules/", ".env"},
			want:    []string{"node_modules/", ".env"},
		},
		{
			// The trailing slash git puts on a directory entry must not stop
			// a pattern written without one from matching.
			name:    "directory pattern matches despite the trailing slash",
			entries: []string{"node_modules/", ".env"},
			nocopy:  []string{"node_modules"},
			want:    []string{".env"},
		},
		{
			name:    "glob",
			entries: []string{"dump.log", "keep.txt"},
			nocopy:  []string{"*.log"},
			want:    []string{"keep.txt"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := filterEntries(tt.entries, tt.nocopy)
			if !slices.Equal(got, tt.want) {
				t.Errorf("filterEntries() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCopyableListsUntrackedAndIgnoredEntries(t *testing.T) {
	repo := initRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n")
	if err := os.MkdirAll(filepath.Join(repo, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "node_modules", "pkg", "index.js"), "1")
	writeFile(t, filepath.Join(repo, "scratch.txt"), "2")

	got, err := copyable(repo)
	if err != nil {
		t.Fatalf("copyable: %v", err)
	}
	// --directory folds the whole ignored tree into one entry, which is what
	// lets a single clonefile carry node_modules across.
	for _, want := range []string{"node_modules/", "scratch.txt", ".gitignore"} {
		if !slices.Contains(got, want) {
			t.Errorf("copyable() = %v, missing %q", got, want)
		}
	}
	if slices.Contains(got, "node_modules/pkg/index.js") {
		t.Errorf("copyable() = %v, should fold node_modules into one entry", got)
	}
}

func TestCopyableHonoursNocopyConfig(t *testing.T) {
	repo := initRepo(t)
	writeFile(t, filepath.Join(repo, "scratch.txt"), "2")
	cmd := exec.Command("git", "-C", repo, "config", "--add", "sbxwrap.worktree.nocopy", "scratch.txt")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git config: %v: %s", err, out)
	}

	got, err := copyable(repo)
	if err != nil {
		t.Fatalf("copyable: %v", err)
	}
	if slices.Contains(got, "scratch.txt") {
		t.Errorf("copyable() = %v, should have dropped scratch.txt", got)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
