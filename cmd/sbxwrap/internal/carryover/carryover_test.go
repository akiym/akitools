package carryover

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExcludesListsKitHomeFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "kits", "claude-code", "files", "home", ".claude", "keybindings.json"), "{}")
	writeFile(t, filepath.Join(root, "kits", "dotfiles", "files", "home", ".claude", "CLAUDE.md"), "x")
	writeFile(t, filepath.Join(root, "kits", "dotfiles", "files", "home", ".config", "git", "ignore"), "x")
	if err := os.MkdirAll(filepath.Join(root, "kits", "network-custom"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := Excludes(root, []string{"network-custom", "dotfiles", "claude-code"}, []string{".claude/skills"})
	if err != nil {
		t.Fatalf("Excludes: %v", err)
	}
	want := []string{
		".claude/CLAUDE.md",
		".claude/keybindings.json",
		".claude/skills",
		".config/git/ignore",
	}
	if !slices.Equal(got, want) {
		t.Errorf("Excludes() = %v, want %v", got, want)
	}
}

// saveScript is run by bash inside the sandbox; running it here against a
// fake home checks the tar invocation itself. GNU tar only: that is what the
// sandbox has, and bsdtar matches --exclude differently.
func TestSaveScriptArchivesRootsWithoutExcludes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the script targets the sandbox's GNU tar")
	}
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".claude", "history.jsonl"), "h")
	writeFile(t, filepath.Join(home, ".claude", "settings.json"), "s")
	writeFile(t, filepath.Join(home, ".claude", "projects", "lost+found", "x"), "x")
	writeFile(t, filepath.Join(home, ".claude", "projects", "p", "s.jsonl"), "s")
	writeFile(t, filepath.Join(home, ".claude", "policy-limits.json.stamp.json"), "s")
	writeFile(t, filepath.Join(home, ".claude", "projects", "p", ".claude", "settings.json"), "deep")
	writeFile(t, filepath.Join(home, ".codex", "x-locks", "a"), "l")
	writeFile(t, filepath.Join(home, ".codex", "logs_1.sqlite-wal"), "l")
	writeFile(t, filepath.Join(home, ".codex", "sessions", "keep"), "k")
	writeFile(t, filepath.Join(home, ".codex", "sessions", "a-locks"), "deep lock")
	writeFile(t, filepath.Join(home, ".other"), "o")

	script := saveScript(home,
		[]string{".claude", ".codex"},
		[]string{".claude/settings.json", ".claude/policy-limits.json*", ".codex/*-locks", ".codex/logs_*.sqlite*"})
	out, err := exec.Command("bash", "-c", script).Output()
	if err != nil {
		t.Fatalf("save script: %v", err)
	}
	list := exec.Command("tar", "-tf", "-")
	list.Stdin = bytes.NewReader(out)
	names, err := list.Output()
	if err != nil {
		t.Fatalf("tar -t: %v", err)
	}
	got := strings.Fields(string(names))
	slices.Sort(got)
	want := []string{
		".claude/",
		".claude/history.jsonl",
		".claude/projects/",
		".claude/projects/p/",
		".claude/projects/p/.claude/",
		".claude/projects/p/.claude/settings.json",
		".claude/projects/p/s.jsonl",
		".codex/",
		".codex/sessions/",
		".codex/sessions/a-locks",
		".codex/sessions/keep",
	}
	if !slices.Equal(got, want) {
		t.Errorf("archived %v, want %v", got, want)
	}
}

func TestSaveScriptToleratesFilesChangingWhileRead(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the script targets the sandbox's GNU tar")
	}
	// Only the exit-status mapping is under test, so a fake tar stands in
	// for the real one racing a writer.
	bin := t.TempDir()
	for status, wantFail := range map[string]bool{"1": false, "2": true} {
		writeFile(t, filepath.Join(bin, "tar"), "#!/bin/sh\necho data\nexit "+status+"\n")
		if err := os.Chmod(filepath.Join(bin, "tar"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-c", saveScript(t.TempDir(), nil, nil))
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		out, err := cmd.Output()
		if (err != nil) != wantFail {
			t.Errorf("tar status %s: err = %v, want failure %v", status, err, wantFail)
		}
		if string(out) != "data\n" {
			t.Errorf("tar status %s: stdout = %q, want only the tar stream", status, out)
		}
	}
}

func TestSaveScriptWithNoRootsYieldsAnEmptyArchive(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the script targets the sandbox's GNU tar")
	}
	out, err := exec.Command("bash", "-c", saveScript(t.TempDir(), []string{".codex"}, nil)).Output()
	if err != nil {
		t.Fatalf("save script: %v", err)
	}
	list := exec.Command("tar", "-tf", "-")
	list.Stdin = bytes.NewReader(out)
	names, err := list.Output()
	if err != nil {
		t.Fatalf("tar -t: %v", err)
	}
	if len(strings.TrimSpace(string(names))) != 0 {
		t.Errorf("archive lists %q, want nothing", names)
	}
}

// fakeSbx は PATH 上に偽の sbx を置く。引数は1回の呼び出しごとに1行
// (空白区切り) で argsFile に追記し、`exec -i` なら stdin を stdinFile に
// 書き、それ以外は stdout を出す。stdout は引数に claude.json を含む
// 呼び出しなら jsonOut、sandbox-persistent を含むなら argsFile と同じ
// ディレクトリの persistent.out (無ければ空)、それ以外なら tarOut。
func fakeSbx(t *testing.T, tarOut, jsonOut string, exitCode int) (argsFile, stdinFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	stdinFile = filepath.Join(dir, "stdin")
	writeFile(t, filepath.Join(dir, "tar.out"), tarOut)
	writeFile(t, filepath.Join(dir, "json.out"), jsonOut)
	script := "#!/bin/sh\n" +
		"echo \"$*\" >> " + argsFile + "\n" +
		"if [ \"$1 $2\" = \"exec -i\" ]; then cat > " + stdinFile + "; exit " + strconv.Itoa(exitCode) + "; fi\n" +
		"case \"$*\" in *claude.json*) cat " + filepath.Join(dir, "json.out") + ";; " +
		"*sandbox-persistent*) cat " + filepath.Join(dir, "persistent.out") + " 2>/dev/null;; *) cat " + filepath.Join(dir, "tar.out") + ";; esac\n" +
		"exit " + strconv.Itoa(exitCode) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return argsFile, stdinFile
}

var stamp = time.Date(2026, 10, 11, 9, 8, 7, 0, time.UTC)

func TestSaveWritesTarAndClaudeJSON(t *testing.T) {
	fakeSbx(t, "TARDATA", `{"a":1}`, 0)
	dir := filepath.Join(t.TempDir(), "carryover")

	snap, err := Save(Origin{Agent: "claude", Sandbox: "claude-x", Workspace: "/w/x"}, []string{".claude"}, []string{"lost+found"}, dir, stamp)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if want := filepath.Join(dir, "claude-x-20261011-090807.tar"); snap.Tar != want {
		t.Errorf("Tar = %q, want %q", snap.Tar, want)
	}
	if want := filepath.Join(dir, "claude-x-20261011-090807.claude.json"); snap.ClaudeJSON != want {
		t.Errorf("ClaudeJSON = %q, want %q", snap.ClaudeJSON, want)
	}
	if got, _ := os.ReadFile(snap.Tar); string(got) != "TARDATA" {
		t.Errorf("tar content = %q", got)
	}
	if got, _ := os.ReadFile(snap.ClaudeJSON); string(got) != `{"a":1}` {
		t.Errorf("claude.json content = %q", got)
	}
	if snap.Persistent != "" {
		t.Errorf("Persistent = %q, want empty for an empty file", snap.Persistent)
	}
}

func TestSaveWritesPersistentEnv(t *testing.T) {
	argsFile, _ := fakeSbx(t, "TARDATA", "", 0)
	writeFile(t, filepath.Join(filepath.Dir(argsFile), "persistent.out"), "export A=1\n")
	dir := t.TempDir()

	snap, err := Save(Origin{Agent: "codex", Sandbox: "codex-x", Workspace: "/w/x"}, []string{".codex"}, nil, dir, stamp)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if want := filepath.Join(dir, "codex-x-20261011-090807.persistent.sh"); snap.Persistent != want {
		t.Errorf("Persistent = %q, want %q", snap.Persistent, want)
	}
	if got, _ := os.ReadFile(snap.Persistent); string(got) != "export A=1\n" {
		t.Errorf("persistent content = %q", got)
	}
}

func TestSaveWithoutClaudeJSON(t *testing.T) {
	fakeSbx(t, "TARDATA", "", 0)
	dir := t.TempDir()

	snap, err := Save(Origin{Agent: "codex", Sandbox: "codex-x", Workspace: "/w/x"}, []string{".codex"}, nil, dir, stamp)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if snap.ClaudeJSON != "" {
		t.Errorf("ClaudeJSON = %q, want empty", snap.ClaudeJSON)
	}
	var names []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{"codex-x-20261011-090807.meta.json", "codex-x-20261011-090807.tar"}; !slices.Equal(names, want) {
		t.Errorf("dir holds %v, want %v", names, want)
	}
}

func TestSaveFailureLeavesNoFiles(t *testing.T) {
	fakeSbx(t, "", "", 1)
	dir := t.TempDir()

	if _, err := Save(Origin{Agent: "claude", Sandbox: "claude-x", Workspace: "/w/x"}, []string{".claude"}, nil, dir, stamp); err == nil {
		t.Fatal("Save returned nil for a failing sbx")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("dir holds %v after a failed save", entries)
	}
}

func TestRestoreHomeStreamsTheTar(t *testing.T) {
	argsFile, stdinFile := fakeSbx(t, "", "", 0)
	tarPath := filepath.Join(t.TempDir(), "x.tar")
	writeFile(t, tarPath, "TARDATA")

	if err := RestoreHome("claude-x", tarPath); err != nil {
		t.Fatalf("RestoreHome: %v", err)
	}
	if got, _ := os.ReadFile(stdinFile); string(got) != "TARDATA" {
		t.Errorf("stdin = %q, want the tar", got)
	}
	if got, _ := os.ReadFile(argsFile); string(got) != "exec -i claude-x -- tar -C /home/agent -xpf -\n" {
		t.Errorf("args = %q", got)
	}
}

func TestRestoreHomeReportsFailure(t *testing.T) {
	fakeSbx(t, "", "", 1)
	tarPath := filepath.Join(t.TempDir(), "x.tar")
	writeFile(t, tarPath, "TARDATA")

	if err := RestoreHome("claude-x", tarPath); err == nil {
		t.Fatal("RestoreHome returned nil for a failing sbx")
	}
}
