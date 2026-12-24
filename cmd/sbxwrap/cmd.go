// Package sbxwrap launches a sandboxed coding agent chosen by subcommand:
// find-or-create the sandbox bound to $PWD, wire the agent's bridges, then
// attach. Remaining arguments are passed through to the agent.
package sbxwrap

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/hook"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/idebridge"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/launcher"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/profile"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/secret"
)

var Cmd = &cobra.Command{
	Use:   "sbxwrap",
	Short: "Launch a sandboxed coding agent bound to the current directory",
	// Below akitools' root, cobra takes an unknown subcommand for an argument
	// and prints the help with status 0 unless the command says it takes none.
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return cmd.Help()
	},
}

func init() {
	for _, spec := range agentSpecs() {
		Cmd.AddCommand(agentCommand(spec.short, spec.agent))
	}
	Cmd.AddCommand(execCommand())
	Cmd.AddCommand(policyCommand())
	Cmd.AddCommand(mcpCommand())
	Cmd.AddCommand(secretCommand())
	Cmd.AddCommand(updateCommand())
	Cmd.AddCommand(duCommand())
	Cmd.AddCommand(backupCommand())
	Cmd.AddCommand(templatesCommand())
	Cmd.AddCommand(profileCommand())
}

// die reports err as the subcommand's failure and exits with code: 2 when
// the command never got to its work (bad arguments, no sandbox to resolve),
// 1 when the work itself failed.
func die(cmd string, code int, err error) {
	fmt.Fprintf(os.Stderr, "sbxwrap %s: %v\n", cmd, err)
	os.Exit(code)
}

// notice prints why a profile that was asked for is missing, if it is.
func notice(cmd string, p *profile.Profile) {
	if p.Notice != "" {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: %s\n", cmd, p.Notice)
	}
}

// check is die for the ordinary case: an error from the command's work.
func check(cmd string, err error) {
	if err != nil {
		die(cmd, 1, err)
	}
}

var errNoSandbox = errors.New("no sandbox for this directory; launch one first (sbxwrap claude|codex|opencode)")

// requireSandbox resolves the current directory's sandbox for a subcommand
// that cannot do without one.
func requireSandbox(cmd string) string {
	name, err := currentSandbox()
	if err != nil {
		die(cmd, 2, err)
	}
	if name == "" {
		die(cmd, 1, errNoSandbox)
	}
	return name
}

// agentSpec pairs a subcommand's help text with the launcher.Agent it wraps.
type agentSpec struct {
	short string
	agent launcher.Agent
}

// agentSpecs is the single source of truth for the three agent subcommands,
// as built in: the profile is layered over them at launch (see overlay).
// Pulled out of main so tests can inspect each Agent's fields directly.
func agentSpecs() []agentSpec {
	return []agentSpec{
		{
			short: "Launch Claude Code (wires the IDE bridge)",
			agent: launcher.Agent{
				Name:          "claude",
				UpdateCommand: []string{"claude", "update"},
				// bypassPermissions still stops to ask before a dangerous rm
				// and a few protected writes. "allow" lifts the rm check;
				// the variable is honoured from the process environment
				// only, not from a settings `env` block. "deny" turns every
				// such prompt into a refusal the agent can work around.
				NoPrompt: map[string]launcher.SessionTweak{
					"allow": {Env: []string{"CLAUDE_CODE_EVEN_MORE_DANGEROUSLY_SKIP_PERMISSIONS=1"}},
					"deny":  {Args: []string{"--settings", `{"permissions":{"denyInsteadOfPrompting":true}}`}},
				},
				// Claude Code reads every *.json in this directory as
				// managed settings; which of them block Remote Control is
				// the profile's to say.
				RemoteControl: &launcher.RemoteControl{
					Setting:   "claude.remoteControl",
					DropInDir: "/etc/claude-code/managed-settings.d",
				},
				CarryOver: []string{".claude"},
				CarryOverExclude: []string{
					// sbx owns these: seeded on create, or the credentials
					// its proxy stands in for.
					".claude/settings.json",
					".claude/.config.json",
					".claude/.credentials.json",
					// Baked into the template image.
					".claude/skills",
					".claude/plugins",
					// IDE bridge lockfiles, rewritten per session.
					".claude/ide",
					// Fetched from the server at startup.
					".claude/policy-limits.json*",
					".claude/remote-settings.json",
				},
				Kits: []string{
					"network-balanced",
					"network-ai-services-claude",
					"sbxwrap-claude",
				},
				PreRun: []func(sandboxName, workspace string) (bool, error){
					idebridge.Setup,
				},
			},
		},
		{
			short: "Launch Codex",
			agent: launcher.Agent{
				Name: "codex",
				// codex is npm-installed, so `codex update` runs `npm install -g`
				// through any npm wrapper a profile kit installs, and such a
				// wrapper may refuse without this variable — one that did made
				// the update fail on every launch, leaving the sandbox on the
				// image's codex. Without a wrapper the variable is inert.
				UpdateCommand: []string{"env", "SBX_ALLOW_NPM=1", "codex", "update"},
				ResumeArgs: func(id string) []string {
					if id == "" {
						return []string{"resume"}
					}
					return []string{"resume", id}
				},
				CarryOver: []string{".codex"},
				CarryOverExclude: []string{
					// sbx owns these: seeded on create, or the credentials
					// its proxy stands in for.
					".codex/config.toml",
					".codex/auth.json",
					// App server daemon releases, several GB, reinstalled by codex.
					".codex/packages",
					".codex/app-server-control",
					".codex/app-server-daemon",
					".codex/tmp",
					".codex/.tmp",
					".codex/*-locks",
					".codex/logs_*.sqlite*",
					".codex/skills/.system",
					".codex/version.json",
				},
				Kits: []string{
					"network-balanced",
					"network-ai-services-codex",
				},
			},
		},
		{
			short: "Launch opencode",
			agent: launcher.Agent{
				Name:          "opencode",
				UpdateCommand: []string{"opencode", "upgrade"},
				ResumeArgs: func(id string) []string {
					if id == "" {
						return []string{"-c"}
					}
					return []string{"-s", id}
				},
				// Not checked against a live sandbox: these are opencode's
				// XDG data, state and config directories.
				CarryOver: []string{".local/share/opencode", ".local/state/opencode", ".config/opencode"},
				CarryOverExclude: []string{
					".local/share/opencode/auth.json",
					".local/share/opencode/bin",
					".local/share/opencode/log",
					// sbx seeds this on every create.
					".config/opencode/opencode.json",
				},
				Kits: []string{
					"network-balanced",
				},
			},
		},
	}
}

// agentCommand wraps an Agent as a subcommand. Flag parsing is disabled so
// everything after the agent name — including flags like --help — reaches the
// agent untouched; the sbxwrap-owned flags are extracted by hand instead.
func agentCommand(short string, agent launcher.Agent) *cobra.Command {
	use := agent.Name + " [--worktree branch] [--workspaces dir[:ro],...] [--recreate] [--sync-dotfiles] [--hui [--hui-allow dir,...]] [--existing]"
	var resumeHelp string
	if agent.ResumeArgs != nil {
		use += " [-r [id]]"
		resumeHelp = `
  -r, --resume [id]           resume a session the way this agent does it
                              (` + resumeExample(agent) + `); for interactive
                              sessions only — not combinable with the agent's
                              own subcommands`
	}
	var noPromptHelp string
	if agent.NoPrompt != nil {
		use += " [--no-prompt " + strings.Join(noPromptModes(agent), "|") + "]"
		noPromptHelp = `
  --no-prompt allow|deny      settle the permission prompts that remain in
                              bypass mode without asking, for this session:
                              allow runs dangerous rm commands unprompted,
                              deny refuses whatever would have prompted`
	}
	var remoteControlHelp string
	if agent.RemoteControl != nil {
		use += " [--rc [name]]"
		remoteControlHelp = `
  --rc [name]                 short for the agent's own --remote-control.
                              Either spelling, or the remote-control
                              subcommand, also has sbxwrap prepare the
                              sandbox: it checks the ` + agent.RemoteControl.Setting + `
                              setting and sets aside the settings the profile
                              lists under remote_control_suspend. A launch
                              without it puts them back`
	}
	return &cobra.Command{
		Use:   use + " [args...]",
		Short: short,
		Long: short + `.

Flags owned by sbxwrap are stripped before the remaining arguments are passed
through to the agent:

  --workspaces dir[:ro],...   extra directories to mount beside $PWD
                              (comma-separated, repeatable; fixed at creation —
                              a differing set against an existing sandbox
                              offers a recreate, or fails without a terminal)
  --recreate                  remove the existing sandbox and create it anew,
                              so kit and template changes apply; manually
                              allowed network hosts are carried over. Leaves
                              the new sandbox stopped instead of attaching,
                              so the agent arguments are ignored; the next
                              launch updates the agent and attaches
  --sync-dotfiles             overwrite the existing sandbox's copy of the
                              profile's kits' home files before attaching —
                              applies edits to them without a recreate
  --worktree branch           bind the sandbox to a git worktree for branch
                              instead of $PWD; the worktree is created beside
                              the repository if it does not exist, carrying
                              untracked and ignored files across
  --hui                       let the agent ask hui, on the host, to start
                              workers in this directory's worktrees; hui asks
                              you about each one. Works in a hui pane only
  --hui-allow dir[,dir]       with --hui, allow workers in these directories
                              too (comma-separated, repeatable); each must
                              already have a sandbox of its own
  --existing                  refuse to launch where this agent has no sandbox
                              yet; with --worktree, the repository must have
                              one and the worktree's may be created` + resumeHelp + noPromptHelp + remoteControlHelp,
		DisableFlagParsing: true,
		Run: func(_ *cobra.Command, args []string) {
			launch(agent, args)
		},
	}
}

// resumeExample renders what -r becomes for agent, for its help text.
func resumeExample(agent launcher.Agent) string {
	return "`" + agent.Name + " " + strings.Join(agent.ResumeArgs(""), " ") +
		"` or `" + agent.Name + " " + strings.Join(agent.ResumeArgs("id"), " ") + "`"
}

// agentArgs applies the agent's -r translation to the arguments left after
// splitArgs. Agents without ResumeArgs get rest untouched.
func agentArgs(agent launcher.Agent, rest []string) ([]string, error) {
	if agent.ResumeArgs == nil {
		return rest, nil
	}
	found, id, rest, err := extractResume(rest)
	if err != nil {
		return nil, err
	}
	if !found {
		return rest, nil
	}
	return append(agent.ResumeArgs(id), rest...), nil
}

// remoteControlArgs reports whether rest asks the agent for Remote Control,
// and spells sbxwrap's --rc the agent's way. The flag stays in rest: it is
// the agent's own, and its optional name with it. An agent without
// RemoteControl gets rest untouched.
func remoteControlArgs(agent launcher.Agent, rest []string) (on bool, out []string) {
	if agent.RemoteControl == nil {
		return false, rest
	}
	const flag = "--remote-control"
	out = make([]string, 0, len(rest))
	for i, arg := range rest {
		if arg == "--" {
			return on, append(out, rest[i:]...)
		}
		switch {
		case arg == "--rc":
			arg = flag
		case strings.HasPrefix(arg, "--rc="):
			arg = flag + strings.TrimPrefix(arg, "--rc")
		}
		// As the first argument the word is the server-mode subcommand;
		// anywhere else it is a prompt or some flag's value.
		if arg == flag || strings.HasPrefix(arg, flag+"=") || (i == 0 && arg == "remote-control") {
			on = true
		}
		out = append(out, arg)
	}
	return on, out
}

// noPromptModes lists the --no-prompt values agent accepts, in a stable order.
func noPromptModes(agent launcher.Agent) []string {
	return slices.Sorted(maps.Keys(agent.NoPrompt))
}

// sessionTweak resolves --no-prompt against what the agent offers. An unset
// flag is no tweak at all.
func sessionTweak(agent launcher.Agent, mode string, set bool) (launcher.SessionTweak, error) {
	if !set {
		return launcher.SessionTweak{}, nil
	}
	if agent.NoPrompt == nil {
		return launcher.SessionTweak{}, fmt.Errorf("--no-prompt is not supported for %s", agent.Name)
	}
	tweak, ok := agent.NoPrompt[mode]
	if !ok {
		return launcher.SessionTweak{}, fmt.Errorf("--no-prompt must be one of %s, got %q",
			strings.Join(noPromptModes(agent), ", "), mode)
	}
	return tweak, nil
}

// launch strips the sbxwrap-owned flags out of args and hands the rest to
// the launcher.
func launch(agent launcher.Agent, args []string) {
	flags, rest, err := splitArgs(args)
	if err != nil {
		die(agent.Name, 2, err)
	}
	if err := checkFlags(flags); err != nil {
		die(agent.Name, 2, err)
	}
	rest, err = agentArgs(agent, rest)
	if err != nil {
		die(agent.Name, 2, err)
	}
	tweak, err := sessionTweak(agent, flags.noPrompt, flags.noPromptSet)
	if err != nil {
		die(agent.Name, 2, err)
	}
	remoteControl, rest := remoteControlArgs(agent, rest)
	rest = append(slices.Clone(tweak.Args), rest...)
	// Loaded here and nowhere else, so a broken sbxwrap.toml cannot take
	// down exec, policy, mcp, secret, update or du.
	p, err := profile.Load()
	if err != nil {
		die(agent.Name, 1, err)
	}
	notice(agent.Name, p)
	agent = overlay(agent, p)
	launcher.Main(agent, launcher.Options{
		Workspaces:    flags.workspaces,
		Recreate:      flags.recreate,
		SyncDotfiles:  flags.syncDotfiles,
		Worktree:      flags.worktree,
		Hui:           flags.hui,
		HuiAllow:      flags.huiAllow,
		Existing:      flags.existing,
		Env:           tweak.Env,
		RemoteControl: remoteControl,
	}, rest)
}

// overlay layers the profile over agent's built-in definition. An empty
// Template or Skills in the profile leaves the built-in value alone.
func overlay(agent launcher.Agent, p *profile.Profile) launcher.Agent {
	if !p.Present() {
		return agent
	}
	agent.ProfileDir = p.Dir
	agent.PreRun = append(slices.Clone(agent.PreRun), hook.PreRun(p, agent.Name)...)
	pa, ok := p.Agents[agent.Name]
	if !ok {
		return agent
	}
	if pa.Template != "" {
		agent.Template = pa.Template
	}
	if pa.Skills != "" {
		agent.Skills = pa.Skills
	}
	if agent.RemoteControl != nil {
		rc := *agent.RemoteControl
		rc.Suspend = slices.Clone(pa.RemoteControlSuspend)
		agent.RemoteControl = &rc
	}
	agent.Kits = append(slices.Clone(agent.Kits), pa.Kits...)
	agent.ProfileKits = slices.Clone(pa.Kits)
	return agent
}

// wrapFlags are the sbxwrap-owned flags extracted from an agent subcommand's
// arguments.
type wrapFlags struct {
	workspaces   []string
	recreate     bool
	syncDotfiles bool
	worktree     string
	hui          bool
	huiAllow     []string
	existing     bool
	// noPromptSet tells an explicit empty value, which is an error, from
	// the flag not being given.
	noPrompt    string
	noPromptSet bool
}

// splitArgs pulls the sbxwrap-owned flags (value flags in both `--flag=v` and
// `--flag v` forms) out of args; everything else is returned untouched, in
// order, for the agent. A bare `--` ends the extraction and is kept, so
// anything after it always reaches the agent as-is.
func splitArgs(args []string) (flags wrapFlags, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--":
			return flags, append(rest, args[i:]...), nil
		case arg == "--workspaces":
			i++
			if i == len(args) {
				return wrapFlags{}, nil, errors.New("--workspaces requires a value")
			}
			flags.workspaces = append(flags.workspaces, args[i])
		case strings.HasPrefix(arg, "--workspaces="):
			flags.workspaces = append(flags.workspaces, strings.TrimPrefix(arg, "--workspaces="))
		case arg == "--recreate":
			flags.recreate = true
		case arg == "--sync-dotfiles":
			flags.syncDotfiles = true
		case arg == "--worktree":
			i++
			if i == len(args) {
				return wrapFlags{}, nil, errors.New("--worktree requires a value")
			}
			flags.worktree = args[i]
		case strings.HasPrefix(arg, "--worktree="):
			flags.worktree = strings.TrimPrefix(arg, "--worktree=")
		case arg == "--hui":
			flags.hui = true
		case arg == "--hui-allow":
			i++
			if i == len(args) {
				return wrapFlags{}, nil, errors.New("--hui-allow requires a value")
			}
			flags.huiAllow = append(flags.huiAllow, args[i])
		case strings.HasPrefix(arg, "--hui-allow="):
			flags.huiAllow = append(flags.huiAllow, strings.TrimPrefix(arg, "--hui-allow="))
		case arg == "--existing":
			flags.existing = true
		case arg == "--no-prompt":
			i++
			if i == len(args) {
				return wrapFlags{}, nil, errors.New("--no-prompt requires a value")
			}
			flags.noPrompt, flags.noPromptSet = args[i], true
		case strings.HasPrefix(arg, "--no-prompt="):
			flags.noPrompt, flags.noPromptSet = strings.TrimPrefix(arg, "--no-prompt="), true
		default:
			rest = append(rest, arg)
		}
	}
	return flags, rest, nil
}

// checkFlags refuses combinations in which one flag would silently undo or
// ignore another.
func checkFlags(flags wrapFlags) error {
	switch {
	case len(flags.huiAllow) > 0 && !flags.hui:
		return errors.New("--hui-allow needs --hui")
	case flags.hui && flags.recreate:
		return errors.New("--recreate does not start a session; run --hui afterwards")
	case flags.existing && (flags.recreate || len(flags.workspaces) > 0):
		return errors.New("--existing cannot be combined with --recreate or --workspaces")
	case flags.existing && flags.hui:
		return errors.New("--existing cannot be combined with --hui")
	}
	return nil
}

// extractResume pulls -r/--resume out of args. The argument after a bare
// -r/--resume is its session id only when it does not start with "-", as with
// claude's own `-r [value]`.
func extractResume(args []string) (found bool, id string, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return found, id, append(rest, args[i:]...), nil
		}
		var value string
		switch {
		case arg == "-r" || arg == "--resume":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				value = args[i]
			}
		case strings.HasPrefix(arg, "--resume="):
			value = strings.TrimPrefix(arg, "--resume=")
		default:
			rest = append(rest, arg)
			continue
		}
		if found {
			return false, "", nil, errors.New("-r/--resume given more than once")
		}
		found, id = true, value
	}
	return found, id, rest, nil
}

// currentSandbox resolves the sandbox bound to the current directory,
// trying each agent in agentSpecs order — first match wins. name == ""
// means no sandbox exists yet.
func currentSandbox() (name string, err error) {
	targets, err := currentSandboxes()
	if err != nil {
		return "", err
	}
	if len(targets) == 0 {
		return "", nil
	}
	return targets[0].name, nil
}

// sandboxTarget is one sandbox of the current directory together with the
// Agent it runs, so a caller can pick the agent-specific command to run in it.
type sandboxTarget struct {
	agent launcher.Agent
	name  string
}

// currentSandboxes returns every agent's sandbox bound to the current
// workspace, in agentSpecs order. Unlike currentSandbox it does not stop
// at the first match: a directory that has both a claude and a codex
// sandbox gets both back, which is what "update the agents here" means.
func currentSandboxes() (targets []sandboxTarget, err error) {
	ws, err := launcher.Workspace()
	if err != nil {
		return nil, err
	}
	sandboxes, err := sbx.List()
	if err != nil {
		return nil, err
	}
	for _, spec := range agentSpecs() {
		if sb, ok := launcher.SelectSandbox(sandboxes, spec.agent.Name, ws); ok {
			targets = append(targets, sandboxTarget{agent: spec.agent, name: sb.Name})
		}
	}
	return targets, nil
}

// execCommand runs a command in the current directory's sandbox via
// `sbx exec`. Flag parsing is disabled for the same reason as the agent
// subcommands: everything after `exec` — flags like --help included —
// belongs to the command inside the sandbox.
func execCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "exec [command...]",
		Short: "Run a command in the current directory's sandbox via sbx exec",
		Long: `Run a command in the current directory's sandbox via sbx exec.

The sandbox is resolved from $PWD, trying each agent in order (claude,
codex, opencode) and taking the first match. Everything after "exec" is
passed through untouched; with no command, an interactive login shell
(bash -l) opens in the sandbox.`,
		DisableFlagParsing: true,
		Run: func(_ *cobra.Command, args []string) {
			check("exec", launcher.Exec(requireSandbox("exec"), args))
		},
	}
}

// policyCommand runs `sbx policy` scoped to the current directory's sandbox.
// Flag parsing is disabled as for exec: everything after `policy` belongs
// to sbx, and the sandbox is slotted in by launcher.Policy in whichever form
// the subcommand expects.
func policyCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "policy [sbx policy args...]",
		Short: "Run sbx policy scoped to the current directory's sandbox",
		Long: `Run sbx policy scoped to the current directory's sandbox.

The sandbox is resolved from $PWD the same way "sbxwrap exec" does, and
then slotted into the sbx policy command line where that subcommand
expects it:

  allow|deny|rm <type> ...   --sandbox <name> is inserted after the type
                             (skipped when you pass --sandbox yourself)
  ls, log                    <name> is inserted as the positional argument
  anything else              passed through unchanged (approval, inspect,
                             init, reset take no sandbox)

Examples:

  sbxwrap policy allow network api.example.test
  sbxwrap policy rm network --resource api.example.test
  sbxwrap policy ls --wide
  sbxwrap policy log`,
		DisableFlagParsing: true,
		Run: func(_ *cobra.Command, args []string) {
			check("policy", launcher.Policy(requireSandbox("policy"), args))
		},
	}
}

// mcpCommand wraps `sbx mcp` for the current directory's sandbox. sbx keeps
// MCP registration (add) and attachment (load --sandbox) apart and leaves
// the network rule the sandbox needs to the user; add and load here do all
// three. Flag parsing is disabled as for policy: the flags belong to sbx.
func mcpCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp [sbx mcp args...]",
		Short: "Register, load and allow an MCP server for the current directory's sandbox",
		Long: `Register, load and allow an MCP server for the current directory's sandbox.

The sandbox is resolved from $PWD the same way "sbxwrap exec" does.

  add <name> [flags]   sbx mcp add <name> [flags], then the same as load
  load <name>          allow the server's host (localhost:<port> for a
                       server on this machine) for the sandbox, then
                       sbx mcp load <name> --sandbox <sandbox>
  anything else        passed through unchanged (ls, rm, inspect, auth)

Examples:

  sbxwrap mcp add burp --url http://127.0.0.1:9876/mcp
  sbxwrap mcp load burp      # a server registered earlier, or after --recreate
  sbxwrap mcp ls`,
		DisableFlagParsing: true,
		Run: func(_ *cobra.Command, args []string) {
			verb, name, rest := splitMcpArgs(args)
			// load takes only --sandbox itself, so any extra flag means the user
			// is addressing sbx directly.
			scoped := name != "" && (verb == "add" || verb == "load" && len(rest) == 0)
			if !scoped {
				check("mcp", launcher.Mcp(args))
				return
			}
			sandbox := requireSandbox("mcp")
			if verb == "add" {
				check("mcp", launcher.McpAdd(sandbox, name, rest))
			} else {
				check("mcp", launcher.McpLoad(sandbox, name))
			}
		},
	}
}

// splitMcpArgs reads the verb and, for add and load, the server name off
// the sbx mcp arguments. A leading dash is a flag (--help), not a name, and
// is left in rest so sbx can answer it.
func splitMcpArgs(args []string) (verb, name string, rest []string) {
	if len(args) == 0 {
		return "", "", nil
	}
	verb, rest = args[0], args[1:]
	if (verb == "add" || verb == "load") && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		name, rest = rest[0], rest[1:]
	}
	return verb, name, rest
}

// secretCommand registers a secret from internal/secret on the current
// directory's sandbox. Unlike policy and mcp it parses its own flags: there
// is no sbx command line to pass through.
func secretCommand() *cobra.Command {
	var rm bool
	var ref, refresh string
	cmd := &cobra.Command{
		Use:   "secret <name>",
		Short: "Register a secret source (ghtkn, 1Password) on the current directory's sandbox",
		Long: `Register a secret source (ghtkn, 1Password) on the current directory's sandbox.

The sandbox is the first one matching $PWD, as for "sbxwrap exec". sbxwrap
never handles the value: it registers a source with sbx secret set
<service> --sandbox <sandbox>, and sbx resolves it on the host whenever the
sandbox reaches the service. Running it again replaces the source.

Without --ref the secret's default source is used:

  github   ghtkn get -m 10m, cached for 10m: a short-lived GitHub App user
           token, which reads public repositories when the app has no
           permissions. Run "ghtkn auth" when gh in the sandbox answers 401.

--ref registers a 1Password reference instead, resolved as often as
--refresh says (default on-demand: op asks on every use). --recreate
registers either kind again on the new sandbox without resolving it.

Examples:

  sbxwrap secret github
  sbxwrap secret github --ref op://Personal/proj-x-github/token
  sbxwrap secret github --ref op://Personal/proj-x-github/token --refresh 10m
  sbxwrap secret github --rm`,
		Run: func(_ *cobra.Command, args []string) {
			spec, src, err := resolveSecretArgs(args, ref, refresh, rm)
			if err != nil {
				die("secret", 2, err)
			}
			sandbox := requireSandbox("secret")
			if rm {
				check("secret", secret.Unregister(sandbox, spec))
				fmt.Fprintf(os.Stderr, "sbxwrap secret: removed %s from %s\n", spec.Name, sandbox)
				return
			}
			check("secret", secret.Register(sandbox, spec, src))
			fmt.Fprintf(os.Stderr, "sbxwrap secret: registered %s on %s\n", spec.Name, sandbox)
		},
	}
	cmd.Flags().BoolVar(&rm, "rm", false, "remove the secret from the sandbox instead")
	cmd.Flags().StringVar(&ref, "ref", "", "1Password reference (op://...) for sbx to resolve, instead of the default source")
	cmd.Flags().StringVar(&refresh, "refresh", "", "how long sbx caches the --ref value (default "+secret.DefaultRefRefresh+": resolve on every use)")
	return cmd
}

// resolveSecretArgs checks the secret name and flags. A wrong name names
// the known secrets, since that is what the user is missing.
func resolveSecretArgs(args []string, ref, refresh string, rm bool) (secret.Spec, secret.Source, error) {
	known := strings.Join(secret.Names(), ", ")
	if len(args) != 1 {
		return secret.Spec{}, secret.Source{}, fmt.Errorf("want exactly one secret name (%s)", known)
	}
	spec, ok := secret.Lookup(args[0])
	if !ok {
		return secret.Spec{}, secret.Source{}, fmt.Errorf("unknown secret %q (known: %s)", args[0], known)
	}
	if refresh != "" && ref == "" {
		return secret.Spec{}, secret.Source{}, errors.New("--refresh applies only to --ref")
	}
	if rm && ref != "" {
		return secret.Spec{}, secret.Source{}, errors.New("--rm takes no --ref or --refresh")
	}
	return spec, secret.Source{Ref: ref, Refresh: refresh}, nil
}

// updateCommand runs each agent's self-update command in the current
// directory's sandboxes. Every sandbox is attempted even after one fails,
// so a broken codex update does not leave claude stale too; the exit
// status still reports the failure.
func updateCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "update",
		Short: "Update the agent in the current directory's sandboxes",
		Long: `Update the agent in the current directory's sandboxes.

Every agent's sandbox bound to $PWD is updated (claude, codex, opencode —
all that exist, not just the first), each by its own self-update command
run through sbx exec:

  claude    claude update
  codex     env SBX_ALLOW_NPM=1 codex update
  opencode  opencode upgrade

A stopped sandbox is started by sbx exec. A newly created sandbox runs the
same command right after creation, so it already starts on the latest agent;
one made by --recreate is left stopped instead and catches up on its first
launch.`,
		Args: cobra.NoArgs,
		Run: func(_ *cobra.Command, _ []string) {
			targets, err := currentSandboxes()
			if err != nil {
				die("update", 2, err)
			}
			if len(targets) == 0 {
				die("update", 1, errNoSandbox)
			}
			failed := false
			for _, tg := range targets {
				fmt.Fprintf(os.Stderr, "sbxwrap update: %s (%s)\n", tg.agent.Name, tg.name)
				if err := launcher.RunInSandbox(tg.name, tg.agent.UpdateCommand); err != nil {
					fmt.Fprintf(os.Stderr, "sbxwrap update: %v\n", err)
					failed = true
				}
			}
			if failed {
				os.Exit(1)
			}
		},
	}
}
