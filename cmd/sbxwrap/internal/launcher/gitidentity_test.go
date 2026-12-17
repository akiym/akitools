package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// isolateGit keeps the developer's own git configuration out of the test and
// returns the path standing in for the global config.
func isolateGit(t *testing.T) (globalConfig string) {
	t.Helper()
	globalConfig = filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// A sandbox running the tests carries sbx's own command-line scope config.
	t.Setenv("GIT_CONFIG_COUNT", "0")
	return globalConfig
}

func gitRun(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func TestHostGitIdentityPrefersTheRepositorysOwn(t *testing.T) {
	global := isolateGit(t)
	gitRun(t, "config", "--file", global, "user.name", "Global Name")
	gitRun(t, "config", "--file", global, "user.email", "global@example.test")
	repo := t.TempDir()
	gitRun(t, "-C", repo, "init", "--quiet")
	gitRun(t, "-C", repo, "config", "user.email", "repo@example.test")

	name, email := hostGitIdentity(repo)
	if name != "Global Name" || email != "repo@example.test" {
		t.Errorf("hostGitIdentity() = %q, %q; want the global name and the repository's email", name, email)
	}
}

func TestHostGitIdentityOutsideARepositoryReadsTheGlobalConfig(t *testing.T) {
	global := isolateGit(t)
	gitRun(t, "config", "--file", global, "user.name", "Global Name")

	name, email := hostGitIdentity(t.TempDir())
	if name != "Global Name" || email != "" {
		t.Errorf("hostGitIdentity() = %q, %q; want the global name and no email", name, email)
	}
}

func TestGitIdentityScript(t *testing.T) {
	tests := []struct {
		name, userName, email string
		want                  string
	}{
		{
			name:     "both",
			userName: "Takumi O'Brien",
			email:    "t@example.test",
			want: `mkdir -p /home/agent/.config/git && ` +
				`git config --file /home/agent/.config/git/config user.name 'Takumi O'\''Brien' && ` +
				`git config --file /home/agent/.config/git/config user.email 't@example.test'`,
		},
		{
			name:  "email only",
			email: "t@example.test",
			want: `mkdir -p /home/agent/.config/git && ` +
				`git config --file /home/agent/.config/git/config user.email 't@example.test'`,
		},
		{name: "neither"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := gitIdentityScript(tt.userName, tt.email); got != tt.want {
				t.Errorf("gitIdentityScript() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSyncGitIdentityWritesIntoTheSandbox(t *testing.T) {
	global := isolateGit(t)
	gitRun(t, "config", "--file", global, "user.name", "Global Name")
	argsFile := recordingSbx(t, 0)

	syncGitIdentity("claude", "claude-1", t.TempDir())

	got, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "exec\nclaude-1\n--\nbash\n-c\n" + gitIdentityScript("Global Name", "") + "\n"
	if string(got) != want {
		t.Errorf("sbx args = %q, want %q", got, want)
	}
}

func TestSyncGitIdentityLeavesTheSandboxAloneWithoutAnIdentity(t *testing.T) {
	isolateGit(t)
	argsFile := recordingSbx(t, 0)

	syncGitIdentity("claude", "claude-1", t.TempDir())

	if _, err := os.Stat(argsFile); !os.IsNotExist(err) {
		got, _ := os.ReadFile(argsFile)
		t.Errorf("sbx was spawned without an identity to write: %s", strings.TrimSpace(string(got)))
	}
}
