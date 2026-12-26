package launcher

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// resolved is what resolveWorkspaces should produce for path — absolute with
// symlinks gone, which on macOS turns /var into /private/var.
func resolved(t *testing.T, path string) string {
	t.Helper()
	out, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestResolveWorkspacesEmpty(t *testing.T) {
	got, err := resolveWorkspaces(nil)
	if err != nil {
		t.Fatalf("resolveWorkspaces: %v", err)
	}
	if got != nil {
		t.Errorf("resolveWorkspaces(nil) = %v, want nil", got)
	}
}

func TestResolveWorkspacesResolvesAndKeepsReadOnly(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()

	got, err := resolveWorkspaces([]string{first + ", " + second + ":ro"})
	if err != nil {
		t.Fatalf("resolveWorkspaces: %v", err)
	}
	want := []string{resolved(t, first), resolved(t, second) + ":ro"}
	if !slices.Equal(got, want) {
		t.Errorf("resolveWorkspaces() = %v, want %v", got, want)
	}
}

func TestResolveWorkspacesMergesRepeatedValues(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()

	got, err := resolveWorkspaces([]string{first, second})
	if err != nil {
		t.Fatalf("resolveWorkspaces: %v", err)
	}
	want := []string{resolved(t, first), resolved(t, second)}
	if !slices.Equal(got, want) {
		t.Errorf("resolveWorkspaces() = %v, want %v", got, want)
	}
}

func TestResolveWorkspacesAcceptsRelativePaths(t *testing.T) {
	dir := t.TempDir()
	sibling := filepath.Join(dir, "sibling")
	if err := os.Mkdir(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	got, err := resolveWorkspaces([]string{"./sibling"})
	if err != nil {
		t.Fatalf("resolveWorkspaces: %v", err)
	}
	want := []string{resolved(t, sibling)}
	if !slices.Equal(got, want) {
		t.Errorf("resolveWorkspaces() = %v, want %v", got, want)
	}
}

// A typo must not produce a sandbox that silently lacks the workspace the
// caller asked for.
func TestResolveWorkspacesRejectsMissingPath(t *testing.T) {
	if _, err := resolveWorkspaces([]string{filepath.Join(t.TempDir(), "nope")}); err == nil {
		t.Fatal("resolveWorkspaces should fail on a path that does not exist")
	} else if !strings.Contains(err.Error(), "--workspaces") {
		t.Errorf("error should name the flag, got %v", err)
	}
}

// findSandbox must surface sbx failures rather than mapping them to "not
// found": callers treat that as "no sandbox yet", so swallowing a
// real failure (e.g. sbx itself being broken) would silently fall back to
// the wrong target instead of failing loud.
func TestFindSandboxPropagatesListError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, _, err := findSandbox("claude", "/w/a"); err == nil {
		t.Fatal("findSandbox() should fail when sbx is unavailable")
	}
}

func TestSelectSandbox(t *testing.T) {
	tests := []struct {
		name        string
		sandboxes   []sbx.Sandbox
		workspace   string
		wantName    string
		wantPrimary string
		wantStatus  string
	}{
		{
			// A --worktree sandbox mounts the repository alongside its
			// worktree, so a plain launch from the repository root sees it
			// first in `sbx ls` order. The repository's own sandbox — the one
			// created *from* that directory — must still win.
			name: "the sandbox created from the workspace beats one that merely mounts it",
			sandboxes: []sbx.Sandbox{
				{Name: "claude-feat-x", Agent: "claude", Workspaces: []string{"/repo-worktrees/feat-x", "/repo"}},
				{Name: "claude-repo", Agent: "claude", Status: "stopped", Workspaces: []string{"/repo"}},
			},
			workspace:   "/repo",
			wantName:    "claude-repo",
			wantPrimary: "/repo",
			wantStatus:  "stopped",
		},
		{
			// Without a primary match the extra workspaces still count: that
			// is how launching from a --workspaces directory attaches.
			name: "falls back to a workspace mounted anywhere in the list",
			sandboxes: []sbx.Sandbox{
				{Name: "claude-repo", Agent: "claude", Workspaces: []string{"/repo", "/extra"}},
			},
			workspace:   "/extra",
			wantName:    "claude-repo",
			wantPrimary: "/repo",
		},
		{
			name: "another agent's sandbox never matches",
			sandboxes: []sbx.Sandbox{
				{Name: "codex-repo", Agent: "codex", Workspaces: []string{"/repo"}},
			},
			workspace: "/repo",
		},
		{
			name: "no match",
			sandboxes: []sbx.Sandbox{
				{Name: "claude-other", Agent: "claude", Workspaces: []string{"/other"}},
			},
			workspace: "/repo",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sb, ok := SelectSandbox(tt.sandboxes, "claude", tt.workspace)
			if ok != (tt.wantName != "") {
				t.Fatalf("SelectSandbox() ok = %v, want %v", ok, tt.wantName != "")
			}
			if !ok {
				return
			}
			if sb.Name != tt.wantName || sb.Workspaces[0] != tt.wantPrimary || sb.Status != tt.wantStatus {
				t.Errorf("SelectSandbox() = (%q, %q, %q), want (%q, %q, %q)",
					sb.Name, sb.Workspaces[0], sb.Status, tt.wantName, tt.wantPrimary, tt.wantStatus)
			}
		})
	}
}

func TestNeedsStartUpdate(t *testing.T) {
	tests := []struct {
		status string
		want   bool
	}{
		{"running", false},
		{"stopped", true},
		{"", true},
	}
	for _, tt := range tests {
		if got := needsStartUpdate(tt.status); got != tt.want {
			t.Errorf("needsStartUpdate(%q) = %v, want %v", tt.status, got, tt.want)
		}
	}
}

func TestCreateArgsPassesSkills(t *testing.T) {
	agent := Agent{Name: "claude", Template: "my-sbx-templates:claude-code", Kits: []string{"dotfiles", "claude-code"}, Skills: "off"}

	got := createArgs(agent, "/repo", []string{"/extra"})

	want := []string{
		"create", "--no-progress", "--pull", "never", "--template", "my-sbx-templates:claude-code",
		"--kit", filepath.Join("/repo", "kits", "dotfiles"),
		"--kit", filepath.Join("/repo", "kits", "claude-code"),
		"--skills=off", "claude", ".", "/extra",
	}
	if !slices.Equal(got, want) {
		t.Errorf("createArgs() = %v, want %v", got, want)
	}
}

// The `/.` suffix is what makes `sbx cp` merge the tree's contents over the
// sandbox home; without it everything lands under a `home/` subdirectory.
func TestSyncDotfilesArgsCopiesTreeContents(t *testing.T) {
	root := t.TempDir()
	for _, kit := range []string{"dotfiles", "claude-code"} {
		if err := os.MkdirAll(filepath.Join(root, "kits", kit, "files", "home"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "kits", "network-custom"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := syncDotfilesArgs(root, "claude-1", []string{"dotfiles", "network-custom", "claude-code"})

	want := [][]string{
		{"cp", filepath.Join(root, "kits", "dotfiles", "files", "home") + "/.", "claude-1:/home/agent/"},
		{"cp", filepath.Join(root, "kits", "claude-code", "files", "home") + "/.", "claude-1:/home/agent/"},
	}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("syncDotfilesArgs() = %v, want %v", got, want)
	}
}

func TestSyncDotfilesArgsNothingToSync(t *testing.T) {
	if got := syncDotfilesArgs(t.TempDir(), "claude-1", nil); len(got) != 0 {
		t.Errorf("syncDotfilesArgs() = %v, want none", got)
	}
}

func TestCreateArgsWithoutTemplate(t *testing.T) {
	agent := Agent{Name: "codex", Kits: []string{"network-balanced"}}

	got := createArgs(agent, "/repo", nil)

	want := []string{
		"create", "--no-progress",
		"--kit", filepath.Join("/repo", "kits", "network-balanced"),
		"codex", ".",
	}
	if !slices.Equal(got, want) {
		t.Errorf("createArgs() = %v, want %v", got, want)
	}
}

func TestCheckKitsNamesTheMissingKit(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "kits", "network-balanced"), 0o755); err != nil {
		t.Fatal(err)
	}

	err := checkKits(root, []string{"network-balanced", "nope"})

	if err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("checkKits() = %v, want an error naming nope", err)
	}
	if err := checkKits(root, []string{"network-balanced"}); err != nil {
		t.Errorf("checkKits() = %v, want nil", err)
	}
}

func TestCheckKitsRejectsDuplicates(t *testing.T) {
	root := t.TempDir()
	for _, kit := range []string{"network-balanced", "x"} {
		if err := os.MkdirAll(filepath.Join(root, "kits", kit), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	err := checkKits(root, []string{"network-balanced", "x", "network-balanced"})

	if err == nil || !strings.Contains(err.Error(), "network-balanced") || !strings.Contains(err.Error(), "twice") {
		t.Errorf("checkKits() = %v, want an error saying network-balanced is listed twice", err)
	}
}

// Agents that leave Skills empty get no --skills flag at all, so sbx's own
// default (and the user's skills.defaultMode setting) stays in charge.
func TestCreateArgsKeepsTheSharedStoreByDefault(t *testing.T) {
	agent := Agent{Name: "codex", Template: "my-sbx-templates:codex", Kits: []string{"dotfiles"}}

	got := createArgs(agent, "/repo", nil)

	want := []string{
		"create", "--no-progress", "--pull", "never", "--template", "my-sbx-templates:codex",
		"--kit", filepath.Join("/repo", "kits", "dotfiles"),
		"codex", ".",
	}
	if !slices.Equal(got, want) {
		t.Errorf("createArgs() = %v, want %v", got, want)
	}
}

// The repository has to be mounted alongside the worktree: the worktree's
// .git is a pointer file naming <repo>/.git/worktrees/<name>, and sbx mounts
// each workspace at its host path, so the pointer resolves inside the sandbox
// only when the repository is there too.
func TestWorktreeWorkspacesPutTheRepositoryFirst(t *testing.T) {
	got := worktreeWorkspaces("/repo", []string{"/extra:ro"})

	want := []string{"/repo", "/extra:ro"}
	if !slices.Equal(got, want) {
		t.Errorf("worktreeWorkspaces() = %v, want %v", got, want)
	}
}

func TestExecArgv(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "no command defaults to an interactive login shell",
			args: nil,
			want: []string{"exec", "-it", "claude-1", "--", "bash", "-l"},
		},
		{
			name: "command goes after the separator",
			args: []string{"ls", "-la"},
			want: []string{"exec", "claude-1", "--", "ls", "-la"},
		},
		{
			name: "a literal double dash passes through untouched",
			args: []string{"bash", "-c", "echo hi", "--", "x"},
			want: []string{"exec", "claude-1", "--", "bash", "-c", "echo hi", "--", "x"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := execArgv("claude-1", tt.args); !slices.Equal(got, tt.want) {
				t.Errorf("execArgv() = %v, want %v", got, tt.want)
			}
		})
	}
}

// recordingSbx はPATH上に偽の sbx を置き、受け取った引数を1行1つで
// ファイルに書いてから exit code で終了する。
func recordingSbx(t *testing.T, exitCode int) (argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\nexit " + strconv.Itoa(exitCode) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return argsFile
}

func TestRunInSandboxPassesExecArgv(t *testing.T) {
	argsFile := recordingSbx(t, 0)

	if err := RunInSandbox("claude-1", []string{"claude", "update"}); err != nil {
		t.Fatalf("RunInSandbox: %v", err)
	}
	got, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "exec\nclaude-1\n--\nclaude\nupdate\n"
	if string(got) != want {
		t.Errorf("sbx args = %q, want %q", got, want)
	}
}

func TestRunInSandboxReportsFailure(t *testing.T) {
	recordingSbx(t, 3)

	err := RunInSandbox("claude-1", []string{"claude", "update"})
	if err == nil {
		t.Fatal("RunInSandbox returned nil for a failing sbx")
	}
	if !strings.Contains(err.Error(), "sbx exec claude-1") {
		t.Errorf("error %q does not name the sbx invocation", err)
	}
}

// Empty args would otherwise become an interactive `bash -l` via execArgv.
func TestRunInSandboxRejectsEmptyCommand(t *testing.T) {
	argsFile := recordingSbx(t, 0)

	if err := RunInSandbox("claude-1", nil); err == nil {
		t.Fatal("RunInSandbox returned nil for an empty command")
	}
	if _, err := os.Stat(argsFile); !os.IsNotExist(err) {
		t.Errorf("sbx was spawned for an empty command (stat err = %v)", err)
	}
}

func TestPolicyArgv(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "no subcommand passes through for sbx's own help",
			args: nil,
			want: []string{"policy"},
		},
		{
			name: "allow takes the sandbox as a flag after the rule type",
			args: []string{"allow", "network", "api.example.test"},
			want: []string{"policy", "allow", "network", "--sandbox", "claude-1", "api.example.test"},
		},
		{
			name: "deny mirrors allow",
			args: []string{"deny", "network", "evil.example.test"},
			want: []string{"policy", "deny", "network", "--sandbox", "claude-1", "evil.example.test"},
		},
		{
			name: "rm keeps its own flags after the sandbox",
			args: []string{"rm", "network", "--resource", "api.example.test"},
			want: []string{"policy", "rm", "network", "--sandbox", "claude-1", "--resource", "api.example.test"},
		},
		{
			name: "an explicit --sandbox wins",
			args: []string{"allow", "network", "--sandbox", "other", "api.example.test"},
			want: []string{"policy", "allow", "network", "--sandbox", "other", "api.example.test"},
		},
		{
			name: "an explicit --sandbox=value wins",
			args: []string{"allow", "network", "--sandbox=other", "api.example.test"},
			want: []string{"policy", "allow", "network", "--sandbox=other", "api.example.test"},
		},
		{
			name: "allow without a rule type is left for sbx to reject",
			args: []string{"allow"},
			want: []string{"policy", "allow"},
		},
		{
			name: "ls takes the sandbox as a positional before its flags",
			args: []string{"ls", "--json", "--type", "network"},
			want: []string{"policy", "ls", "claude-1", "--json", "--type", "network"},
		},
		{
			name: "log takes the sandbox as a positional",
			args: []string{"log"},
			want: []string{"policy", "log", "claude-1"},
		},
		{
			name: "subcommands without a sandbox scope pass through",
			args: []string{"approval", "ls"},
			want: []string{"policy", "approval", "ls"},
		},
		{
			name: "inspect passes through",
			args: []string{"inspect", "Developer access"},
			want: []string{"policy", "inspect", "Developer access"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := policyArgv("claude-1", tt.args); !slices.Equal(got, tt.want) {
				t.Errorf("policyArgv() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSameWorkspaces(t *testing.T) {
	tests := []struct {
		name     string
		recorded []string
		primary  string
		extra    []string
		want     bool
	}{
		{"primary only", []string{"/repo"}, "/repo", nil, true},
		{"same extras", []string{"/repo", "/docs:ro", "/lib"}, "/repo", []string{"/docs:ro", "/lib"}, true},
		{"extra added", []string{"/repo"}, "/repo", []string{"/docs"}, false},
		{"extra dropped", []string{"/repo", "/docs"}, "/repo", nil, false},
		{"read-only flag differs", []string{"/repo", "/docs:ro"}, "/repo", []string{"/docs"}, false},
		{"order differs", []string{"/repo", "/a", "/b"}, "/repo", []string{"/b", "/a"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sameWorkspaces(tt.recorded, tt.primary, tt.extra); got != tt.want {
				t.Errorf("sameWorkspaces(%v, %q, %v) = %v, want %v", tt.recorded, tt.primary, tt.extra, got, tt.want)
			}
		})
	}
}

func TestConfirmRecreate(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"y\n", true},
		{"Y\n", true},
		{"yes\n", true},
		{"n\n", false},
		{"\n", false},
		{"", false},
		{"maybe\n", false},
	}
	for _, tt := range tests {
		t.Run(strconv.Quote(tt.input), func(t *testing.T) {
			var out strings.Builder
			got, err := confirmRecreate(strings.NewReader(tt.input), &out, "claude", "claude-x",
				[]string{"/repo"}, []string{"/repo", "/docs:ro"})
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("confirmRecreate(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestConfirmRecreateShowsBothWorkspaceLists(t *testing.T) {
	var out strings.Builder
	if _, err := confirmRecreate(strings.NewReader("n\n"), &out, "claude", "claude-x",
		[]string{"/repo", "/old"}, []string{"/repo", "/docs:ro"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"claude-x", "/old", "/docs:ro", "[y/N]"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("prompt lacks %q:\n%s", want, out.String())
		}
	}
}

func TestConfirmCreate(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"y\n", true},
		{"Y\n", true},
		{"yes\n", true},
		{"n\n", false},
		{"\n", false},
		{"", false},
		{"maybe\n", false},
	}
	for _, tt := range tests {
		t.Run(strconv.Quote(tt.input), func(t *testing.T) {
			var out strings.Builder
			got, err := confirmCreate(strings.NewReader(tt.input), &out, "claude", "/repo/sub", sbx.Sandbox{}, false)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("confirmCreate(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestConfirmCreatePrompt(t *testing.T) {
	parent := sbx.Sandbox{Name: "claude-repo", Agent: "claude", Workspaces: []string{"/repo"}}

	var with strings.Builder
	if _, err := confirmCreate(strings.NewReader("n\n"), &with, "claude", "/repo/sub", parent, true); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/repo/sub", "claude-repo", "parent directory: /repo\n", "[y/N]"} {
		if !strings.Contains(with.String(), want) {
			t.Errorf("prompt lacks %q:\n%s", want, with.String())
		}
	}

	var without strings.Builder
	if _, err := confirmCreate(strings.NewReader("n\n"), &without, "claude", "/repo/sub", sbx.Sandbox{}, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(without.String(), "parent directory") {
		t.Errorf("prompt names a parent sandbox that does not exist:\n%s", without.String())
	}
}

func TestParentSandbox(t *testing.T) {
	sandboxes := []sbx.Sandbox{
		{Name: "claude-top", Agent: "claude", Workspaces: []string{"/work"}},
		{Name: "claude-repo", Agent: "claude", Workspaces: []string{"/work/repo"}},
		{Name: "codex-repo", Agent: "codex", Workspaces: []string{"/work/repo/sub"}},
		{Name: "claude-sibling", Agent: "claude", Workspaces: []string{"/work/repo-other"}},
		{Name: "claude-mount", Agent: "claude", Workspaces: []string{"/elsewhere", "/work/repo/sub"}},
		{Name: "claude-empty", Agent: "claude"},
	}
	tests := []struct {
		name      string
		workspace string
		want      string
	}{
		{"nearest ancestor wins", "/work/repo/sub/dir", "claude-repo"},
		{"direct parent", "/work/repo/sub", "claude-repo"},
		{"sibling prefix is not a parent", "/work/repo-other-2", "claude-top"},
		{"the workspace itself is not its parent", "/work", ""},
		{"unrelated", "/tmp/x", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parentSandbox(sandboxes, "claude", tt.workspace)
			if ok != (tt.want != "") || got.Name != tt.want {
				t.Errorf("parentSandbox(%q) = %q, %v; want %q", tt.workspace, got.Name, ok, tt.want)
			}
		})
	}
}

func TestRunArgv(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		args []string
		want []string
	}{
		{
			name: "plain attach",
			args: []string{"-p", "hi"},
			want: []string{"run", "--name", "claude-x", "--", "-p", "hi"},
		},
		{
			name: "env goes before the separator",
			env:  []string{"A=1", "B=2"},
			args: []string{"-p", "hi"},
			want: []string{"run", "--name", "claude-x", "--env", "A=1", "--env", "B=2", "--", "-p", "hi"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := runArgv("claude-x", tt.env, tt.args); !slices.Equal(got, tt.want) {
				t.Errorf("runArgv = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestProfileMountInside(t *testing.T) {
	mount, inside := ProfileMount("/r/profile", []string{"/r"})
	if mount != "/r" || !inside {
		t.Errorf("got (%q, %v), want (/r, true)", mount, inside)
	}
}

func TestProfileMountIsTheWorkspace(t *testing.T) {
	if _, inside := ProfileMount("/r", []string{"/r"}); !inside {
		t.Error("profile equal to the workspace should count as inside")
	}
}

func TestProfileMountSiblingPrefix(t *testing.T) {
	if _, inside := ProfileMount("/r-other/profile", []string{"/r"}); inside {
		t.Error("/r-other is not inside /r")
	}
}

func TestProfileMountSkipsReadOnly(t *testing.T) {
	if _, inside := ProfileMount("/r/profile", []string{"/r:ro"}); inside {
		t.Error("a read-only mount cannot be used to rewrite the profile")
	}
}

func TestProfileMountResolvesSymlinks(t *testing.T) {
	// ProfileDir is a real path by contract, and macOS hands out /var as a
	// symlink.
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(tmp, "repo", "profile")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(filepath.Join(tmp, "repo"), link); err != nil {
		t.Fatal(err)
	}
	mount, inside := ProfileMount(profile, []string{link})
	if mount != link || !inside {
		t.Errorf("got (%q, %v), want (%q, true)", mount, inside, link)
	}
}

func TestProfileMountNoProfile(t *testing.T) {
	if _, inside := ProfileMount("", []string{"/r"}); inside {
		t.Error("no profile, nothing to warn about")
	}
}

func TestRemoteControlScript(t *testing.T) {
	rc := &RemoteControl{DropInDir: "/etc/x.d", Suspend: []string{"60-a.json"}}
	dir := t.TempDir()
	live, aside := filepath.Join(dir, "x.d"), filepath.Join(dir, "x.d.suspended")
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"50-keep.json", "60-a.json"} {
		if err := os.WriteFile(filepath.Join(live, f), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	try := func(rc *RemoteControl, on bool) (string, error) {
		// The script is written for the sandbox, where it needs root; here
		// sudo is a pass-through and the directory a temporary one.
		script := "sudo() { \"$@\"; }\n" + strings.ReplaceAll(remoteControlScript(rc, on), "/etc/x.d", live)
		out, err := exec.Command("bash", "-c", script).CombinedOutput()
		return string(out), err
	}
	run := func(on bool) {
		t.Helper()
		if out, err := try(rc, on); err != nil {
			t.Fatalf("script failed: %v: %s", err, out)
		}
	}
	names := func(d string) []string {
		entries, _ := os.ReadDir(d)
		var out []string
		for _, e := range entries {
			out = append(out, e.Name())
		}
		return out
	}

	run(false)
	if got := names(live); !slices.Equal(got, []string{"50-keep.json", "60-a.json"}) {
		t.Fatalf("restoring with nothing set aside changed the drop-ins: %v", got)
	}
	run(true)
	if got := names(live); !slices.Equal(got, []string{"50-keep.json"}) {
		t.Fatalf("live after suspend = %v", got)
	}
	if got := names(aside); !slices.Equal(got, []string{"60-a.json"}) {
		t.Fatalf("aside after suspend = %v", got)
	}
	run(true)
	run(false)
	if got := names(live); !slices.Equal(got, []string{"50-keep.json", "60-a.json"}) {
		t.Fatalf("live after restore = %v", got)
	}
	if got := names(aside); len(got) != 0 {
		t.Fatalf("aside after restore = %v", got)
	}

	// A drop-in the sandbox does not have means the variable it was meant
	// to carry is still in force from somewhere else.
	missing := &RemoteControl{DropInDir: "/etc/x.d", Suspend: []string{"60-a.json", "70-b.json"}}
	out, err := try(missing, true)
	if err == nil {
		t.Fatalf("suspending an absent drop-in succeeded: %s", out)
	}
	if !strings.Contains(out, "70-b.json") || strings.Contains(out, "60-a.json") || !strings.Contains(out, "--recreate") {
		t.Errorf("output = %q, want it to name 70-b.json alone and --recreate", out)
	}
	if got := names(live); !slices.Equal(got, []string{"50-keep.json", "60-a.json"}) {
		t.Errorf("a refused suspend moved drop-ins: live = %v", got)
	}
}

func TestRemoteControlSettingOff(t *testing.T) {
	for out, want := range map[string]bool{
		"false\n": true,
		"true\n":  false,
		"":        false,
		"VALUE\n": false,
	} {
		if got := remoteControlSettingOff([]byte(out)); got != want {
			t.Errorf("remoteControlSettingOff(%q) = %v, want %v", out, got, want)
		}
	}
}

// allStarted makes a step that returns only once n steps are running, so a
// prepareAttach that ran them in turn would never get past the first.
func allStarted(t *testing.T, n int) func() {
	t.Helper()
	var started sync.WaitGroup
	started.Add(n)
	done := make(chan struct{})
	go func() { started.Wait(); close(done) }()
	return func() {
		started.Done()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the steps did not run at the same time")
		}
	}
}

func TestPrepareAttachRunsStepsConcurrently(t *testing.T) {
	wait := allStarted(t, 4)
	preRun := func(serving bool) func(string, string) (bool, error) {
		return func(sandbox, workspace string) (bool, error) {
			if sandbox != "sb" || workspace != "/w" {
				t.Errorf("preRun(%q, %q), want (sb, /w)", sandbox, workspace)
			}
			wait()
			return serving, nil
		}
	}
	background, err := prepareAttach(attachSteps{
		snapshot:      wait,
		remoteControl: func() error { wait(); return nil },
		preRun:        []func(string, string) (bool, error){preRun(false), preRun(true)},
	}, "claude", "sb", "/w")
	if err != nil || !background {
		t.Errorf("got (%v, %v), want (true, nil)", background, err)
	}
}

func TestPrepareAttachWithoutSnapshot(t *testing.T) {
	background, err := prepareAttach(attachSteps{
		remoteControl: func() error { return nil },
	}, "codex", "sb", "/w")
	if err != nil || background {
		t.Errorf("got (%v, %v), want (false, nil)", background, err)
	}
}

func TestPrepareAttachFailsOnlyOnRemoteControl(t *testing.T) {
	failing := func(string, string) (bool, error) { return true, errors.New("hook broke") }
	background, err := prepareAttach(attachSteps{
		remoteControl: func() error { return nil },
		preRun:        []func(string, string) (bool, error){failing},
	}, "claude", "sb", "/w")
	if err != nil || !background {
		t.Errorf("a failed pre-run gave (%v, %v), want (true, nil)", background, err)
	}

	rcErr := errors.New("remote control broke")
	if _, err := prepareAttach(attachSteps{
		remoteControl: func() error { return rcErr },
	}, "claude", "sb", "/w"); !errors.Is(err, rcErr) {
		t.Errorf("err = %v, want the remote control failure", err)
	}
}
