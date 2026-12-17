package hook

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/profile"
)

func TestPrepareScript(t *testing.T) {
	got := prepareScript(profile.Copy{To: ".local/bin/gloss"})
	if want := "mkdir -p /home/agent/.local/bin"; got != want {
		t.Errorf("prepareScript = %q, want %q", got, want)
	}
}

func TestFinishScript(t *testing.T) {
	got := finishScript(profile.Copy{To: ".local/bin/gloss", Mode: "0755"})
	if want := "chmod 0755 /home/agent/.local/bin/gloss"; got != want {
		t.Errorf("finishScript = %q, want %q", got, want)
	}
}

func TestRunScriptExportsContext(t *testing.T) {
	got := runScript(profile.Hook{Run: "echo hi\n"}, "claude", "claude-repo", "/w/it's")
	want := "export SBXWRAP_AGENT=claude\n" +
		"export SBXWRAP_SANDBOX=claude-repo\n" +
		"export SBXWRAP_WORKSPACE='/w/it'\\''s'\n" +
		"echo hi\n"
	if got != want {
		t.Errorf("runScript = %q, want %q", got, want)
	}
}

func TestScriptsQuoteHostileValues(t *testing.T) {
	c := profile.Copy{To: "a b/$(x)'.sh"}
	if got, want := prepareScript(c), "mkdir -p '/home/agent/a b'"; got != want {
		t.Errorf("prepareScript = %q, want %q", got, want)
	}
	if got, want := finishScript(c), `chmod 0644 '/home/agent/a b/$(x)'\''.sh'`; got != want {
		t.Errorf("finishScript = %q, want %q", got, want)
	}
	got := runScript(profile.Hook{}, "claude", "claude-repo", "$(touch /tmp/x)")
	if want := "export SBXWRAP_WORKSPACE='$(touch /tmp/x)'\n"; !strings.Contains(got, want) {
		t.Errorf("runScript = %q, want it to contain %q", got, want)
	}
}

func TestQuote(t *testing.T) {
	cases := map[string]string{
		"":     "''",
		"word": "word",
		"a b":  "'a b'",
		"it's": `'it'\''s'`,
	}
	for in, want := range cases {
		if got := quote(in); got != want {
			t.Errorf("quote(%q) = %q, want %q", in, got, want)
		}
	}
}

// fakeSbx records every sbx interaction in call order.
func fakeSbx(t *testing.T) *[]string {
	t.Helper()
	var calls []string
	origExec, origRun := execIn, run
	t.Cleanup(func() { execIn, run = origExec, origRun })
	execIn = func(sandbox, script string) error {
		calls = append(calls, "exec "+sandbox+": "+script)
		return nil
	}
	run = func(args ...string) error {
		calls = append(calls, "sbx "+strings.Join(args, " "))
		return nil
	}
	return &calls
}

func profileWith(t *testing.T, h profile.Hook) *profile.Profile {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gloss"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &profile.Profile{Dir: dir, Hooks: []profile.Hook{h}}
}

func TestHookCopiesThenRuns(t *testing.T) {
	calls := fakeSbx(t)
	p := profileWith(t, profile.Hook{
		Name: "gloss",
		Copy: []profile.Copy{{From: "gloss", To: ".local/bin/gloss", Mode: "0755"}},
		Run:  "gloss setup",
	})

	fns := PreRun(p, "claude")
	if len(fns) != 1 {
		t.Fatalf("got %d hooks, want 1", len(fns))
	}
	if _, err := fns[0]("claude-repo", "/w"); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"exec claude-repo: mkdir -p /home/agent/.local/bin",
		"sbx cp " + filepath.Join(p.Dir, "gloss") + " claude-repo:/home/agent/.local/bin/gloss",
		"exec claude-repo: chmod 0755 /home/agent/.local/bin/gloss",
		"exec claude-repo: " + runScript(p.Hooks[0], "claude", "claude-repo", "/w"),
	}
	if !slices.Equal(*calls, want) {
		t.Errorf("calls = %q\nwant    %q", *calls, want)
	}
}

func TestHookWithoutRunOnlyCopies(t *testing.T) {
	calls := fakeSbx(t)
	p := profileWith(t, profile.Hook{
		Name: "gloss",
		Copy: []profile.Copy{{From: "gloss", To: "gloss"}},
	})

	if _, err := PreRun(p, "claude")[0]("s", "/w"); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 3 {
		t.Errorf("calls = %q, want mkdir, cp, chmod only", *calls)
	}
}

func TestHookStopsAtFirstFailure(t *testing.T) {
	calls := fakeSbx(t)
	p := profileWith(t, profile.Hook{
		Name: "gloss",
		Copy: []profile.Copy{{From: "missing", To: "gloss"}},
		Run:  "gloss setup",
	})

	_, err := PreRun(p, "claude")[0]("s", "/w")
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "gloss") || !strings.Contains(err.Error(), "missing") {
		t.Errorf("error %q should name the hook and from", err)
	}
	if len(*calls) != 0 {
		t.Errorf("calls = %q, want none", *calls)
	}
}

func TestHookStopsWhenSbxFails(t *testing.T) {
	calls := fakeSbx(t)
	run = func(args ...string) error { return errors.New("boom") }
	p := profileWith(t, profile.Hook{
		Name: "gloss",
		Copy: []profile.Copy{{From: "gloss", To: "gloss"}},
		Run:  "gloss setup",
	})

	if _, err := PreRun(p, "claude")[0]("s", "/w"); err == nil {
		t.Fatal("want an error")
	}
	if len(*calls) != 1 {
		t.Errorf("calls = %q, want only the mkdir before the failed cp", *calls)
	}
}

func TestHookNeverReportsBackground(t *testing.T) {
	fakeSbx(t)
	p := profileWith(t, profile.Hook{Name: "h", Run: "true"})

	bg, err := PreRun(p, "claude")[0]("s", "/w")
	if err != nil || bg {
		t.Errorf("got (%v, %v), want (false, nil)", bg, err)
	}
	p = profileWith(t, profile.Hook{Name: "h", Copy: []profile.Copy{{From: "missing", To: "x"}}})
	if bg, _ := PreRun(p, "claude")[0]("s", "/w"); bg {
		t.Error("background reported on failure")
	}
}

func TestPreRunFiltersByAgent(t *testing.T) {
	p := &profile.Profile{Dir: "/p", Hooks: []profile.Hook{
		{Name: "codex-only", Agents: []string{"codex"}},
		{Name: "all"},
	}}
	if got := len(PreRun(p, "claude")); got != 1 {
		t.Errorf("claude gets %d hooks, want 1", got)
	}
	if got := len(PreRun(p, "codex")); got != 2 {
		t.Errorf("codex gets %d hooks, want 2", got)
	}
}
