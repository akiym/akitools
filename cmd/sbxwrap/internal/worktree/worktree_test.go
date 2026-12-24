package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPath(t *testing.T) {
	tests := []struct {
		name     string
		repoRoot string
		branch   string
		want     string
	}{
		{
			name:     "sibling of the repository",
			repoRoot: "/Users/you/src/sbx-templates",
			branch:   "feat-x",
			want:     "/Users/you/src/sbx-templates-worktrees/feat-x",
		},
		{
			// A slash in the branch name becomes a directory level rather than
			// being flattened: squashing it would let two branches collide on
			// one worktree directory.
			name:     "slashes stay directory levels",
			repoRoot: "/Users/you/src/sbx-templates",
			branch:   "feat/x",
			want:     "/Users/you/src/sbx-templates-worktrees/feat/x",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Path(tt.repoRoot, tt.branch); got != tt.want {
				t.Errorf("Path(%q, %q) = %q, want %q", tt.repoRoot, tt.branch, got, tt.want)
			}
		})
	}
}

func TestRootFindsTheTopLevelFromASubdirectory(t *testing.T) {
	repo := initRepo(t)
	sub := filepath.Join(repo, "internal", "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := Root(sub)
	if err != nil {
		t.Fatalf("Root: %v", err)
	}
	if got != repo {
		t.Errorf("Root(%q) = %q, want %q", sub, got, repo)
	}
}

func TestRootFailsOutsideARepository(t *testing.T) {
	if _, err := Root(t.TempDir()); err == nil {
		t.Fatal("Root should fail outside a git repository")
	}
}

// Called from inside a linked worktree, Root must answer with the repository
// rather than the worktree: a worktree added from a worktree gets a .git
// pointing at the real repository, which the sandbox never mounts, so git
// would be broken inside it.
func TestRootFromALinkedWorktreeReturnsTheRepository(t *testing.T) {
	repo := initRepo(t)
	linked := Path(repo, "feat-x")
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-b", "feat-x", linked)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v: %s", err, out)
	}

	got, err := Root(linked)
	if err != nil {
		t.Fatalf("Root: %v", err)
	}
	if got != repo {
		t.Errorf("Root(%q) = %q, want %q", linked, got, repo)
	}
}

func TestMainWorktree(t *testing.T) {
	tests := []struct {
		name    string
		out     string
		want    string
		wantErr bool
	}{
		{
			name: "first record is the main worktree",
			out:  "worktree /repo\nHEAD abc\nbranch refs/heads/main\n\nworktree /repo-worktrees/feat-x\nHEAD abc\nbranch refs/heads/feat-x\n",
			want: "/repo",
		},
		{
			// A bare repository has no working tree to bind a sandbox to, and
			// its "worktree" line names the git directory itself.
			name:    "bare repository",
			out:     "worktree /repo.git\nbare\n",
			wantErr: true,
		},
		{
			name:    "no records",
			out:     "",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := mainWorktree([]byte(tt.out))
			if (err != nil) != tt.wantErr {
				t.Fatalf("mainWorktree() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("mainWorktree() = %q, want %q", got, tt.want)
			}
		})
	}
}

// initRepo makes a repository with one commit and returns its resolved root.
// Symlinks are resolved because that is what the launcher compares against
// the workspaces sbx reports, and macOS hands out /var as a symlink.
func initRepo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	return dir
}

// A new branch needs -b; an existing one must be checked out by name instead,
// because `git worktree add -b` on an existing branch fails outright.
func TestAddArgs(t *testing.T) {
	tests := []struct {
		name         string
		branchExists bool
		want         []string
	}{
		{
			name:         "new branch",
			branchExists: false,
			want:         []string{"-C", "/repo", "worktree", "add", "-b", "feat-x", "/wt/feat-x"},
		},
		{
			name:         "existing branch",
			branchExists: true,
			want:         []string{"-C", "/repo", "worktree", "add", "/wt/feat-x", "feat-x"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := addArgs("/repo", "/wt/feat-x", "feat-x", tt.branchExists)
			if !slices.Equal(got, tt.want) {
				t.Errorf("addArgs() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEnsureCreatesTheWorktreeAndBranch(t *testing.T) {
	repo := initRepo(t)

	path, _, err := Ensure(repo, "feat-x")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if path != Path(repo, "feat-x") {
		t.Errorf("Ensure returned %q, want %q", path, Path(repo, "feat-x"))
	}
	if _, err := os.Stat(filepath.Join(path, "README.md")); err != nil {
		t.Errorf("worktree is missing the committed file: %v", err)
	}
	out, err := exec.Command("git", "-C", path, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "feat-x" {
		t.Errorf("worktree is on branch %q, want feat-x", got)
	}
}

// A second launch on the same branch must attach to the worktree that is
// already there rather than failing on `git worktree add`.
func TestEnsureReusesAnExistingWorktree(t *testing.T) {
	repo := initRepo(t)
	first, _, err := Ensure(repo, "feat-x")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	marker := filepath.Join(first, "marker")
	if err := os.WriteFile(marker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	second, _, err := Ensure(repo, "feat-x")
	if err != nil {
		t.Fatalf("Ensure (second): %v", err)
	}
	if second != first {
		t.Errorf("Ensure returned %q, want %q", second, first)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the existing worktree was not reused: %v", err)
	}
}

// Binding the sandbox to a tree that is on another branch would have the
// agent work on the wrong code, so the reuse is refused rather than fixed up:
// checking the branch out here could throw away whatever is in that tree.
func TestEnsureRefusesAWorktreeOnAnotherBranch(t *testing.T) {
	repo := initRepo(t)
	path, _, err := Ensure(repo, "feat-x")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	cmd := exec.Command("git", "-C", path, "switch", "-q", "-c", "other")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git switch: %v: %s", err, out)
	}

	_, _, err = Ensure(repo, "feat-x")
	if err == nil {
		t.Fatal("Ensure should refuse a worktree checked out on another branch")
	}
	for _, want := range []string{path, "feat-x", "other"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %v should mention %q", err, want)
		}
	}
}

func TestEnsureRefusesADirectoryThatIsNotAWorktree(t *testing.T) {
	repo := initRepo(t)
	path := Path(repo, "feat-x")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, _, err := Ensure(repo, "feat-x"); err == nil {
		t.Fatal("Ensure should refuse a directory that is not a worktree of the repository")
	} else if !strings.Contains(err.Error(), path) {
		t.Errorf("error %v should mention %q", err, path)
	}
}

// A worktree of a different repository sitting at the computed path must not
// be adopted either — its files have nothing to do with this branch.
func TestEnsureRefusesAWorktreeOfAnotherRepository(t *testing.T) {
	repo := initRepo(t)
	other := initRepo(t)
	cmd := exec.Command("git", "-C", other, "worktree", "add", "-b", "feat-x", Path(repo, "feat-x"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v: %s", err, out)
	}

	if _, _, err := Ensure(repo, "feat-x"); err == nil {
		t.Fatal("Ensure should refuse a worktree belonging to another repository")
	} else if !strings.Contains(err.Error(), other) {
		t.Errorf("error %v should name the repository it belongs to (%q)", err, other)
	}
}

func TestEnsureChecksOutAnExistingBranch(t *testing.T) {
	repo := initRepo(t)
	cmd := exec.Command("git", "-C", repo, "branch", "feat-x")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git branch: %v: %s", err, out)
	}

	path, _, err := Ensure(repo, "feat-x")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	out, err := exec.Command("git", "-C", path, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "feat-x" {
		t.Errorf("worktree is on branch %q, want feat-x", got)
	}
}

func TestEnsureCarriesIgnoredFilesIntoTheWorktree(t *testing.T) {
	repo := initRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n")
	if err := os.MkdirAll(filepath.Join(repo, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "node_modules", "pkg", "index.js"), "1")

	path, _, err := Ensure(repo, "feat-x")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(path, "node_modules", "pkg", "index.js")); err != nil {
		t.Errorf("ignored files did not come across: %v", err)
	}
}

func TestCheckBranch(t *testing.T) {
	for _, branch := range []string{"feat-x", "claude/fix_1.2", "a"} {
		if err := CheckBranch(branch); err != nil {
			t.Errorf("CheckBranch(%q) = %v", branch, err)
		}
	}
	for _, branch := range []string{"", "-x", "--recreate", "a/../b", "..", "/a", "a/", "a//b", "a/-b", ".git", "a b", "a\n", "a.lock", "a.lock/b", "a.", "日本語", strings.Repeat("a", 101)} {
		if CheckBranch(branch) == nil {
			t.Errorf("CheckBranch(%q) should fail", branch)
		}
	}
}
