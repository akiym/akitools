package secret

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// secretLsOutput mirrors `sbx secret ls --sandbox claude-1 --json` on
// v0.49.2, padded with entries the filter must skip: a global github, a
// github scoped to another sandbox, a service no Spec names, and a custom
// secret.
const secretLsOutput = `{
  "secrets": [
    {"scope": "global", "type": "service", "name": "github", "secret": "(stored)"},
    {"scope": "claude-2", "type": "service", "name": "github", "secret": "(stored)"},
    {"scope": "claude-1", "type": "service", "name": "openai", "secret": "(stored)"},
    {"scope": "claude-1", "type": "service", "name": "github", "secret": "(stored)"}
  ],
  "custom_secrets": [
    {"scope": "claude-1", "targets": ["npm.pkg.github.com"], "env": "NODE_AUTH_TOKEN",
     "placeholder": "sbx-cs-x", "kind": "ref", "source": "op://a/b/c", "refresh": "on-demand"}
  ],
  "shadowed_services": [],
  "env_only_count": 0
}`

// stubs puts a recording sbx and an inert ghtkn on PATH, points
// XDG_CONFIG_HOME at a fresh directory, and returns the stub directory.
// sbx writes its arguments, one per line, to sbx.args (the last call
// wins), prints sbx.out if present, and fails if sbx.exit is present.
func stubs(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	sbxScript := `#!/bin/sh
d=$(dirname "$0")
printf '%s\n' "$@" > "$d/sbx.args"
[ -f "$d/sbx.out" ] && cat "$d/sbx.out"
if [ -f "$d/sbx.exit" ]; then echo 'sbx failed' >&2; exit "$(cat "$d/sbx.exit")"; fi
exit 0
`
	writeFile(t, filepath.Join(dir, "sbx"), sbxScript, 0o755)
	writeFile(t, filepath.Join(dir, "ghtkn"), "#!/bin/sh\nexit 0\n", 0o755)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return dir
}

func writeFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func github(t *testing.T) Spec {
	t.Helper()
	spec, ok := Lookup("github")
	if !ok {
		t.Fatal("Lookup(github) not found")
	}
	return spec
}

func TestLookup(t *testing.T) {
	spec := github(t)
	if spec.Service != "github" || spec.Command == nil {
		t.Errorf("github spec = %+v, want service github with a default command", spec)
	}
	if _, ok := Lookup("nope"); ok {
		t.Error("Lookup(nope) found a spec")
	}
	if !slices.Contains(Names(), "github") {
		t.Errorf("Names() = %v, want github in it", Names())
	}
}

func TestGhtknCommandUsesAbsolutePath(t *testing.T) {
	stubs(t)
	odd := filepath.Join(t.TempDir(), "a b'c")
	if err := os.Mkdir(odd, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(odd, "ghtkn"), "#!/bin/sh\nexit 0\n", 0o755)
	t.Setenv("PATH", odd)
	got, err := ghtknCommand()
	if err != nil {
		t.Fatal(err)
	}
	if want := sbx.ShellQuote(filepath.Join(odd, "ghtkn")) + " get -m 10m"; got != want {
		t.Errorf("ghtknCommand() = %q, want %q", got, want)
	}
}

func TestGhtknCommandMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := ghtknCommand()
	if err == nil || !strings.Contains(err.Error(), "ghtkn not found") || !strings.Contains(err.Error(), "brew install") {
		t.Errorf("err = %v, want a not-found error telling how to install ghtkn", err)
	}
}

func TestSetArgs(t *testing.T) {
	dir := stubs(t)
	ghtkn := "'" + filepath.Join(dir, "ghtkn") + "' get -m 10m"
	tests := []struct {
		name   string
		src    Source
		verify bool
		want   []string
	}{
		{
			name:   "default source",
			verify: true,
			want:   []string{"secret", "set", "github", "--sandbox", "sb", "-f", "--refresh", "10m", "--command", ghtkn},
		},
		{
			name:   "ref resolves on demand by default",
			src:    Source{Ref: "op://a/b/c"},
			verify: true,
			want:   []string{"secret", "set", "github", "--sandbox", "sb", "-f", "--ref", "op://a/b/c", "--refresh", "on-demand"},
		},
		{
			name:   "ref with refresh, unverified",
			src:    Source{Ref: "op://a/b/c", Refresh: "10m"},
			verify: false,
			want:   []string{"secret", "set", "github", "--sandbox", "sb", "-f", "--no-verify", "--ref", "op://a/b/c", "--refresh", "10m"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := setArgs("sb", github(t), tt.src, tt.verify)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("setArgs = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRegisterSavesSource(t *testing.T) {
	dir := stubs(t)
	src := Source{Ref: "op://a/b/c"}
	if err := Register("claude-1", github(t), src); err != nil {
		t.Fatal(err)
	}
	args := readLines(t, filepath.Join(dir, "sbx.args"))
	if !slices.Contains(args, "--ref") || slices.Contains(args, "--no-verify") {
		t.Errorf("sbx args = %q, want a verified --ref registration", args)
	}
	got, err := storedSources("claude-1")
	if err != nil {
		t.Fatal(err)
	}
	if got["github"] != src {
		t.Errorf("stored = %+v, want github → %+v", got, src)
	}
}

func TestRegisterDefaultFailureHintsGhtknAuth(t *testing.T) {
	dir := stubs(t)
	writeFile(t, filepath.Join(dir, "sbx.exit"), "1", 0o644)
	err := Register("claude-1", github(t), Source{})
	if err == nil || !strings.Contains(err.Error(), `run "ghtkn auth"`) {
		t.Fatalf("err = %v, want the ghtkn auth hint", err)
	}
	if got, _ := storedSources("claude-1"); len(got) != 0 {
		t.Errorf("stored = %+v after a failed registration, want nothing", got)
	}
}

func TestRegisterMissingGhtknHasNoAuthHint(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sbx"), "#!/bin/sh\nexit 0\n", 0o755)
	t.Setenv("PATH", dir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	err := Register("claude-1", github(t), Source{})
	if err == nil || !strings.Contains(err.Error(), "ghtkn not found") || strings.Contains(err.Error(), "ghtkn auth") {
		t.Errorf("err = %v, want only the not-found error", err)
	}
}

func TestRegisterStoreFailureSaysItRegistered(t *testing.T) {
	stubs(t)
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sbxwrap", "secrets.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "{not json", 0o644)
	err := Register("claude-1", github(t), Source{Ref: "op://a/b/c"})
	if err == nil || !strings.Contains(err.Error(), "registered github on claude-1") {
		t.Errorf("err = %v, want it to say sbx registered the secret", err)
	}
}

func TestRegisterRefFailureHasNoGhtknHint(t *testing.T) {
	dir := stubs(t)
	writeFile(t, filepath.Join(dir, "sbx.exit"), "1", 0o644)
	err := Register("claude-1", github(t), Source{Ref: "op://a/b/c"})
	if err == nil || strings.Contains(err.Error(), "ghtkn") {
		t.Errorf("err = %v, want a plain sbx error", err)
	}
}

func TestUnregisterDeletesSource(t *testing.T) {
	dir := stubs(t)
	if err := Register("claude-1", github(t), Source{}); err != nil {
		t.Fatal(err)
	}
	if err := Unregister("claude-1", github(t)); err != nil {
		t.Fatal(err)
	}
	want := []string{"secret", "rm", "github", "--sandbox", "claude-1", "-f"}
	if args := readLines(t, filepath.Join(dir, "sbx.args")); !slices.Equal(args, want) {
		t.Errorf("sbx args = %q, want %q", args, want)
	}
	if got, _ := storedSources("claude-1"); len(got) != 0 {
		t.Errorf("stored = %+v after Unregister, want nothing", got)
	}
}

func TestParseRegisteredKeepsOwnScopedKnownServices(t *testing.T) {
	got, err := parseRegistered([]byte(secretLsOutput), "claude-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "github" {
		t.Errorf("parseRegistered = %+v, want only github", got)
	}
}

func TestParseRegisteredNone(t *testing.T) {
	got, err := parseRegistered([]byte(secretLsOutput), "claude-9")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("parseRegistered = %+v, want none", got)
	}
}

func TestRegisteredQueriesTheSandbox(t *testing.T) {
	dir := stubs(t)
	writeFile(t, filepath.Join(dir, "sbx.out"), secretLsOutput, 0o644)
	got, err := Registered("claude-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "github" {
		t.Errorf("Registered = %+v, want only github", got)
	}
	want := []string{"secret", "ls", "--sandbox", "claude-1", "--json"}
	if args := readLines(t, filepath.Join(dir, "sbx.args")); !slices.Equal(args, want) {
		t.Errorf("sbx args = %q, want %q", args, want)
	}
}

// 引き継ぐのは「sbxwrap が登録を記録していて、sbx にも今も残っている」ものだけ。
func TestCarriedNeedsStoreAndSbx(t *testing.T) {
	dir := stubs(t)
	writeFile(t, filepath.Join(dir, "sbx.out"), secretLsOutput, 0o644)

	got, unrecorded, err := Carried("claude-1")
	if err != nil || len(got) != 0 || len(unrecorded) != 1 || unrecorded[0].Name != "github" {
		t.Errorf("Carried with an empty store = %+v, %+v, %v; want none carried and github unrecorded", got, unrecorded, err)
	}

	src := Source{Ref: "op://a/b/c", Refresh: "10m"}
	if err := saveSource("claude-1", "github", src); err != nil {
		t.Fatal(err)
	}
	got, unrecorded, err = Carried("claude-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(unrecorded) != 0 {
		t.Errorf("unrecorded = %+v, want none", unrecorded)
	}
	if len(got) != 1 || got[0].Spec.Name != "github" || got[0].Source != src {
		t.Errorf("Carried = %+v, want github with %+v", got, src)
	}

	if err := saveSource("claude-9", "github", Source{}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := Carried("claude-9"); err != nil || len(got) != 0 {
		t.Errorf("Carried for a sandbox sbx no longer has it on = %+v, %v; want none", got, err)
	}
}

func TestRestoreMovesEntryToTheNewSandbox(t *testing.T) {
	dir := stubs(t)
	src := Source{Ref: "op://a/b/c"}
	if err := saveSource("claude-old", "github", src); err != nil {
		t.Fatal(err)
	}
	if err := Restore("claude-old", "claude-new", Entry{Spec: github(t), Source: src}); err != nil {
		t.Fatal(err)
	}
	args := readLines(t, filepath.Join(dir, "sbx.args"))
	if !slices.Contains(args, "--no-verify") || !slices.Contains(args, "claude-new") {
		t.Errorf("sbx args = %q, want an unverified registration on claude-new", args)
	}
	if got, _ := storedSources("claude-new"); got["github"] != src {
		t.Errorf("claude-new stored = %+v, want github → %+v", got, src)
	}
	if got, _ := storedSources("claude-old"); len(got) != 0 {
		t.Errorf("claude-old stored = %+v, want it moved away", got)
	}
}

// recreate では普通は同じ名前の sandbox ができる。付け替えで entry を消してはいけない。
func TestRestoreSameNameKeepsEntry(t *testing.T) {
	stubs(t)
	src := Source{Ref: "op://a/b/c"}
	if err := saveSource("claude-1", "github", src); err != nil {
		t.Fatal(err)
	}
	if err := Restore("claude-1", "claude-1", Entry{Spec: github(t), Source: src}); err != nil {
		t.Fatal(err)
	}
	if got, _ := storedSources("claude-1"); got["github"] != src {
		t.Errorf("stored = %+v, want github → %+v kept", got, src)
	}
}

func TestRestoreFailureKeepsOldEntry(t *testing.T) {
	dir := stubs(t)
	writeFile(t, filepath.Join(dir, "sbx.exit"), "1", 0o644)
	src := Source{Ref: "op://a/b/c"}
	if err := saveSource("claude-old", "github", src); err != nil {
		t.Fatal(err)
	}
	if err := Restore("claude-old", "claude-new", Entry{Spec: github(t), Source: src}); err == nil {
		t.Fatal("Restore returned nil for a failing sbx")
	}
	if got, _ := storedSources("claude-old"); got["github"] != src {
		t.Errorf("claude-old stored = %+v, want it kept for a retry", got)
	}
}

func TestEntryHint(t *testing.T) {
	spec := Spec{Name: "github"}
	tests := []struct {
		src  Source
		want string
	}{
		{Source{}, "sbxwrap secret github"},
		{Source{Ref: "op://a/b/c"}, "sbxwrap secret github --ref op://a/b/c"},
		{Source{Ref: "op://Personal/GitHub PAT/token"}, "sbxwrap secret github --ref 'op://Personal/GitHub PAT/token'"},
		{Source{Ref: "op://a/b/c", Refresh: "on-demand"}, "sbxwrap secret github --ref op://a/b/c"},
		{Source{Ref: "op://a/b/c", Refresh: "10m"}, "sbxwrap secret github --ref op://a/b/c --refresh 10m"},
	}
	for _, tt := range tests {
		if got := (Entry{Spec: spec, Source: tt.src}).Hint(); got != tt.want {
			t.Errorf("Hint(%+v) = %q, want %q", tt.src, got, tt.want)
		}
	}
}
