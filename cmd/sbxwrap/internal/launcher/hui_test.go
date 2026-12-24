package launcher

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeSbx puts an sbx on PATH that logs its arguments and answers `ls` with
// the given listing, plus a huictl for the preflight.
func fakeSbx(t *testing.T, listing string) (log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "log")
	script := "#!/bin/sh\necho \"$@\" >> '" + log + "'\ncase \"$1 $2\" in\n'ls --json') cat <<'EOF'\n" + listing + "\nEOF\n;;\n'policy ls') echo '{\"rules\":[]}' ;;\nesac\n"
	for name, body := range map[string]string{"sbx": script, "huictl": "#!/bin/sh\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HUI_PANE", "11111111-2222-3333-4444-555555555555")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return log
}

func TestResolveHuiTargets(t *testing.T) {
	web, mounted, never := resolved(t, t.TempDir()), resolved(t, t.TempDir()), resolved(t, t.TempDir())
	fakeSbx(t, `[{"name":"claude-web","agent":"claude","status":"stopped","workspaces":["`+web+`","`+mounted+`"]},
		{"name":"codex-never","agent":"codex","status":"running","workspaces":["`+never+`"]}]`)

	got, err := resolveHuiTargets("/w", []string{web + "," + web})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/w", web}; !slices.Equal(got, want) {
		t.Errorf("resolveHuiTargets() = %v, want %v", got, want)
	}
	for name, dir := range map[string]string{
		"a directory another sandbox only mounts": mounted,
		"another agent's directory":               never,
		"a missing directory":                     filepath.Join(web, "nope"),
	} {
		if _, err := resolveHuiTargets("/w", []string{dir}); err == nil || !strings.Contains(err.Error(), "--hui-allow") {
			t.Errorf("%s: error = %v, want one naming --hui-allow", name, err)
		}
	}

	t.Setenv("HUI_PANE", "")
	if _, err := resolveHuiTargets("/w", nil); err == nil {
		t.Error("resolveHuiTargets should fail outside a hui pane")
	}
}

// Nothing may be created: that is the whole point of the flag.
func TestExistingRefusesToCreate(t *testing.T) {
	log := fakeSbx(t, "[]")
	t.Chdir(t.TempDir())
	for _, branch := range []string{"", "feat-x"} {
		err := run(Agent{Name: "claude"}, Options{Existing: true, Worktree: branch}, nil)
		if err == nil || !strings.Contains(err.Error(), "has no claude sandbox") {
			t.Errorf("worktree %q: error = %v", branch, err)
		}
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(calls), "create") {
		t.Errorf("sbx was called with:\n%s", calls)
	}
}

func TestStartHuiOpensAndClosesThePort(t *testing.T) {
	log := fakeSbx(t, "[]")
	stop, err := startHui("claude", "claude-w", "/w", []string{"/w"})
	if err != nil {
		t.Fatal(err)
	}
	stop()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(data)
	allow := strings.Index(calls, "policy allow network --sandbox claude-w localhost:525")
	seed := strings.Index(calls, "exec claude-w -- bash -c")
	remove := strings.Index(calls, "policy rm network --sandbox claude-w --resource localhost:525")
	if allow < 0 || seed < allow || remove < seed {
		t.Errorf("want the port allowed, the client seeded, then the rule removed; sbx was called with:\n%s", calls)
	}
}
