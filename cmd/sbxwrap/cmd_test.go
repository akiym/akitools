package sbxwrap

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/assets"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/launcher"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/profile"
)

func TestSplitArgs(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		flags wrapFlags
		rest  []string
	}{
		{
			name: "empty",
		},
		{
			name: "agent args only",
			args: []string{"-p", "hello", "--model", "opus"},
			rest: []string{"-p", "hello", "--model", "opus"},
		},
		{
			name:  "equals form",
			args:  []string{"--workspaces=../other,../docs:ro"},
			flags: wrapFlags{workspaces: []string{"../other,../docs:ro"}},
		},
		{
			name:  "separate value form",
			args:  []string{"--workspaces", "../other"},
			flags: wrapFlags{workspaces: []string{"../other"}},
		},
		{
			name:  "recreate",
			args:  []string{"--recreate", "-p", "hi"},
			flags: wrapFlags{recreate: true},
			rest:  []string{"-p", "hi"},
		},
		{
			name:  "sync-dotfiles",
			args:  []string{"--sync-dotfiles", "-p", "hi"},
			flags: wrapFlags{syncDotfiles: true},
			rest:  []string{"-p", "hi"},
		},
		{
			name:  "repeated and interleaved with agent args",
			args:  []string{"--workspaces", "../a", "-p", "hi", "--recreate", "--workspaces=../b:ro"},
			flags: wrapFlags{workspaces: []string{"../a", "../b:ro"}, recreate: true},
			rest:  []string{"-p", "hi"},
		},
		{
			name:  "double dash stops extraction and passes through",
			args:  []string{"--workspaces=../a", "--", "--workspaces=../b", "--recreate"},
			flags: wrapFlags{workspaces: []string{"../a"}},
			rest:  []string{"--", "--workspaces=../b", "--recreate"},
		},
		{
			name:  "worktree equals form",
			args:  []string{"--worktree=feat-x"},
			flags: wrapFlags{worktree: "feat-x"},
		},
		{
			name:  "worktree separate value form",
			args:  []string{"--worktree", "feat-x", "-p", "hello"},
			flags: wrapFlags{worktree: "feat-x"},
			rest:  []string{"-p", "hello"},
		},
		{
			name:  "no-prompt equals form",
			args:  []string{"--no-prompt=deny", "-p", "hi"},
			flags: wrapFlags{noPrompt: "deny", noPromptSet: true},
			rest:  []string{"-p", "hi"},
		},
		{
			name:  "no-prompt separate value form",
			args:  []string{"-p", "hi", "--no-prompt", "allow"},
			flags: wrapFlags{noPrompt: "allow", noPromptSet: true},
			rest:  []string{"-p", "hi"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			flags, rest, err := splitArgs(tt.args)
			if err != nil {
				t.Fatalf("splitArgs: %v", err)
			}
			if !slices.Equal(flags.workspaces, tt.flags.workspaces) {
				t.Errorf("workspaces = %v, want %v", flags.workspaces, tt.flags.workspaces)
			}
			if flags.recreate != tt.flags.recreate {
				t.Errorf("recreate = %v, want %v", flags.recreate, tt.flags.recreate)
			}
			if flags.syncDotfiles != tt.flags.syncDotfiles {
				t.Errorf("syncDotfiles = %v, want %v", flags.syncDotfiles, tt.flags.syncDotfiles)
			}
			if flags.worktree != tt.flags.worktree {
				t.Errorf("worktree = %v, want %v", flags.worktree, tt.flags.worktree)
			}
			if flags.noPrompt != tt.flags.noPrompt || flags.noPromptSet != tt.flags.noPromptSet {
				t.Errorf("noPrompt = %q (set %v), want %q (set %v)",
					flags.noPrompt, flags.noPromptSet, tt.flags.noPrompt, tt.flags.noPromptSet)
			}
			if !slices.Equal(rest, tt.rest) {
				t.Errorf("rest = %v, want %v", rest, tt.rest)
			}
		})
	}
}

func TestSplitArgsRejectsMissingValue(t *testing.T) {
	if _, _, err := splitArgs([]string{"--workspaces"}); err == nil {
		t.Fatal("splitArgs should fail when --workspaces has no value")
	}
}

func TestSplitArgsRejectsMissingWorktreeValue(t *testing.T) {
	if _, _, err := splitArgs([]string{"--worktree"}); err == nil {
		t.Fatal("splitArgs should fail when --worktree has no value")
	}
}

// TestCoreAgentSpecs pins the built-in definitions as they stand before a
// profile is layered on: nothing personal (no template, no skills mode, no
// profile kit) and only the IDE bridge as a pre-run hook.
func TestCoreAgentSpecs(t *testing.T) {
	want := map[string]struct {
		kits   []string
		preRun int
	}{
		"claude":   {[]string{"network-balanced", "network-ai-services-claude", "sbxwrap-claude"}, 1},
		"codex":    {[]string{"network-balanced", "network-ai-services-codex"}, 0},
		"opencode": {[]string{"network-balanced"}, 0},
	}
	specs := agentSpecs()
	if len(specs) != len(want) {
		t.Fatalf("agentSpecs has %d entries, want %d", len(specs), len(want))
	}
	for _, spec := range specs {
		a := spec.agent
		w, ok := want[a.Name]
		if !ok {
			t.Errorf("unexpected agent %q", a.Name)
			continue
		}
		if !slices.Equal(a.Kits, w.kits) {
			t.Errorf("%s: Kits = %v, want %v", a.Name, a.Kits, w.kits)
		}
		if len(a.PreRun) != w.preRun {
			t.Errorf("%s: len(PreRun) = %d, want %d", a.Name, len(a.PreRun), w.preRun)
		}
		if a.Template != "" || a.Skills != "" {
			t.Errorf("%s: Template, Skills = %q, %q, want both empty", a.Name, a.Template, a.Skills)
		}
	}
}

func TestCoreKitsAreEmbedded(t *testing.T) {
	core, err := assets.CoreKits()
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range agentSpecs() {
		for _, k := range spec.agent.Kits {
			if !slices.Contains(core, k) {
				t.Errorf("%s: kit %q is not embedded (CoreKits = %v)", spec.agent.Name, k, core)
			}
		}
	}
}

// 更新コマンドはagentごとに違う (opencodeだけ upgrade) ので、Dockerfile の
// 各stageと同じものが全specに入っていることを固定する。空のspecがあると
// `sbxwrap update` がそのagentを黙って飛ばす。
func TestAgentSpecsUpdateCommand(t *testing.T) {
	want := map[string][]string{
		"claude":   {"claude", "update"},
		"codex":    {"env", "SBX_ALLOW_NPM=1", "codex", "update"},
		"opencode": {"opencode", "upgrade"},
	}
	specs := agentSpecs()
	if len(specs) != len(want) {
		t.Fatalf("agentSpecs has %d entries, want %d", len(specs), len(want))
	}
	for _, spec := range specs {
		if got := spec.agent.UpdateCommand; !reflect.DeepEqual(got, want[spec.agent.Name]) {
			t.Errorf("%s UpdateCommand = %v, want %v", spec.agent.Name, got, want[spec.agent.Name])
		}
	}
}

func TestAgentSpecsResumeArgs(t *testing.T) {
	want := map[string]map[string][]string{
		"claude":   nil,
		"codex":    {"": {"resume"}, "abc": {"resume", "abc"}},
		"opencode": {"": {"-c"}, "abc": {"-s", "abc"}},
	}
	specs := agentSpecs()
	if len(specs) != len(want) {
		t.Fatalf("agentSpecs has %d entries, want %d", len(specs), len(want))
	}
	for _, spec := range specs {
		name, fn := spec.agent.Name, spec.agent.ResumeArgs
		cases := want[name]
		if cases == nil {
			if fn != nil {
				t.Errorf("%s ResumeArgs is set, want nil", name)
			}
			continue
		}
		if fn == nil {
			t.Fatalf("%s ResumeArgs is nil", name)
		}
		for id, w := range cases {
			if got := fn(id); !reflect.DeepEqual(got, w) {
				t.Errorf("%s ResumeArgs(%q) = %v, want %v", name, id, got, w)
			}
		}
	}
}

func TestAgentArgs(t *testing.T) {
	byName := map[string]launcher.Agent{}
	for _, spec := range agentSpecs() {
		byName[spec.agent.Name] = spec.agent
	}
	tests := []struct {
		name    string
		agent   string
		rest    []string
		want    []string
		wantErr bool
	}{
		{"claude passes -r through", "claude", []string{"-r", "abc"}, []string{"-r", "abc"}, false},
		{"codex with id", "codex", []string{"-m", "o3", "-r", "abc"}, []string{"resume", "abc", "-m", "o3"}, false},
		{"opencode without id", "opencode", []string{"-r"}, []string{"-c"}, false},
		{"codex duplicate", "codex", []string{"-r", "-r"}, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := agentArgs(byName[tt.agent], tt.rest)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAgentCommandHelpMentionsResume(t *testing.T) {
	for _, spec := range agentSpecs() {
		long := agentCommand(spec.short, spec.agent).Long
		want := spec.agent.ResumeArgs != nil
		if got := strings.Contains(long, "--resume"); got != want {
			t.Errorf("%s help mentions --resume = %v, want %v", spec.agent.Name, got, want)
		}
	}
}

// fakeSbx puts a stub sbx on PATH that answers `sbx ls --json` with the
// given JSON, isolating currentSandbox from the real CLI.
func fakeSbx(t *testing.T, json string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = ls ] || { echo \"unexpected: $*\" >&2; exit 64; }\ncat <<'EOF'\n" + json + "\nEOF\n"
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	origPath := os.Getenv("PATH")
	t.Setenv("PATH", dir+":"+origPath)
}

// JSON順 (codexが先) ではなくagentSpecs順 (claudeが先) が勝つことを
// 固定する。ここが崩れると、複数agentのsandboxを持つworkspaceで
// execの対象が入れ替わる。
func TestCurrentSandboxPrefersAgentSpecsOrder(t *testing.T) {
	ws := t.TempDir()
	t.Chdir(ws)
	resolved, err := filepath.EvalSymlinks(ws)
	if err != nil {
		t.Fatal(err)
	}
	fakeSbx(t, fmt.Sprintf(
		`[{"name":"codex-1","agent":"codex","workspaces":[%q]},{"name":"claude-1","agent":"claude","workspaces":[%q,"/elsewhere"]}]`,
		resolved, resolved))

	name, err := currentSandbox()
	if err != nil {
		t.Fatalf("currentSandbox: %v", err)
	}
	if name != "claude-1" {
		t.Errorf("name = %q, want claude-1", name)
	}
}

func TestCurrentSandboxEmptyWhenNoneExists(t *testing.T) {
	t.Chdir(t.TempDir())
	fakeSbx(t, `[]`)

	name, err := currentSandbox()
	if err != nil {
		t.Fatalf("currentSandbox: %v", err)
	}
	if name != "" {
		t.Errorf("name = %q, want empty", name)
	}
}

// exec と違い update は first-match で止めない: 同じdirにclaudeと
// codexのsandboxがあれば両方を、agentSpecs順で返す。
func TestCurrentSandboxesCollectsEveryAgent(t *testing.T) {
	ws := t.TempDir()
	t.Chdir(ws)
	resolved, err := filepath.EvalSymlinks(ws)
	if err != nil {
		t.Fatal(err)
	}
	fakeSbx(t, fmt.Sprintf(
		`[{"name":"codex-1","agent":"codex","workspaces":[%q]},{"name":"claude-other","agent":"claude","workspaces":["/elsewhere"]},{"name":"claude-1","agent":"claude","workspaces":[%q]}]`,
		resolved, resolved))

	targets, err := currentSandboxes()
	if err != nil {
		t.Fatalf("currentSandboxes: %v", err)
	}
	var got []string
	for _, tg := range targets {
		got = append(got, tg.agent.Name+"="+tg.name)
	}
	want := []string{"claude=claude-1", "codex=codex-1"}
	if !slices.Equal(got, want) {
		t.Errorf("targets = %v, want %v", got, want)
	}
}

// secondary workspace からでも見つかること (SelectSandbox の any-position
// フォールバックに乗っている)。
func TestCurrentSandboxesFindsSecondaryWorkspace(t *testing.T) {
	ws := t.TempDir()
	t.Chdir(ws)
	resolved, err := filepath.EvalSymlinks(ws)
	if err != nil {
		t.Fatal(err)
	}
	fakeSbx(t, fmt.Sprintf(
		`[{"name":"opencode-1","agent":"opencode","workspaces":["/primary",%q]}]`,
		resolved))

	targets, err := currentSandboxes()
	if err != nil {
		t.Fatalf("currentSandboxes: %v", err)
	}
	if len(targets) != 1 || targets[0].name != "opencode-1" || targets[0].agent.Name != "opencode" {
		t.Errorf("targets = %+v, want one opencode-1", targets)
	}
}

func TestCurrentSandboxesEmptyWhenNoneExists(t *testing.T) {
	t.Chdir(t.TempDir())
	fakeSbx(t, `[]`)

	targets, err := currentSandboxes()
	if err != nil {
		t.Fatalf("currentSandboxes: %v", err)
	}
	if len(targets) != 0 {
		t.Errorf("targets = %+v, want none", targets)
	}
}

func TestUpdateCommandIsRegistered(t *testing.T) {
	cmd := updateCommand()
	if cmd.Name() != "update" {
		t.Fatalf("Name = %q, want update", cmd.Name())
	}
	if cmd.Args == nil {
		t.Error("update must reject positional arguments (cobra.NoArgs); it takes no agent name")
	}
}

func TestExecCommandDisablesFlagParsing(t *testing.T) {
	cmd := execCommand()
	if cmd.Name() != "exec" {
		t.Fatalf("Name = %q, want exec", cmd.Name())
	}
	if !cmd.DisableFlagParsing {
		t.Error("DisableFlagParsing must be true so every argument reaches the sandbox command untouched")
	}
}

func TestPolicyCommandDisablesFlagParsing(t *testing.T) {
	cmd := policyCommand()
	if cmd.Name() != "policy" {
		t.Fatalf("Name = %q, want policy", cmd.Name())
	}
	if !cmd.DisableFlagParsing {
		t.Error("DisableFlagParsing must be true so sbx policy's own flags (--json, --resource, ...) reach sbx untouched")
	}
}

// 退避対象の除外は sbx・image 管理のファイルを古い版で上書きしないための
// もので、抜けると recreate 後に古い skills や認証設定が戻ってくる。
func TestAgentSpecsCarryOver(t *testing.T) {
	want := map[string]struct {
		paths    []string
		excludes []string
	}{
		"claude": {
			paths:    []string{".claude"},
			excludes: []string{".claude/settings.json", ".claude/.credentials.json", ".claude/skills", ".claude/plugins"},
		},
		"codex": {
			paths:    []string{".codex"},
			excludes: []string{".codex/config.toml", ".codex/auth.json", ".codex/packages"},
		},
		"opencode": {
			paths:    []string{".local/share/opencode", ".local/state/opencode", ".config/opencode"},
			excludes: []string{".local/share/opencode/auth.json", ".config/opencode/opencode.json"},
		},
	}
	for _, spec := range agentSpecs() {
		a := spec.agent
		w, ok := want[a.Name]
		if !ok {
			t.Errorf("unexpected agent %q", a.Name)
			continue
		}
		if !slices.Equal(a.CarryOver, w.paths) {
			t.Errorf("%s: CarryOver = %v, want %v", a.Name, a.CarryOver, w.paths)
		}
		for _, e := range w.excludes {
			if !slices.Contains(a.CarryOverExclude, e) {
				t.Errorf("%s: CarryOverExclude lacks %q", a.Name, e)
			}
		}
		for _, e := range a.CarryOverExclude {
			if !slices.ContainsFunc(a.CarryOver, func(root string) bool { return strings.HasPrefix(e, root+"/") }) {
				t.Errorf("%s: exclude %q lies outside every CarryOver root", a.Name, e)
			}
		}
	}
}

func TestMcpCommandDisablesFlagParsing(t *testing.T) {
	cmd := mcpCommand()
	if cmd.Name() != "mcp" {
		t.Fatalf("Name = %q, want mcp", cmd.Name())
	}
	if !cmd.DisableFlagParsing {
		t.Error("DisableFlagParsing must be true so sbx mcp add's own flags (--url, --header, ...) reach sbx untouched")
	}
}

func TestSplitMcpArgs(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantVerb string
		wantName string
		wantRest []string
	}{
		{
			name:     "add takes the name and keeps the flags for sbx",
			args:     []string{"add", "burp", "--url", "http://127.0.0.1:9876/mcp"},
			wantVerb: "add",
			wantName: "burp",
			wantRest: []string{"--url", "http://127.0.0.1:9876/mcp"},
		},
		{
			name:     "load takes just the name",
			args:     []string{"load", "burp"},
			wantVerb: "load",
			wantName: "burp",
		},
		{
			name:     "add without a name is left for sbx to reject",
			args:     []string{"add"},
			wantVerb: "add",
		},
		{
			name:     "a name starting with a dash is a flag, not a name",
			args:     []string{"add", "--help"},
			wantVerb: "add",
			wantRest: []string{"--help"},
		},
		{
			name:     "other verbs pass through",
			args:     []string{"ls", "--json"},
			wantVerb: "ls",
			wantRest: []string{"--json"},
		},
		{
			name: "no verb",
			args: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verb, name, rest := splitMcpArgs(tt.args)
			if verb != tt.wantVerb || name != tt.wantName || !slices.Equal(rest, tt.wantRest) {
				t.Errorf("splitMcpArgs() = (%q, %q, %v), want (%q, %q, %v)", verb, name, rest, tt.wantVerb, tt.wantName, tt.wantRest)
			}
		})
	}
}

func TestResolveSecretArgs(t *testing.T) {
	spec, src, err := resolveSecretArgs([]string{"github"}, "", "", false)
	if err != nil || spec.Service != "github" || src.Ref != "" {
		t.Errorf("resolveSecretArgs(github) = %+v, %+v, %v", spec, src, err)
	}
	_, src, err = resolveSecretArgs([]string{"github"}, "op://a/b/c", "10m", false)
	if err != nil || src.Ref != "op://a/b/c" || src.Refresh != "10m" {
		t.Errorf("resolveSecretArgs(--ref --refresh) = %+v, %v", src, err)
	}
	for _, args := range [][]string{nil, {"nope"}, {"github", "extra"}} {
		_, _, err := resolveSecretArgs(args, "", "", false)
		if err == nil {
			t.Errorf("resolveSecretArgs(%v) accepted", args)
			continue
		}
		// 使い方を間違えたときに、登録できる名前がその場で分かるようにする。
		if !strings.Contains(err.Error(), "github") {
			t.Errorf("resolveSecretArgs(%v) error = %q, want the known names", args, err)
		}
	}
}

func TestResolveSecretArgsRejectsFlagCombinations(t *testing.T) {
	tests := []struct {
		name         string
		ref, refresh string
		rm           bool
	}{
		{name: "refresh without ref", refresh: "10m"},
		{name: "rm with ref", ref: "op://a/b/c", rm: true},
		{name: "rm with ref and refresh", ref: "op://a/b/c", refresh: "10m", rm: true},
	}
	for _, tt := range tests {
		if _, _, err := resolveSecretArgs([]string{"github"}, tt.ref, tt.refresh, tt.rm); err == nil {
			t.Errorf("%s: accepted", tt.name)
		}
	}
}

func TestSecretCommandFlags(t *testing.T) {
	cmd := secretCommand()
	if cmd.Name() != "secret" {
		t.Fatalf("Name = %q, want secret", cmd.Name())
	}
	for _, name := range []string{"rm", "ref", "refresh"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("secret must take --%s", name)
		}
	}
}

func TestExtractResume(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		found bool
		id    string
		rest  []string
	}{
		{name: "none", args: []string{"-m", "o3"}, rest: []string{"-m", "o3"}},
		{name: "short bare", args: []string{"-r"}, found: true},
		{name: "long bare", args: []string{"--resume"}, found: true},
		{name: "short with id", args: []string{"-r", "abc"}, found: true, id: "abc"},
		{name: "long with id", args: []string{"--resume", "abc"}, found: true, id: "abc"},
		{name: "equals", args: []string{"--resume=abc"}, found: true, id: "abc"},
		{name: "equals empty", args: []string{"--resume="}, found: true},
		{name: "next is flag", args: []string{"-r", "-m", "o3"}, found: true, rest: []string{"-m", "o3"}},
		{name: "keeps order", args: []string{"-m", "o3", "-r", "abc", "--auto"}, found: true, id: "abc", rest: []string{"-m", "o3", "--auto"}},
		{name: "before double dash", args: []string{"-r", "--", "x"}, found: true, rest: []string{"--", "x"}},
		{name: "after double dash", args: []string{"--", "-r", "abc"}, rest: []string{"--", "-r", "abc"}},
		{name: "glued forms untouched", args: []string{"-rabc", "--resumeabc"}, rest: []string{"-rabc", "--resumeabc"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			found, id, rest, err := extractResume(tt.args)
			if err != nil {
				t.Fatalf("extractResume(%q) error: %v", tt.args, err)
			}
			if found != tt.found || id != tt.id || !slices.Equal(rest, tt.rest) {
				t.Errorf("extractResume(%q) = (%v, %q, %q), want (%v, %q, %q)", tt.args, found, id, rest, tt.found, tt.id, tt.rest)
			}
		})
	}
}

func TestExtractResumeRejectsDuplicate(t *testing.T) {
	for _, args := range [][]string{{"-r", "a", "--resume=b"}, {"-r", "-r"}} {
		if _, _, _, err := extractResume(args); err == nil {
			t.Errorf("extractResume(%q) should fail on duplicate", args)
		}
	}
}

func TestSplitArgsRejectsMissingNoPromptValue(t *testing.T) {
	if _, _, err := splitArgs([]string{"--no-prompt"}); err == nil {
		t.Fatal("splitArgs should fail when --no-prompt has no value")
	}
}

func TestSessionTweak(t *testing.T) {
	byName := map[string]launcher.Agent{}
	for _, spec := range agentSpecs() {
		byName[spec.agent.Name] = spec.agent
	}
	tests := []struct {
		name     string
		agent    string
		mode     string
		set      bool
		wantEnv  []string
		wantArgs []string
		wantErr  bool
	}{
		{name: "unset", agent: "claude"},
		{name: "unset on an agent without the switch", agent: "codex"},
		{
			name: "allow", agent: "claude", mode: "allow", set: true,
			wantEnv: []string{"CLAUDE_CODE_EVEN_MORE_DANGEROUSLY_SKIP_PERMISSIONS=1"},
		},
		{
			name: "deny", agent: "claude", mode: "deny", set: true,
			wantArgs: []string{"--settings", `{"permissions":{"denyInsteadOfPrompting":true}}`},
		},
		{name: "unknown mode", agent: "claude", mode: "maybe", set: true, wantErr: true},
		{name: "empty mode", agent: "claude", set: true, wantErr: true},
		{name: "unsupported agent", agent: "codex", mode: "deny", set: true, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := sessionTweak(byName[tt.agent], tt.mode, tt.set)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !slices.Equal(got.Env, tt.wantEnv) {
				t.Errorf("Env = %v, want %v", got.Env, tt.wantEnv)
			}
			if !slices.Equal(got.Args, tt.wantArgs) {
				t.Errorf("Args = %v, want %v", got.Args, tt.wantArgs)
			}
		})
	}
}

// The deny mode's --settings value reaches claude as a single argument, so
// it has to be a JSON object on its own.
func TestNoPromptDenySettingsIsJSON(t *testing.T) {
	for _, spec := range agentSpecs() {
		if spec.agent.Name != "claude" {
			continue
		}
		args := spec.agent.NoPrompt["deny"].Args
		var v map[string]any
		if err := json.Unmarshal([]byte(args[len(args)-1]), &v); err != nil {
			t.Fatalf("--settings value is not a JSON object: %v", err)
		}
	}
}

func TestOverlayWithoutProfile(t *testing.T) {
	agent := launcher.Agent{Name: "claude", Template: "t0", Skills: "off", Kits: []string{"a"}}

	got := overlay(agent, &profile.Profile{})

	if !reflect.DeepEqual(got, agent) {
		t.Errorf("overlay() = %+v, want %+v", got, agent)
	}
}

func TestOverlayAppliesProfile(t *testing.T) {
	agent := launcher.Agent{Name: "claude", Template: "t0", Skills: "off", Kits: []string{"a"}}
	p := &profile.Profile{
		Dir: "/home/u/.config/sbxwrap",
		Agents: map[string]profile.Agent{
			"claude": {Template: "t", Skills: "readonly", Kits: []string{"b", "c"}},
		},
	}

	got := overlay(agent, p)

	if got.Template != "t" || got.Skills != "readonly" {
		t.Errorf("Template, Skills = %q, %q", got.Template, got.Skills)
	}
	if want := []string{"a", "b", "c"}; !slices.Equal(got.Kits, want) {
		t.Errorf("Kits = %v, want %v", got.Kits, want)
	}
	if want := []string{"b", "c"}; !slices.Equal(got.ProfileKits, want) {
		t.Errorf("ProfileKits = %v, want %v", got.ProfileKits, want)
	}
	if got.ProfileDir != p.Dir {
		t.Errorf("ProfileDir = %q, want %q", got.ProfileDir, p.Dir)
	}
	if !slices.Equal(agent.Kits, []string{"a"}) {
		t.Errorf("input Kits mutated: %v", agent.Kits)
	}
}

func TestOverlayKeepsCoreValuesForEmptyFields(t *testing.T) {
	agent := launcher.Agent{Name: "claude", Template: "t0", Skills: "off"}
	p := &profile.Profile{Dir: "/p", Agents: map[string]profile.Agent{"claude": {Kits: []string{"b"}}}}

	got := overlay(agent, p)

	if got.Template != "t0" || got.Skills != "off" {
		t.Errorf("Template, Skills = %q, %q, want core values kept", got.Template, got.Skills)
	}
}

func TestOverlayLeavesAgentsTheProfileOmits(t *testing.T) {
	agent := launcher.Agent{Name: "codex", Template: "t0", Kits: []string{"a"}}
	p := &profile.Profile{Dir: "/p", Agents: map[string]profile.Agent{"claude": {Kits: []string{"b"}}}}

	got := overlay(agent, p)

	if !slices.Equal(got.Kits, []string{"a"}) || len(got.ProfileKits) != 0 {
		t.Errorf("Kits, ProfileKits = %v, %v", got.Kits, got.ProfileKits)
	}
	if got.ProfileDir != "/p" {
		t.Errorf("ProfileDir = %q, want /p", got.ProfileDir)
	}
}

func TestOverlayAppendsHooksAfterCorePreRun(t *testing.T) {
	core := func(string, string) (bool, error) { return false, nil }
	agent := launcher.Agent{Name: "claude", PreRun: []func(string, string) (bool, error){core}}
	p := &profile.Profile{Dir: "/p", Hooks: []profile.Hook{{Name: "a"}, {Name: "b"}}}

	got := overlay(agent, p)

	if len(got.PreRun) != 3 {
		t.Fatalf("len(PreRun) = %d, want 3", len(got.PreRun))
	}
	if len(agent.PreRun) != 1 {
		t.Errorf("input PreRun mutated: len %d", len(agent.PreRun))
	}
}

func TestRemoteControlArgs(t *testing.T) {
	rc := launcher.Agent{Name: "claude", RemoteControl: &launcher.RemoteControl{}}
	tests := []struct {
		name     string
		agent    launcher.Agent
		args     []string
		wantOn   bool
		wantRest []string
	}{
		{"absent", rc, []string{"-p", "hi"}, false, []string{"-p", "hi"}},
		{"the agent's own flag is kept", rc, []string{"--remote-control", "work"}, true, []string{"--remote-control", "work"}},
		{"equals form", rc, []string{"--remote-control=work"}, true, []string{"--remote-control=work"}},
		{"alias becomes the agent's flag", rc, []string{"--rc", "work", "-c"}, true, []string{"--remote-control", "work", "-c"}},
		{"alias equals form", rc, []string{"--rc=work"}, true, []string{"--remote-control=work"}},
		{"server mode subcommand", rc, []string{"remote-control", "--name", "x"}, true, []string{"remote-control", "--name", "x"}},
		{"the word as a later argument is a prompt", rc, []string{"-p", "remote-control"}, false, []string{"-p", "remote-control"}},
		{"after -- everything is the agent's", rc, []string{"--", "--rc"}, false, []string{"--", "--rc"}},
		{"an agent without the switch keeps its arguments", launcher.Agent{Name: "codex"}, []string{"--rc"}, false, []string{"--rc"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			on, rest := remoteControlArgs(tt.agent, tt.args)
			if on != tt.wantOn || !slices.Equal(rest, tt.wantRest) {
				t.Errorf("remoteControlArgs(%q) = %v, %q; want %v, %q", tt.args, on, rest, tt.wantOn, tt.wantRest)
			}
		})
	}
}

func TestOverlayTakesTheSuspendedDropInsFromTheProfile(t *testing.T) {
	builtin := &launcher.RemoteControl{Setting: "claude.remoteControl", DropInDir: "/etc/x.d"}
	agent := launcher.Agent{Name: "claude", RemoteControl: builtin}
	p := &profile.Profile{Dir: "/p", Agents: map[string]profile.Agent{
		"claude": {RemoteControlSuspend: []string{"60-quiet.json"}},
	}}
	got := overlay(agent, p)
	if got.RemoteControl == nil || !slices.Equal(got.RemoteControl.Suspend, []string{"60-quiet.json"}) {
		t.Fatalf("RemoteControl = %+v, want Suspend [60-quiet.json]", got.RemoteControl)
	}
	if got.RemoteControl.Setting != "claude.remoteControl" || got.RemoteControl.DropInDir != "/etc/x.d" {
		t.Errorf("RemoteControl = %+v, built-in fields lost", got.RemoteControl)
	}
	if len(builtin.Suspend) != 0 {
		t.Errorf("the built-in definition was modified: %+v", builtin)
	}
}

func TestSplitArgsHui(t *testing.T) {
	flags, rest, err := splitArgs([]string{"--hui", "--hui-allow", "../web", "--hui-allow=../a,../b", "-c", "--", "--hui"})
	if err != nil {
		t.Fatal(err)
	}
	if !flags.hui || !slices.Equal(flags.huiAllow, []string{"../web", "../a,../b"}) || flags.existing {
		t.Errorf("flags = %+v", flags)
	}
	if want := []string{"-c", "--", "--hui"}; !slices.Equal(rest, want) {
		t.Errorf("rest = %v, want %v", rest, want)
	}
	if _, _, err := splitArgs([]string{"--hui-allow"}); err == nil {
		t.Error("splitArgs should fail when --hui-allow has no value")
	}
}

func TestCheckFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--hui-allow", "../web"},
		{"--hui", "--recreate"},
		{"--hui", "--existing"},
		{"--existing", "--recreate"},
		{"--existing", "--workspaces", "../web"},
	} {
		flags, _, err := splitArgs(args)
		if err != nil {
			t.Fatal(err)
		}
		if checkFlags(flags) == nil {
			t.Errorf("checkFlags(%v) should fail", args)
		}
	}
	for _, args := range [][]string{{}, {"--hui", "--hui-allow", "../web"}, {"--existing", "--worktree", "x"}, {"--recreate"}} {
		flags, _, err := splitArgs(args)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkFlags(flags); err != nil {
			t.Errorf("checkFlags(%v) = %v", args, err)
		}
	}
}
