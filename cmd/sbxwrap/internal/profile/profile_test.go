package profile

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sbxwrap.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, body string) (*Profile, error) {
	t.Helper()
	dir := t.TempDir()
	writeConfig(t, dir, body)
	return LoadDir(dir)
}

func TestLoadDirMissingIsNoProfile(t *testing.T) {
	p, err := LoadDir(filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Present() {
		t.Error("Present() = true")
	}
	if p.KitsDir() != "" {
		t.Errorf("KitsDir() = %q", p.KitsDir())
	}
}

func TestLoadDirWithoutConfigFails(t *testing.T) {
	if _, err := LoadDir(t.TempDir()); err == nil {
		t.Fatal("expected an error")
	}
}

const specExample = `
[agents.claude]
template = "my-sbx-templates:claude-code"
skills   = "off"
kits     = ["network-custom", "dotfiles", "claude-code"]

[agents.codex]
template = "my-sbx-templates:codex"
kits     = ["network-custom", "dotfiles", "codex-config"]

[agents.opencode]
template = "my-sbx-templates:opencode"
kits     = ["network-custom", "dotfiles", "opencode-config"]

[[templates]]
name       = "my-sbx-templates:claude-code"
target     = "claude-code"
build_args = ["AGENT=claude-code"]
secrets    = ["id=api_key,env=API_KEY"]

[[hooks]]
name   = "gloss"
copy   = [{ from = "bin/gloss", to = ".local/bin/gloss", mode = "0755" }]
run    = '''
"$HOME/.local/bin/gloss" install --global --runtime "$SBXWRAP_AGENT"
cd "$SBXWRAP_WORKSPACE"
git rev-parse --show-toplevel >/dev/null 2>&1 || exit 0
exec "$HOME/.local/bin/gloss" init
'''
`

func TestLoadDirParsesSpecExample(t *testing.T) {
	p, err := load(t, specExample)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Present() {
		t.Error("Present() = false")
	}
	want := Agent{Template: "my-sbx-templates:claude-code", Skills: "off", Kits: []string{"network-custom", "dotfiles", "claude-code"}}
	if !reflect.DeepEqual(p.Agents["claude"], want) {
		t.Errorf("Agents[claude] = %+v", p.Agents["claude"])
	}
	if got := p.Templates[0].Secrets; !reflect.DeepEqual(got, []string{"id=api_key,env=API_KEY"}) {
		t.Errorf("Secrets = %v", got)
	}
	if got, want := p.Hooks[0].Copy[0], (Copy{From: "bin/gloss", To: ".local/bin/gloss", Mode: "0755"}); got != want {
		t.Errorf("Copy[0] = %+v", got)
	}
	if p.KitsDir() != filepath.Join(p.Dir, "kits") {
		t.Errorf("KitsDir() = %q", p.KitsDir())
	}
}

func TestLoadDirRejectsUnknownKeys(t *testing.T) {
	_, err := load(t, "[agents.claude]\ntempalte = \"x\"\n")
	if err == nil || !strings.Contains(err.Error(), "tempalte") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadDirRejects(t *testing.T) {
	cases := map[string]string{
		"skills value":        "[agents.claude]\nskills = \"sometimes\"\n",
		"hook without name":   "[[hooks]]\nrun = \"true\"\n",
		"copy without from":   "[[hooks]]\nname = \"h\"\ncopy = [{ to = \"x\" }]\n",
		"absolute to":         "[[hooks]]\nname = \"h\"\ncopy = [{ from = \"a\", to = \"/etc/x\" }]\n",
		"parent to":           "[[hooks]]\nname = \"h\"\ncopy = [{ from = \"a\", to = \"../x\" }]\n",
		"absolute from":       "[[hooks]]\nname = \"h\"\ncopy = [{ from = \"/etc/passwd\", to = \"x\" }]\n",
		"mode not octal":      "[[hooks]]\nname = \"h\"\ncopy = [{ from = \"a\", to = \"x\", mode = \"rwx\" }]\n",
		"mode digit 9":        "[[hooks]]\nname = \"h\"\ncopy = [{ from = \"a\", to = \"x\", mode = \"0999\" }]\n",
		"kit with slash":      "[agents.claude]\nkits = [\"a/b\"]\n",
		"kit empty":           "[agents.claude]\nkits = [\"\"]\n",
		"kit dot":             "[agents.claude]\nkits = [\".\"]\n",
		"kit dot dot":         "[agents.claude]\nkits = [\"..\"]\n",
		"suspend path":        "[agents.claude]\nremote_control_suspend = [\"../x.json\"]\n",
		"suspend not json":    "[agents.claude]\nremote_control_suspend = [\"x; rm -rf ~\"]\n",
		"to climbing out":     "[[hooks]]\nname = \"h\"\ncopy = [{ from = \"a\", to = \"a/../../x\" }]\n",
		"template no name":    "[[templates]]\ntarget = \"t\"\n",
		"template no target":  "[[templates]]\nname = \"n\"\n",
		"dockerfile absolute": "[[templates]]\nname = \"n\"\ntarget = \"t\"\ndockerfile = \"/etc/Dockerfile\"\n",
		"dockerfile parent":   "[[templates]]\nname = \"n\"\ntarget = \"t\"\ndockerfile = \"docker/../../Dockerfile\"\n",
		"context parent":      "[[templates]]\nname = \"n\"\ntarget = \"t\"\ncontext = \"..\"\n",
		"context absolute":    "[[templates]]\nname = \"n\"\ntarget = \"t\"\ncontext = \"/\"\n",
		"secret src absolute": "[[templates]]\nname = \"n\"\ntarget = \"t\"\nsecrets = [\"id=k,src=/etc/passwd\"]\n",
		"secret src parent":   "[[templates]]\nname = \"n\"\ntarget = \"t\"\nsecrets = [\"id=k,source=../key\"]\n",
		"secret no source":    "[[templates]]\nname = \"n\"\ntarget = \"t\"\nsecrets = [\"id=k\"]\n",
		"hook agent":          "[[hooks]]\nname = \"h\"\nagents = [\"cursor\"]\n",
		"agent name":          "[agents.cursor]\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, body); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestDirPrefersEnv(t *testing.T) {
	t.Setenv("SBXWRAP_PROFILE", "/x")
	if got, err := Dir(); err != nil || got != "/x" {
		t.Fatalf("Dir() = %q, %v", got, err)
	}
	t.Setenv("SBXWRAP_PROFILE", "")
	t.Setenv("XDG_CONFIG_HOME", "/c")
	if got, err := Dir(); err != nil || got != "/c/sbxwrap/profile" {
		t.Fatalf("Dir() = %q, %v", got, err)
	}
}

func TestLoadExplicitMissingIsNoticed(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	t.Setenv("SBXWRAP_PROFILE", missing)
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if p.Present() {
		t.Error("Present() = true")
	}
	if !strings.Contains(p.Notice, missing) {
		t.Errorf("Notice = %q, want it to name %s", p.Notice, missing)
	}
}

func TestLoadDefaultAbsentIsQuiet(t *testing.T) {
	t.Setenv("SBXWRAP_PROFILE", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if p.Present() || p.Notice != "" {
		t.Errorf("Present() = %v, Notice = %q, want no profile and no notice", p.Present(), p.Notice)
	}
}

func TestLoadDanglingSymlinkIsNoticed(t *testing.T) {
	t.Setenv("SBXWRAP_PROFILE", "")
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	if err := os.MkdirAll(filepath.Join(config, "sbxwrap"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(config, "sbxwrap", "profile")
	if err := os.Symlink(filepath.Join(t.TempDir(), "moved"), link); err != nil {
		t.Fatal(err)
	}
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if p.Present() || !strings.Contains(p.Notice, link) {
		t.Errorf("Present() = %v, Notice = %q, want no profile and a notice naming %s", p.Present(), p.Notice, link)
	}
}

func TestLoadRegularFileFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "profile")
	write(t, file, "")
	t.Setenv("SBXWRAP_PROFILE", file)
	if _, err := Load(); err == nil {
		t.Fatal("expected an error")
	}
}

func TestDirIsRealPath(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real")
	writeConfig(t, target, "")
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	p, err := LoadDir(link)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(link)
	if p.Dir != want {
		t.Errorf("Dir = %q, want %q", p.Dir, want)
	}
}

func TestLoadDirRelative(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "")
	write(t, filepath.Join(dir, "bin", "tool"), "x")
	t.Chdir(dir)
	p, err := LoadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(p.Dir) {
		t.Errorf("Dir = %q, want an absolute path", p.Dir)
	}
	if _, err := p.Source(Copy{From: "bin/tool"}); err != nil {
		t.Errorf("Source: %v", err)
	}
}

func TestSourceResolvesInsideSymlinkedProfile(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real")
	writeConfig(t, target, "")
	if err := os.MkdirAll(filepath.Join(target, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(target, "bin", "tool")
	if err := os.WriteFile(tool, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	p, err := LoadDir(link)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Source(Copy{From: "bin/tool"})
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(tool)
	if got != want {
		t.Errorf("Source = %q, want %q", got, want)
	}
}

func TestSourceRejectsEscapes(t *testing.T) {
	root := t.TempDir()
	prof := filepath.Join(root, "prof")
	writeConfig(t, prof, "")
	if err := os.MkdirAll(filepath.Join(prof, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(prof, "bin", "key")); err != nil {
		t.Fatal(err)
	}
	p, err := LoadDir(prof)
	if err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{"bin/key", "../outside"} {
		if _, err := p.Source(Copy{From: from}); err == nil {
			t.Errorf("Source(%q): expected an error", from)
		}
	}
}

func TestSourceMissingFileFails(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "")
	p, err := LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Source(Copy{From: "bin/missing"})
	if err == nil || !strings.Contains(err.Error(), "bin/missing") {
		t.Fatalf("err = %v", err)
	}
}

func TestSourceRejectsDirectory(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "")
	write(t, filepath.Join(dir, "bin", "tool"), "x")
	p, err := LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Source(Copy{From: "bin"})
	if err == nil || !strings.Contains(err.Error(), `"bin"`) || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("err = %v, want one naming bin and asking for a regular file", err)
	}
}

func TestHooksFor(t *testing.T) {
	p, err := load(t, `
[[hooks]]
name = "all"
[[hooks]]
name = "only-claude"
agents = ["claude"]
[[hooks]]
name = "all2"
`)
	if err != nil {
		t.Fatal(err)
	}
	names := func(agent string) []string {
		var out []string
		for _, h := range p.HooksFor(agent) {
			out = append(out, h.Name)
		}
		return out
	}
	if got := names("claude"); !reflect.DeepEqual(got, []string{"all", "only-claude", "all2"}) {
		t.Errorf("claude = %v", got)
	}
	for _, a := range []string{"codex", "opencode"} {
		if got := names(a); !reflect.DeepEqual(got, []string{"all", "all2"}) {
			t.Errorf("%s = %v", a, got)
		}
	}
}

func TestFileModeDefault(t *testing.T) {
	if got := (Copy{}).FileMode(); got != 0o644 {
		t.Errorf("default = %o", got)
	}
	if got := (Copy{Mode: "0755"}).FileMode(); got != 0o755 {
		t.Errorf("0755 = %o", got)
	}
}

func buildProfile(t *testing.T, body string) (*Profile, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prof := filepath.Join(root, "prof")
	writeConfig(t, prof, body)
	for _, dir := range []string{"docker", "img"} {
		if err := os.MkdirAll(filepath.Join(prof, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"docker/Dockerfile", "img/Dockerfile.x", "img/key"} {
		if err := os.WriteFile(filepath.Join(prof, file), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := LoadDir(prof)
	if err != nil {
		t.Fatal(err)
	}
	return p, root
}

func TestBuildResolvesInsideTheProfile(t *testing.T) {
	p, _ := buildProfile(t, `[[templates]]
name = "n:t"
target = "x"
dockerfile = "img/Dockerfile.x"
context = "."
secrets = ["id=a,env=A", "id=k,src=img/key,type=file"]
`)
	b, err := p.Build(p.Templates[0])
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := Build{
		Dockerfile: filepath.Join(p.Dir, "img", "Dockerfile.x"),
		Context:    p.Dir,
		Secrets:    []string{"id=a,env=A", "id=k,src=" + filepath.Join(p.Dir, "img", "key") + ",type=file"},
	}
	if b.Dockerfile != want.Dockerfile || b.Context != want.Context || !slices.Equal(b.Secrets, want.Secrets) {
		t.Errorf("Build = %+v, want %+v", b, want)
	}
}

func TestBuildDefaults(t *testing.T) {
	p, _ := buildProfile(t, "")
	b, err := p.Build(Template{Name: "n:t", Target: "x"})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if b.Dockerfile != filepath.Join(p.Dir, "docker", "Dockerfile") || b.Context != filepath.Join(p.Dir, "docker") {
		t.Errorf("Build = %+v", b)
	}
}

// A profile inside a workspace is the agent's to write, and what a template
// names is read by docker on the host.
func TestBuildRejectsSymlinksOutOfTheProfile(t *testing.T) {
	p, root := buildProfile(t, "")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(p.Dir, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(p.Dir, "img", "link")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]Template{
		"context":            {Context: "out"},
		"dockerfile":         {Dockerfile: "img/link"},
		"dockerfile via dir": {Dockerfile: "out/secret"},
		"secret":             {Secrets: []string{"id=k,src=img/link"}},
		"context is a file":  {Context: "img/key"},
		"dockerfile is dir":  {Dockerfile: "img"},
	}
	for name, tmpl := range cases {
		t.Run(name, func(t *testing.T) {
			tmpl.Name, tmpl.Target = "n:t", "x"
			if b, err := p.Build(tmpl); err == nil {
				t.Errorf("Build = %+v, want an error", b)
			}
		})
	}
}
