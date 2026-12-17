package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) {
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

// marker returns a shell command that records it ran, and the file it
// records into.
func marker(t *testing.T) (command, file string) {
	t.Helper()
	file = filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "mark.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho ran >> "+file+"\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, file
}

func assertDidNotRun(t *testing.T, what, file string) {
	t.Helper()
	if _, err := os.Stat(file); err == nil {
		t.Errorf("%s ran on the host", what)
	}
}

// The repository is mounted read-write into its sandboxes, so everything
// under .git is the agent's to write.
func TestEnsureDoesNotRunTheRepositorysHooks(t *testing.T) {
	repo := initRepo(t)
	command, file := marker(t)
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexec "+command+" </dev/null\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, _, err := Ensure(repo, "feat-x"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	assertDidNotRun(t, "the post-checkout hook", file)
}

func TestEnsureDoesNotRunTheRepositorysFsmonitor(t *testing.T) {
	repo := initRepo(t)
	command, file := marker(t)
	gitIn(t, repo, "config", "core.fsmonitor", command)
	writeFile(t, filepath.Join(repo, "untracked"), "x")

	if _, _, err := Ensure(repo, "feat-x"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	assertDidNotRun(t, "core.fsmonitor", file)
}

func TestEnsureDoesNotRunTheRepositorysFilters(t *testing.T) {
	for _, scope := range []string{"--local", "--worktree"} {
		t.Run(scope, func(t *testing.T) {
			repo := initRepo(t)
			command, file := marker(t)
			writeFile(t, filepath.Join(repo, ".gitattributes"), "* filter=odd=name x\n")
			gitIn(t, repo, "add", ".gitattributes")
			gitIn(t, repo, "commit", "-m", "attributes")
			gitIn(t, repo, "config", "extensions.worktreeConfig", "true")
			gitIn(t, repo, "config", scope, "filter.odd=name x.smudge", command)
			gitIn(t, repo, "config", scope, "filter.odd=name x.required", "true")

			path, warnings, err := Ensure(repo, "feat-x")
			if err != nil {
				t.Fatalf("Ensure: %v", err)
			}
			assertDidNotRun(t, "the smudge filter", file)
			if got, err := os.ReadFile(filepath.Join(path, "README.md")); err != nil || string(got) != "hi\n" {
				t.Errorf("README.md = %q, %v; want the committed content", got, err)
			}
			if len(warnings) != 1 || !strings.Contains(warnings[0].Error(), "odd=name x") {
				t.Errorf("warnings = %v, want one naming the filter", warnings)
			}
		})
	}
}

// A filter from the user's own config is not the agent's to write, and the
// checkout depends on it (git-lfs).
func TestEnsureKeepsFiltersFromTheGlobalConfig(t *testing.T) {
	repo := initRepo(t)
	command, file := marker(t)
	global := filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	writeFile(t, global, "[filter \"mine\"]\n\tsmudge = "+command+"\n")
	writeFile(t, filepath.Join(repo, ".gitattributes"), "* filter=mine\n")
	gitIn(t, repo, "add", ".gitattributes")
	gitIn(t, repo, "commit", "-m", "attributes")

	_, warnings, err := Ensure(repo, "feat-x")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Error("the global filter did not run")
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}
}
