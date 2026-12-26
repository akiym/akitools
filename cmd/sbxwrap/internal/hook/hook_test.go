package hook

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/profile"
)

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

func TestRunScriptQuotesHostileValues(t *testing.T) {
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

// fakeCalls records every sbx interaction in call order, and the entries of
// each archive streamed in.
type fakeCalls struct {
	calls   []string
	entries []string
}

func fakeSbx(t *testing.T) *fakeCalls {
	t.Helper()
	f := &fakeCalls{}
	origExec, origStream := execIn, stream
	t.Cleanup(func() { execIn, stream = origExec, origStream })
	execIn = func(sandbox, script string) error {
		f.calls = append(f.calls, "exec "+sandbox+": "+script)
		return nil
	}
	stream = func(stdin io.Reader, _ io.Writer, args ...string) error {
		f.calls = append(f.calls, "sbx "+strings.Join(args, " "))
		tr := tar.NewReader(stdin)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			f.entries = append(f.entries, fmt.Sprintf("%s %04o %s", hdr.Name, hdr.Mode, data))
		}
	}
	return f
}

func profileWith(t *testing.T, hooks ...profile.Hook) *profile.Profile {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gloss"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &profile.Profile{Dir: dir, Hooks: hooks}
}

func TestHookCopiesAndRunsInOneExec(t *testing.T) {
	f := fakeSbx(t)
	p := profileWith(t, profile.Hook{
		Name: "gloss",
		Copy: []profile.Copy{
			{From: "gloss", To: ".local/bin/gloss", Mode: "0755"},
			{From: "gloss", To: "plain"},
		},
		Run: "gloss setup",
	})

	fns := PreRun(p, "claude")
	if len(fns) != 1 {
		t.Fatalf("got %d pre-run functions, want 1", len(fns))
	}
	if _, err := fns[0]("claude-repo", "/w"); err != nil {
		t.Fatal(err)
	}

	script := "exec >&2\ntar -C /home/agent --no-same-owner -xpf - || exit\nexec </dev/null\n" +
		runScript(p.Hooks[0], "claude", "claude-repo", "/w")
	if want := []string{"sbx exec -i claude-repo -- bash -c " + script}; !slices.Equal(f.calls, want) {
		t.Errorf("calls = %q\nwant    %q", f.calls, want)
	}
	if want := []string{".local/bin/gloss 0755 x", "plain 0644 x"}; !slices.Equal(f.entries, want) {
		t.Errorf("entries = %q, want %q", f.entries, want)
	}
}

func TestHookWithoutRunOnlyCopies(t *testing.T) {
	f := fakeSbx(t)
	p := profileWith(t, profile.Hook{
		Name: "gloss",
		Copy: []profile.Copy{{From: "gloss", To: "gloss"}},
	})

	if _, err := PreRun(p, "claude")[0]("s", "/w"); err != nil {
		t.Fatal(err)
	}
	want := []string{"sbx exec -i s -- bash -c exec >&2\ntar -C /home/agent --no-same-owner -xpf - || exit\n"}
	if !slices.Equal(f.calls, want) {
		t.Errorf("calls = %q, want %q", f.calls, want)
	}
}

func TestHookWithoutCopyOnlyRuns(t *testing.T) {
	f := fakeSbx(t)
	p := profileWith(t, profile.Hook{Name: "h", Run: "true"})

	if _, err := PreRun(p, "claude")[0]("s", "/w"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"exec s: " + runScript(p.Hooks[0], "claude", "s", "/w")}; !slices.Equal(f.calls, want) {
		t.Errorf("calls = %q, want %q", f.calls, want)
	}
}

func TestHookStopsAtMissingFrom(t *testing.T) {
	f := fakeSbx(t)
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
	if len(f.calls) != 0 {
		t.Errorf("calls = %q, want none", f.calls)
	}
}

func TestFailedHookDoesNotStopLaterHooks(t *testing.T) {
	f := fakeSbx(t)
	p := profileWith(t,
		profile.Hook{Name: "first", Copy: []profile.Copy{{From: "missing", To: "x"}}},
		profile.Hook{Name: "second", Run: "true"},
	)

	bg, err := PreRun(p, "claude")[0]("s", "/w")
	if err == nil || !strings.Contains(err.Error(), "hook first") {
		t.Errorf("err = %v, want it to name the failed hook", err)
	}
	if bg {
		t.Error("background reported")
	}
	if len(f.calls) != 1 || !strings.HasPrefix(f.calls[0], "exec s: ") {
		t.Errorf("calls = %q, want the second hook's script", f.calls)
	}
}

func TestHooksRunInOrder(t *testing.T) {
	f := fakeSbx(t)
	p := profileWith(t,
		profile.Hook{Name: "a", Run: "echo a"},
		profile.Hook{Name: "b", Run: "echo b"},
	)

	if _, err := PreRun(p, "claude")[0]("s", "/w"); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 2 || !strings.HasSuffix(f.calls[0], "echo a") || !strings.HasSuffix(f.calls[1], "echo b") {
		t.Errorf("calls = %q, want a then b", f.calls)
	}
}

func TestPreRunFiltersByAgent(t *testing.T) {
	f := fakeSbx(t)
	p := &profile.Profile{Dir: "/p", Hooks: []profile.Hook{
		{Name: "codex-only", Agents: []string{"codex"}, Run: "true"},
	}}
	if got := len(PreRun(p, "claude")); got != 0 {
		t.Errorf("claude gets %d pre-run functions, want 0", got)
	}
	p.Hooks = append(p.Hooks, profile.Hook{Name: "all", Run: "true"})
	for agent, want := range map[string]int{"claude": 1, "codex": 2} {
		f.calls = nil
		if _, err := PreRun(p, agent)[0]("s", "/w"); err != nil {
			t.Fatal(err)
		}
		if len(f.calls) != want {
			t.Errorf("%s runs %d hooks, want %d", agent, len(f.calls), want)
		}
	}
}

// The script is run for real against a scratch home: what tar does with the
// archive is the part no fake can vouch for.
func TestHookScriptExtractsAndRuns(t *testing.T) {
	for _, tool := range []string{"bash", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	p := profileWith(t)
	h := profile.Hook{
		Copy: []profile.Copy{
			{From: "gloss", To: "new/dir/gloss", Mode: "0755"},
			{From: "gloss", To: "missing/parent/gloss"},
		},
		Run: `cat; echo ran > "$HOME/ran"`,
	}
	archive, err := copyArchive(p, h.Copy)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "new/dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(home, "new/dir/gloss")
	if err := os.WriteFile(stale, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	script := strings.ReplaceAll(hookScript(h, "claude", "s", "/w"), "/home/agent", home)
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "HOME="+home)
	// Trailing bytes stand for whatever the stream carries past the archive.
	cmd.Stdin = io.MultiReader(archive, strings.NewReader("leftover"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if strings.Contains(string(out), "leftover") {
		t.Errorf("the hook's script read the archive stream: %q", out)
	}

	info, err := os.Stat(stale)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(stale); string(data) != "x" || info.Mode().Perm() != 0o755 {
		t.Errorf("extracted %q with mode %v, want x with 0755", data, info.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(home, "missing/parent/gloss")); err != nil {
		t.Errorf("a missing parent directory was not created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "ran")); err != nil {
		t.Errorf("the hook's script did not run: %v", err)
	}
}
