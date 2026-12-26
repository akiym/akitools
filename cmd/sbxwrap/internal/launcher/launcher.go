// Package launcher implements the shared find-or-create-then-attach flow
// behind the per-agent subcommands of cmd/sbxwrap.
package launcher

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/assets"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/carryover"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/netpolicy"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/secret"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/worktree"
)

// Agent describes one sandboxed coding agent: which template image backs it
// and which kits configure it.
type Agent struct {
	Name     string
	Template string
	Kits     []string

	// ProfileDir is the user profile's real path, "" without one.
	// ProfileKits is the part of Kits that came from the profile; those are
	// what --sync-dotfiles pushes.
	ProfileDir  string
	ProfileKits []string

	// UpdateCommand is the agent's own self-update command, run inside a
	// sandbox by `sbxwrap update` and by the launcher right after creating
	// one. The template image does not update the agent itself, so that
	// rebuilding it does not mint a new layer generation every time; a new
	// sandbox gets the latest agent from this command instead.
	UpdateCommand []string

	// ResumeArgs turns sbxwrap's uniform `-r [id]` into this agent's own way
	// of resuming a session (id is "" when none was given), since each agent
	// spells it differently. nil leaves -r alone, passed through to the
	// agent as its own flag.
	ResumeArgs func(id string) []string

	// NoPrompt maps each value sbxwrap's --no-prompt accepts to what makes
	// the agent settle its remaining permission prompts that way. nil means
	// the agent has no such switch and --no-prompt is refused for it.
	NoPrompt map[string]SessionTweak

	// RemoteControl is set for an agent that can be driven from outside the
	// sandbox, and says what a launch asking for that has to arrange. nil
	// means the agent has no such mode.
	RemoteControl *RemoteControl

	// Skills is the `sbx create --skills` mode (off, readonly, readwrite);
	// empty leaves the choice to sbx and its skills.defaultMode setting.
	// "off" keeps sbx's shared skills store out of ~/.claude/skills, where
	// the template image bakes its skills: readwrite mounts the store over
	// the directory and masks them, and older sbx releases did the same in
	// readonly mode. Creation-time only: an existing sandbox keeps the
	// mount until --recreate. Set for claude alone, since claude is the
	// only agent whose skills this repository bakes.
	Skills string

	// CarryOver lists the home-relative paths of the agent's own state that
	// --recreate moves into the new sandbox: session history, memories and
	// the like, which sbx would otherwise drop with the old one.
	// CarryOverExclude takes out what something else owns inside them —
	// files sbx seeds on create, what the template image bakes, runtime
	// leftovers — as GNU tar --exclude patterns. Files the agent's kits ship
	// are excluded on top, without being listed here.
	CarryOver        []string
	CarryOverExclude []string

	// PreRun hooks run once the sandbox exists, right before attaching, all
	// at the same time: one must not depend on another having run. Each
	// reports whether it left background work serving from this process; if
	// any did, attaching goes through a child process instead of exec.
	// Failures are reported but never block the launch.
	PreRun []func(sandboxName, workspace string) (background bool, err error)
}

// RemoteControl is what stands between a sandboxed agent and its Remote
// Control, a mode in which the agent's vendor relays a session to the user's
// other devices.
type RemoteControl struct {
	// Setting is the `sbx settings` key that makes sbx's proxy hand the
	// agent's Remote Control credentials through. Without it the proxy puts
	// the host's own token on every request and the session is refused.
	// It is host-wide, so the launcher only reads it.
	Setting string
	// DropInDir holds the agent's managed settings drop-ins, and Suspend
	// names the ones in it — the profile's choice — that the agent refuses
	// to start Remote Control under. A setting from a drop-in outranks
	// anything a single session can pass, so they are moved out of the
	// directory rather than overridden.
	DropInDir string
	Suspend   []string
}

// SessionTweak is what one launch adds to the agent session it attaches to.
type SessionTweak struct {
	// Env are KEY=VALUE pairs for `sbx run --env`. They have to go this way
	// when the agent reads the variable from its own process environment
	// only: nothing inside the sandbox sits between sbx and the agent to
	// set it.
	Env []string
	// Args are put in front of the agent's arguments.
	Args []string
}

// Options are the sbxwrap-owned launch options extracted before the
// remaining arguments are passed through to the agent.
type Options struct {
	// Workspaces are the raw --workspaces values naming directories to
	// mount beside $PWD.
	Workspaces []string

	// Recreate removes the existing sandbox and creates it anew, so kit
	// and template changes apply. The manual network rules and the
	// agent's home state (Agent.CarryOver) are saved first and restored
	// onto the new sandbox. The launcher stops there without attaching or
	// updating the agent: the flag is a rebuild, not a session, so its
	// args go unused and the update waits for the next launch.
	Recreate bool

	// SyncDotfiles pushes the profile's kits' files/home trees into the
	// existing sandbox before attaching, overwriting what is there — a
	// lightweight alternative to Recreate for content-only edits to them.
	// A freshly created sandbox skips the sync, since creation ships the
	// kits' files anyway.
	SyncDotfiles bool

	// Worktree names the branch whose worktree the sandbox is bound to. The
	// worktree lives beside the repository and is created if missing; the
	// repository itself is mounted alongside it, since the worktree's .git
	// points there.
	Worktree string

	// Env are KEY=VALUE pairs set for this agent session alone. An existing
	// sandbox takes them too: `sbx run --env` applies on a re-attach.
	Env []string

	// RemoteControl says this launch is for the agent's Remote Control.
	// What Agent.RemoteControl lists is arranged before attaching, and
	// undone by the next launch that leaves this unset.
	RemoteControl bool
}

// Main runs the launcher for agent and exits the process. args are passed
// through to the agent inside the sandbox.
func Main(agent Agent, opts Options, args []string) {
	if err := run(agent, opts, args); err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: %v\n", agent.Name, err)
		os.Exit(1)
	}
}

func run(agent Agent, opts Options, args []string) (retErr error) {
	if err := os.Setenv("SBX_NO_TELEMETRY", "1"); err != nil {
		return err
	}
	// Herdr reads HERDR_AGENT off the foreground wrapper process to pick the
	// agent's screen manifest; inside the sandbox it would be invisible.
	if err := os.Setenv("HERDR_AGENT", agent.Name); err != nil {
		return err
	}
	workspace, err := Workspace()
	if err != nil {
		return err
	}

	extra, err := resolveWorkspaces(opts.Workspaces)
	if err != nil {
		return err
	}
	// Captured before worktreeWorkspaces prepends the repository below: the
	// "ignored" warning further down must fire only for workspaces the user
	// actually asked for, not for the repo root the worktree machinery adds.
	explicitWorkspaces := len(extra) > 0

	// The sandbox is keyed on its primary workspace, so binding it to the
	// worktree — not $PWD — is what gives each branch its own sandbox and
	// lets a second agent run without fighting over one working tree.
	createDir := ""
	if opts.Worktree != "" {
		repoRoot, err := worktree.Root(workspace)
		if err != nil {
			return err
		}
		path, warnings, err := worktree.Ensure(repoRoot, opts.Worktree)
		if err != nil {
			return err
		}
		for _, warning := range warnings {
			fmt.Fprintf(os.Stderr, "sbxwrap %s: %v\n", agent.Name, warning)
		}
		workspace = path
		createDir = path
		extra = worktreeWorkspaces(repoRoot, extra)
	}

	if mount, inside := ProfileMount(agent.ProfileDir, append([]string{workspace}, extra...)); inside {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: the profile (%s) is inside the workspace %s; the agent can change the kits and hooks the next launch applies\n",
			agent.Name, agent.ProfileDir, mount)
	}

	sandboxes, err := sbx.List()
	if err != nil {
		return err
	}
	sb, found := SelectSandbox(sandboxes, agent.Name, workspace)
	name, primary := "", ""
	if found {
		name, primary = sb.Name, sb.Workspaces[0]
	}
	// A launch from a subdirectory of a project that already has a sandbox
	// would quietly build a second one. --worktree is exempt: it names its
	// branch and resolves the repository root from anywhere inside it. With
	// nobody at the terminal there is no slip to catch, so scripts go on.
	if !found && opts.Worktree == "" && stdinIsTerminal() {
		parent, hasParent := parentSandbox(sandboxes, agent.Name, workspace)
		ok, err := confirmCreate(os.Stdin, os.Stderr, agent.Name, workspace, parent, hasParent)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("no sandbox created")
		}
	}
	if opts.Recreate && len(args) > 0 {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: --recreate does not attach; ignoring the agent arguments: %s\n",
			agent.Name, strings.Join(args, " "))
	}
	// Workspaces are fixed at creation, so a launch asking for a different
	// set can only be honoured by a recreate. Asking the same set again is
	// fine: that is what a shell alias carrying --workspaces does every time.
	// Unlike --recreate, this path goes on to attach: the user asked for a
	// session and the rebuild is just what it takes to get one.
	recreate := opts.Recreate
	if name != "" && explicitWorkspaces && !recreate && !sameWorkspaces(sb.Workspaces, workspace, extra) {
		wanted := append([]string{workspace}, extra...)
		if !stdinIsTerminal() {
			return fmt.Errorf("--workspaces differs from %s's (workspaces are fixed at creation); pass --recreate to rebuild it\n%s",
				name, describeWorkspaces(sb.Workspaces, wanted))
		}
		ok, err := confirmRecreate(os.Stdin, os.Stderr, agent.Name, name, sb.Workspaces, wanted)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%s is left as it was", name)
		}
		recreate = true
	}

	// Resolved before --recreate removes anything: past `sbx rm` the home
	// snapshot is the only copy of the state, so whatever can fail on the
	// way to creating the replacement has to fail first.
	var root string
	if name == "" || recreate {
		root, err = kitsRoot(agent)
		if err != nil {
			return err
		}
	}

	var snap *carryover.Snapshot
	var secrets []secret.Entry
	oldName := ""
	restored := false
	secretsRestoreReached := false
	newName := "<sandbox>"
	defer func() {
		if retErr != nil && snap != nil && !restored {
			reportKeptSnapshot(agent.Name, newName, snap)
		}
		// The records stay under the old sandbox's name, so the launch that
		// adopts the kept snapshot registers the secrets again with it.
		if retErr != nil && name == "" && !secretsRestoreReached {
			for _, e := range secrets {
				fmt.Fprintf(os.Stderr, "sbxwrap %s: secret not restored: %s; the next launch restores it with the home state, or run %q afterwards\n",
					agent.Name, e.Spec.Name, e.Hint())
			}
		}
	}()
	if name != "" && recreate {
		snapshotHosts(agent.Name, name, primary, true)
		oldName = name
		secrets = carriedSecrets(agent.Name, name)
		snap, err = saveHome(agent, root, name, primary)
		if err != nil {
			return fmt.Errorf("--recreate aborted, %s is left as it was: %w", name, err)
		}
		// --force: as of sbx v0.38 `rm` asks for confirmation, and refuses
		// outright when stdin is not a terminal — which it never is here.
		// The user already confirmed by passing --recreate.
		if err := sbx.Run("rm", "--force", name); err != nil {
			// The sandbox is still there with its state, so the snapshot
			// is just a stale copy.
			snap.Remove()
			snap = nil
			return err
		}
		name = ""
	}
	var steps attachSteps
	if name == "" {
		if err := createSandbox(agent, root, createDir, extra); err != nil {
			return err
		}
		sb, found, err = findSandbox(agent.Name, workspace)
		if err != nil {
			return err
		}
		if !found {
			return errors.New("failed to find the newly created sandbox")
		}
		name, primary = sb.Name, sb.Workspaces[0]
		newName = name
		// A recreate that failed past `sbx rm` left the old sandbox's state
		// behind with nowhere to go; this sandbox is its replacement.
		if snap == nil {
			if snap = pendingSnapshot(agent.Name, name, primary); snap != nil {
				oldName = snap.Origin.Sandbox
				secrets = storedSecrets(agent.Name, oldName)
			}
		}
		restoreHosts(agent.Name, name, primary)
		secretsRestoreReached = true
		restoreSecrets(agent.Name, oldName, name, secrets)
		if snap != nil {
			restored = true
			restoreHome(agent.Name, name, snap)
		}
		syncGitIdentity(agent.Name, name, workspace)
		if opts.Recreate {
			stopRecreated(agent.Name, name)
			return nil
		}
		updateAgent(agent, name)
	} else {
		if needsStartUpdate(sb.Status) {
			updateAgent(agent, name)
			syncGitIdentity(agent.Name, name, workspace)
		}
		steps.snapshot = func() { snapshotHosts(agent.Name, name, primary, false) }
		if opts.SyncDotfiles {
			if err := syncDotfiles(agent, name); err != nil {
				return err
			}
		}
	}

	steps.remoteControl = func() error { return applyRemoteControl(agent, name, opts.RemoteControl) }
	steps.preRun = agent.PreRun
	background, err := prepareAttach(steps, agent.Name, name, workspace)
	if err != nil {
		return err
	}

	argv := runArgv(name, opts.Env, args)
	if background {
		return runSbxChild(argv, func() { snapshotHosts(agent.Name, name, primary, false) })
	}
	return execSbx(argv)
}

// attachSteps is what stands between having a sandbox and attaching to it.
// snapshot is nil for a sandbox created by this launch, whose manual rules
// are the ones just replayed from the store.
type attachSteps struct {
	snapshot      func()
	remoteControl func() error
	preRun        []func(sandboxName, workspace string) (background bool, err error)
}

// prepareAttach runs the steps at once rather than in turn: each is an sbx
// call or more, a few hundred milliseconds apiece that sbx serves just as
// fast side by side. It reports whether a pre-run hook left background work
// serving. Their failures are warned about in the hooks' own order; only
// remoteControl's fails the launch.
func prepareAttach(steps attachSteps, agentName, sandbox, workspace string) (background bool, err error) {
	var wg sync.WaitGroup
	if steps.snapshot != nil {
		wg.Go(steps.snapshot)
	}
	var rcErr error
	wg.Go(func() { rcErr = steps.remoteControl() })
	type result struct {
		serving bool
		err     error
	}
	results := make([]result, len(steps.preRun))
	for i, preRun := range steps.preRun {
		wg.Go(func() { results[i].serving, results[i].err = preRun(sandbox, workspace) })
	}
	wg.Wait()

	for _, r := range results {
		if r.err != nil {
			fmt.Fprintf(os.Stderr, "sbxwrap %s: %v\n", agentName, r.err)
		}
		background = background || r.serving
	}
	return background, rcErr
}

// applyRemoteControl brings the sandbox in line with whether this launch is
// for Remote Control. Asked for and not arrangeable is an error, since the
// agent would start and then fail to connect with nothing pointing here;
// failing to put the drop-ins back only costs the next session some
// settings, and is reported without blocking it.
func applyRemoteControl(agent Agent, sandbox string, on bool) error {
	rc := agent.RemoteControl
	if rc == nil {
		return nil
	}
	if on && rc.Setting != "" {
		// Not being able to read the setting is no verdict on its value.
		if out, err := sbx.Output("settings", "get", rc.Setting); err == nil && remoteControlSettingOff(out) {
			return fmt.Errorf("remote control needs the %s setting, which is off for every sandbox on this host; "+
				"turn it on with `sbx settings set %s true` and launch again", rc.Setting, rc.Setting)
		}
	}
	if len(rc.Suspend) == 0 {
		return nil
	}
	err := sbx.Exec(sandbox, remoteControlScript(rc, on))
	if err == nil {
		return nil
	}
	if on {
		return fmt.Errorf("remote control: setting aside %s: %w", strings.Join(rc.Suspend, ", "), err)
	}
	fmt.Fprintf(os.Stderr, "sbxwrap %s: could not restore the settings set aside for remote control: %v\n", agent.Name, err)
	return nil
}

func remoteControlSettingOff(out []byte) bool {
	return strings.TrimSpace(string(out)) == "false"
}

// remoteControlScript moves rc.Suspend out of the drop-in directory into a
// sibling the agent does not read, or moves back whatever is in the sibling.
// Restoring goes by what is there rather than by rc.Suspend, so a name taken
// off the list while it was set aside still comes back.
func remoteControlScript(rc *RemoteControl, on bool) string {
	dir, aside := sbx.ShellQuote(rc.DropInDir), sbx.ShellQuote(rc.DropInDir+".suspended")
	if !on {
		return fmt.Sprintf(`set -e
[ -d %[2]s ] || exit 0
for f in %[2]s/*; do
  if [ -e "$f" ] || [ -L "$f" ]; then sudo mv -f "$f" %[1]s/; fi
done
`, dir, aside)
	}
	names := make([]string, len(rc.Suspend))
	for i, f := range rc.Suspend {
		names[i] = sbx.ShellQuote(f)
	}
	// A listed drop-in that is in neither directory is one the sandbox was
	// created without, so whatever it was split out to carry is still set
	// by an older file and the agent would refuse Remote Control with
	// nothing pointing here. Checked before any move, so a refusal leaves
	// the sandbox as it was.
	return fmt.Sprintf(`set -e
missing=
for f in %[3]s; do
  [ -e %[1]s/"$f" ] || [ -L %[1]s/"$f" ] || [ -e %[2]s/"$f" ] || [ -L %[2]s/"$f" ] || missing="$missing $f"
done
if [ -n "$missing" ]; then
  echo "not in "%[1]s":$missing; the sandbox predates the kit that installs it, launch once with --recreate" >&2
  exit 1
fi
sudo mkdir -p %[2]s
for f in %[3]s; do
  if [ -e %[1]s/"$f" ] || [ -L %[1]s/"$f" ]; then sudo mv -f %[1]s/"$f" %[2]s/"$f"; fi
done
`, dir, aside, strings.Join(names, " "))
}

// runArgv builds the `sbx run` that attaches to the sandbox.
func runArgv(name string, env, args []string) []string {
	argv := []string{"run", "--name", name}
	for _, kv := range env {
		argv = append(argv, "--env", kv)
	}
	return append(append(argv, "--"), args...)
}

// kitsRoot materialises the embedded kits. Only creating a sandbox and
// --sync-dotfiles need them, so this is not done at the top of the launch:
// attaching to an existing sandbox must not fail on an unwritable or
// undeterminable cache directory.
func kitsRoot(agent Agent) (string, error) {
	profileKits := ""
	if agent.ProfileDir != "" {
		profileKits = filepath.Join(agent.ProfileDir, "kits")
	}
	root, err := assets.Root(profileKits)
	if err != nil {
		return "", fmt.Errorf("materialize kits: %w", err)
	}
	if err := checkKits(root, agent.Kits); err != nil {
		return "", err
	}
	return root, nil
}

// checkKits fails on a kit name that resolves to nothing, or one listed twice
// (a profile naming a built-in kit), before sbx create would report it with
// less context (or after --recreate removed the sandbox).
func checkKits(root string, kits []string) error {
	for i, kit := range kits {
		if slices.Contains(kits[:i], kit) {
			return fmt.Errorf("kit %q is listed twice (a profile's kits must not name a built-in kit)", kit)
		}
		if fi, err := os.Stat(filepath.Join(root, "kits", kit)); err != nil || !fi.IsDir() {
			return fmt.Errorf("kit %q not found (neither built in nor in the profile's kits directory)", kit)
		}
	}
	return nil
}

// snapshotHosts saves the sandbox's manual network rules under its
// primary workspace, so a recreate can replay them. Runs on attach and after
// a background session ends; sbx forgets the rules on `sbx rm`, so this store
// is the only copy that survives. Failures are reported but never block the
// launch, like the PreRun hooks.
//
// warnSkipped is set for --recreate alone: the skipped HTTP method/path rules
// only matter when they are about to be lost, not on every attach.
func snapshotHosts(agentName, sandbox, workspace string, warnSkipped bool) {
	rules, skipped, err := netpolicy.Rules(sandbox)
	if warnSkipped && len(skipped) > 0 {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: HTTP method/path rules are not carried over by --recreate: %s\n",
			agentName, strings.Join(skipped, ", "))
	}
	if err == nil {
		err = netpolicy.SaveRules(workspace, rules)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: save network rules: %v\n", agentName, err)
	}
}

// restoreHosts replays the workspace's saved manual network rules onto a
// freshly created sandbox, and says so — the allowed hosts widen the kits'
// egress, so they should be seen, not silently applied.
func restoreHosts(agentName, sandbox, workspace string) {
	rules, err := netpolicy.StoredRules(workspace)
	if err == nil && len(rules) > 0 {
		err = netpolicy.ApplyRules(sandbox, rules)
		if err == nil {
			resources := make([]string, 0, len(rules))
			for _, rule := range rules {
				resources = append(resources, rule.String())
			}
			fmt.Fprintf(os.Stderr, "sbxwrap %s: restored network rules: %s\n",
				agentName, strings.Join(resources, ", "))
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: restore network rules: %v\n", agentName, err)
	}
}

// carriedSecrets notes which secrets a recreate should register again
// before it removes sandbox: `sbx rm` takes them along. A failure only
// costs that carry-over, so it is reported, not fatal.
func carriedSecrets(agentName, sandbox string) []secret.Entry {
	entries, unrecorded, err := secret.Carried(sandbox)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: list secrets: %v; secrets will not be carried over\n", agentName, err)
	}
	for _, spec := range unrecorded {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: secret %s on %s was not registered by sbxwrap and is not carried over; run %q after the launch\n",
			agentName, spec.Name, sandbox, "sbxwrap secret "+spec.Name)
	}
	return entries
}

// restoreSecrets registers the carried secrets on the recreated sandbox.
// Nothing is resolved here, so op does not ask during the launch.
func restoreSecrets(agentName, oldSandbox, sandbox string, entries []secret.Entry) {
	for _, e := range entries {
		if err := secret.Restore(oldSandbox, sandbox, e); err != nil {
			fmt.Fprintf(os.Stderr, "sbxwrap %s: restore secret %s: %v; run %q\n",
				agentName, e.Spec.Name, err, e.Hint())
			continue
		}
		fmt.Fprintf(os.Stderr, "sbxwrap %s: restored secret: %s\n", agentName, e.Spec.Name)
	}
}

// saveHome snapshots the agent's home state before a recreate removes the
// sandbox. Unlike the other launch hooks its failure is fatal to the
// recreate: the sandbox is the only copy of that state.
func saveHome(agent Agent, root, sandbox, workspace string) (*carryover.Snapshot, error) {
	excludes, err := carryover.Excludes(root, agent.Kits, agent.CarryOverExclude)
	if err != nil {
		return nil, err
	}
	dir, err := carryover.Dir()
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(os.Stderr, "sbxwrap %s: saving the home state of %s\n", agent.Name, sandbox)
	origin := carryover.Origin{Agent: agent.Name, Sandbox: sandbox, Workspace: workspace}
	return carryover.Save(origin, agent.CarryOver, excludes, dir, time.Now())
}

// pendingSnapshot finds the home state a failed --recreate left for sandbox,
// newly created in its place. A failure to look only costs the restore, so
// it is reported, not fatal.
func pendingSnapshot(agentName, sandbox, workspace string) *carryover.Snapshot {
	dir, err := carryover.Dir()
	if err == nil {
		var snap *carryover.Snapshot
		var others int
		snap, others, err = carryover.FindPending(dir, agentName, sandbox, workspace)
		if err == nil && snap != nil {
			fmt.Fprintf(os.Stderr, "sbxwrap %s: restoring the home state an interrupted --recreate left in %s\n",
				agentName, snap.Tar)
			if others > 0 {
				fmt.Fprintf(os.Stderr, "sbxwrap %s: %d older snapshot(s) for %s are left in %s\n",
					agentName, others, sandbox, dir)
			}
			return snap
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: look for an interrupted --recreate's snapshot: %v\n", agentName, err)
	}
	return nil
}

// storedSecrets returns the secrets sbxwrap recorded for a sandbox that no
// longer exists, which is all a failed recreate leaves to go on: sbx took
// the secrets themselves along with the sandbox.
func storedSecrets(agentName, sandbox string) []secret.Entry {
	entries, err := secret.Stored(sandbox)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: read the secrets recorded for %s: %v\n", agentName, sandbox, err)
	}
	return entries
}

// restoreHome puts a recreate's snapshot into the new sandbox. Failures keep
// the snapshot and say how to apply it by hand, but do not block the launch:
// the sandbox is usable, just without its history.
func restoreHome(agentName, sandbox string, snap *carryover.Snapshot) {
	if err := carryover.RestoreHome(sandbox, snap.Tar); err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: restore home state: %v\n", agentName, err)
		fmt.Fprintf(os.Stderr, "sbxwrap %s: the snapshot is kept; %s\n", agentName, restoreCommand(sandbox, snap.Tar))
		if err := snap.Keep(); err != nil {
			fmt.Fprintf(os.Stderr, "sbxwrap %s: mark the snapshot as kept: %v; the next sandbox created here will try it again\n", agentName, err)
		}
	} else {
		snap.Restored()
		fmt.Fprintf(os.Stderr, "sbxwrap %s: restored home state into %s\n", agentName, sandbox)
	}
	restoreAside(agentName, "merge ~/.claude.json", snap.ClaudeJSON, func(saved string) error {
		return carryover.RestoreClaudeJSON(sandbox, saved)
	})
	restoreAside(agentName, "restore /etc/sandbox-persistent.sh", snap.Persistent, func(saved string) error {
		return carryover.RestorePersistent(sandbox, saved)
	})
}

// restoreAside puts back one of the files a snapshot keeps beside its tar,
// or nothing when the snapshot has none. The copy is removed once it is in;
// a failure keeps it and says where, as restoreHome does for the tar.
func restoreAside(agentName, what, saved string, restore func(saved string) error) {
	if saved == "" {
		return
	}
	if err := restore(saved); err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: %s: %v; the old file is kept at %s\n", agentName, what, err, saved)
		return
	}
	_ = os.Remove(saved)
}

func restoreCommand(sandbox, tar string) string {
	return fmt.Sprintf("restore it with: sbx exec -i %s -- tar -C %s -xpf - < %s", sandbox, sbx.Home, tar)
}

// reportKeptSnapshot is for a recreate that failed after `sbx rm`: the
// snapshot is then the only copy of the old sandbox's state.
func reportKeptSnapshot(agentName, sandbox string, snap *carryover.Snapshot) {
	fmt.Fprintf(os.Stderr, "sbxwrap %s: the old sandbox is gone; its home state is kept in %s and restored by the next launch that creates the sandbox; %s\n",
		agentName, snap.Tar, restoreCommand(sandbox, snap.Tar))
	if snap.ClaudeJSON != "" {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: the old ~/.claude.json is kept at %s\n", agentName, snap.ClaudeJSON)
	}
	if snap.Persistent != "" {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: the old /etc/sandbox-persistent.sh is kept at %s\n", agentName, snap.Persistent)
	}
}

// stopRecreated ends a --recreate: the new sandbox is left stopped rather
// than attached to. Restoring the home state woke it through `sbx exec`,
// and a running sandbox is left alone by the next launch's update (it may
// be serving another window), so stopping it is what lets that launch
// bring the agent up to date before attaching. A failure to stop only
// costs that update, so it is reported, not fatal.
func stopRecreated(agentName, sandbox string) {
	if err := sbx.Run("stop", sandbox); err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: %v; the next launch will not update %s, run `sbxwrap update` afterwards\n",
			agentName, err, agentName)
	}
	fmt.Fprintf(os.Stderr, "sbxwrap %s: %s is ready; run `sbxwrap %s` to attach\n", agentName, sandbox, agentName)
}

// updateAgent brings the sandbox's agent up to date, since the template
// image holds whatever version it was built with. Runs right after a create
// (--recreate excepted: its sandbox is stopped, not attached to, so the next
// launch updates it) and before attaching to a stopped sandbox, which
// `sbx exec` starts. A
// failure is reported but does not block the launch: the installed agent
// still runs, and `sbxwrap update` can catch it up later.
func updateAgent(agent Agent, sandbox string) {
	if len(agent.UpdateCommand) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "sbxwrap %s: updating %s in %s\n", agent.Name, agent.Name, sandbox)
	// stdout belongs to the agent's output (`sbxwrap claude -p ... > out`),
	// and the agent's stdin is not the updater's to consume.
	if err := runInSandbox(sandbox, agent.UpdateCommand, nil, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: update failed, continuing with the image's version: %v\n", agent.Name, err)
	}
}

// syncDotfiles pushes the profile kits' files/home trees into the sandbox's
// home, overwriting whatever is there — the recipe docs/sbx.md documents for
// re-applying a changed `files/` entry without a recreate. Copying from the
// materialized asset cache keeps the modes mode() assigns at extraction.
// Unlike the PreRun hooks, a failure aborts the launch: the flag is explicit
// intent, and attaching on stale dotfiles anyway would defeat it silently.
func syncDotfiles(agent Agent, sandbox string) error {
	root, err := kitsRoot(agent)
	if err != nil {
		return err
	}
	cps := syncDotfilesArgs(root, sandbox, agent.ProfileKits)
	if len(cps) == 0 {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: no profile kit ships home files; nothing to sync\n", agent.Name)
		return nil
	}
	for _, args := range cps {
		if err := sbx.Run(args...); err != nil {
			return fmt.Errorf("sync dotfiles: %w", err)
		}
	}
	fmt.Fprintf(os.Stderr, "sbxwrap %s: synced dotfiles into %s\n", agent.Name, sandbox)
	return nil
}

// syncDotfilesArgs builds one `sbx cp` argument list per kit that ships a
// files/home tree, in kit order. The `/.` suffix is load-bearing: it copies
// the tree's *contents* over the home directory, where the bare path would
// land everything under a `home/` subdirectory.
func syncDotfilesArgs(root, sandbox string, kits []string) [][]string {
	var out [][]string
	for _, kit := range kits {
		home := filepath.Join(root, "kits", kit, "files", "home")
		if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
			continue
		}
		out = append(out, []string{"cp", home + "/.", sandbox + ":" + sbx.Home + "/"})
	}
	return out
}

// Workspace returns the physical working directory (symlinks resolved),
// matching the paths sbx records for sandbox workspaces.
func Workspace() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(wd)
}

func findSandbox(agentName, workspace string) (sbx.Sandbox, bool, error) {
	sandboxes, err := sbx.List()
	if err != nil {
		return sbx.Sandbox{}, false, err
	}
	sb, ok := SelectSandbox(sandboxes, agentName, workspace)
	return sb, ok, nil
}

// SelectSandbox picks the agent's sandbox for workspace, preferring the one
// created *from* it — its primary workspace — over one that merely mounts it
// somewhere else in the list. A --worktree sandbox carries the repository
// among its workspaces, so without that preference a plain launch from the
// repository root would attach to whichever branch's sandbox `sbx ls` happens
// to list first. The any-position pass stays as the fallback: it is how a
// launch from a --workspaces directory finds its sandbox.
func SelectSandbox(sandboxes []sbx.Sandbox, agentName, workspace string) (sbx.Sandbox, bool) {
	for _, sb := range sandboxes {
		if sb.Agent == agentName && len(sb.Workspaces) > 0 && sb.Workspaces[0] == workspace {
			return sb, true
		}
	}
	for _, sb := range sandboxes {
		if sb.Agent == agentName && slices.Contains(sb.Workspaces, workspace) {
			return sb, true
		}
	}
	return sbx.Sandbox{}, false
}

// needsStartUpdate reports whether attaching will start the sandbox, which
// is when its agent gets brought up to date. A running sandbox may be
// serving a session in another window, whose agent must not be swapped out
// underneath it.
func needsStartUpdate(status string) bool {
	return status != "running"
}

// resolveWorkspaces resolves the raw --workspaces values into the trailing
// arguments of `sbx create`. Each value may name several directories
// separated by commas — comma rather than the usual colon because sbx spells
// a read-only mount `<path>:ro`, which would make a colon-separated list
// ambiguous. Paths become absolute with symlinks resolved, matching what sbx
// records for a workspace, and a `:ro` suffix rides along. A path that does
// not resolve is an error: silently creating a sandbox without a workspace
// the caller asked for is worse than refusing.
func resolveWorkspaces(raw []string) ([]string, error) {
	var workspaces []string
	for _, value := range raw {
		for entry := range strings.SplitSeq(value, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			path, readOnly := strings.CutSuffix(entry, ":ro")
			abs, err := filepath.Abs(path)
			if err != nil {
				return nil, fmt.Errorf("--workspaces: %w", err)
			}
			resolved, err := filepath.EvalSymlinks(abs)
			if err != nil {
				return nil, fmt.Errorf("--workspaces: %w", err)
			}
			if readOnly {
				resolved += ":ro"
			}
			workspaces = append(workspaces, resolved)
		}
	}
	return workspaces, nil
}

// ProfileMount returns the first read-write mount that contains profileDir.
// Mounts are resolved here because a --workspaces value may reach the same
// directory through a symlink; one that cannot be resolved is compared as
// given rather than failing the launch.
func ProfileMount(profileDir string, mounts []string) (mount string, inside bool) {
	if profileDir == "" {
		return "", false
	}
	for _, m := range mounts {
		if strings.HasSuffix(m, ":ro") {
			continue
		}
		resolved, err := filepath.EvalSymlinks(m)
		if err != nil {
			resolved = m
		}
		rel, err := filepath.Rel(resolved, profileDir)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return m, true
		}
	}
	return "", false
}

// sameWorkspaces reports whether a sandbox recorded exactly the workspaces a
// launch asks for: primary first, then the extras in order, `:ro` included —
// both sides are resolved paths in sbx's own spelling, so plain equality is
// the right comparison.
func sameWorkspaces(recorded []string, primary string, extra []string) bool {
	return slices.Equal(recorded, append([]string{primary}, extra...))
}

// confirmRecreate asks on out whether to rebuild sandbox name with the
// wanted workspaces, reading the answer from in. Only an explicit yes
// counts; EOF or an empty line keeps the sandbox.
func confirmRecreate(in io.Reader, out io.Writer, agentName, name string, recorded, wanted []string) (bool, error) {
	_, err := fmt.Fprintf(out, "sbxwrap %s: %s already exists with different workspaces (workspaces are fixed at creation)\n%srecreate %s? [y/N] ",
		agentName, name, describeWorkspaces(recorded, wanted), name)
	if err != nil {
		return false, fmt.Errorf("asking: %w", err)
	}
	return readYes(in)
}

// parentSandbox returns the agent's sandbox created from the nearest
// directory above workspace. Only primary workspaces count: a sandbox that
// merely mounts an ancestor was made for some other directory.
func parentSandbox(sandboxes []sbx.Sandbox, agentName, workspace string) (sbx.Sandbox, bool) {
	var best sbx.Sandbox
	found := false
	for _, sb := range sandboxes {
		if sb.Agent != agentName || len(sb.Workspaces) == 0 {
			continue
		}
		rel, err := filepath.Rel(sb.Workspaces[0], workspace)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if !found || len(sb.Workspaces[0]) > len(best.Workspaces[0]) {
			best, found = sb, true
		}
	}
	return best, found
}

// confirmCreate asks on out whether to create a sandbox for workspace,
// reading the answer from in. Only an explicit yes counts; EOF or an empty
// line creates nothing.
func confirmCreate(in io.Reader, out io.Writer, agentName, workspace string, parent sbx.Sandbox, hasParent bool) (bool, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "sbxwrap %s: no sandbox for %s yet\n", agentName, workspace)
	if hasParent {
		fmt.Fprintf(&b, "  %s already covers a parent directory: %s\n", parent.Name, parent.Workspaces[0])
	}
	b.WriteString("create a new sandbox here? [y/N] ")
	if _, err := io.WriteString(out, b.String()); err != nil {
		return false, fmt.Errorf("asking: %w", err)
	}
	return readYes(in)
}

func readYes(in io.Reader) (bool, error) {
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("reading answer: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// describeWorkspaces lists the recorded and wanted workspaces side by side,
// one per line, so the mismatch is readable at a glance.
func describeWorkspaces(recorded, wanted []string) string {
	var b strings.Builder
	b.WriteString("  existing:\n")
	for _, ws := range recorded {
		fmt.Fprintf(&b, "    %s\n", ws)
	}
	b.WriteString("  requested:\n")
	for _, ws := range wanted {
		fmt.Fprintf(&b, "    %s\n", ws)
	}
	return b.String()
}

// stdinIsTerminal reports whether a prompt can expect an interactive answer.
func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// worktreeWorkspaces puts the repository ahead of the caller's extra
// workspaces. It is mounted read-write because git writes to
// .git/worktrees/<name> whenever the worktree's HEAD or index moves.
func worktreeWorkspaces(repoRoot string, extra []string) []string {
	return append([]string{repoRoot}, extra...)
}

// createArgs builds the `sbx create` argument list. --pull never because
// the template only exists in sbx's local store (`sbx template load`): the
// default policy, always, would try a registry pull of a name no registry
// has before falling back to the cached image.
func createArgs(agent Agent, root string, extra []string) []string {
	args := []string{"create", "--no-progress"}
	if agent.Template != "" {
		args = append(args, "--pull", "never", "--template", agent.Template)
	}
	for _, kit := range agent.Kits {
		args = append(args, "--kit", filepath.Join(root, "kits", kit))
	}
	if agent.Skills != "" {
		args = append(args, "--skills="+agent.Skills)
	}
	args = append(args, agent.Name, ".")
	return append(args, extra...)
}

// createSandbox runs `sbx create` from dir, which is what makes the `.` in
// createArgs the primary workspace. An empty dir keeps the process's own
// working directory.
func createSandbox(agent Agent, root, dir string, extra []string) error {
	cmd := exec.Command("sbx", createArgs(agent, root, extra)...)
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("sbx create: %w", err)
	}
	return nil
}

// execArgv builds the `sbx` arguments for Exec. `sbx exec` has no
// no-command form — it requires SANDBOX COMMAND — so without a command an
// interactive login shell is substituted, matching what the sbx TUI's exec
// action gives you. Login (-l) so /etc/profile.d/sandbox-persistent.sh is
// sourced, and -it because sbx exec mirrors docker exec: without it no TTY is
// allocated and the shell sits silent. Explicit commands stay flagless —
// piped output must not gain a TTY.
func execArgv(name string, args []string) []string {
	if len(args) == 0 {
		return []string{"exec", "-it", name, "--", "bash", "-l"}
	}
	return append([]string{"exec", name, "--"}, args...)
}

// Exec replaces this process with `sbx exec <name> [-- args...]`, so the
// TTY, signals, and exit status all belong to sbx.
func Exec(name string, args []string) error {
	return execSbx(execArgv(name, args))
}

// policyArgv builds the `sbx policy` arguments with the sandbox slotted in
// the way the subcommand expects — sbx is not uniform here: the rule
// commands (allow/deny/rm <type>) scope by a --sandbox flag, ls and log by
// a positional, and the rest (approval, inspect, init, reset) take none.
// Anything unrecognised, or too short to carry a scope, is passed through
// so sbx produces its own usage error or help.
func policyArgv(name string, args []string) []string {
	argv := []string{"policy"}
	if len(args) == 0 {
		return argv
	}
	switch args[0] {
	case "allow", "deny", "rm":
		if len(args) < 2 || hasSandboxFlag(args) {
			break
		}
		argv = append(argv, args[0], args[1], "--sandbox", name)
		return append(argv, args[2:]...)
	case "ls", "log":
		argv = append(argv, args[0], name)
		return append(argv, args[1:]...)
	}
	return append(argv, args...)
}

func hasSandboxFlag(args []string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		return arg == "--sandbox" || strings.HasPrefix(arg, "--sandbox=")
	})
}

// Policy replaces this process with `sbx policy ...` scoped to the sandbox,
// so prompts (sbx policy reset asks before stopping sandboxes) and exit
// status belong to sbx.
func Policy(name string, args []string) error {
	return execSbx(policyArgv(name, args))
}

func execSbx(argv []string) error {
	sbxPath, err := exec.LookPath("sbx")
	if err != nil {
		return err
	}
	return syscall.Exec(sbxPath, append([]string{"sbx"}, argv...), os.Environ())
}

// runSbxChild attaches via a child process, keeping this process — and the
// background work it serves — alive for the lifetime of the session. done
// runs once the session ends, before the exit status is propagated.
func runSbxChild(argv []string, done func()) error {
	cmd := exec.Command("sbx", argv...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// The terminal delivers Ctrl+C / Ctrl+\ to the whole foreground process
	// group; ignore them here so only the session decides when to exit, and
	// forward the signals addressed to just this process.
	signal.Ignore(os.Interrupt, syscall.SIGQUIT)
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, syscall.SIGTERM, syscall.SIGHUP)

	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		for sig := range sigc {
			_ = cmd.Process.Signal(sig)
		}
	}()

	err := cmd.Wait()
	done()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			os.Exit(128 + int(status.Signal()))
		}
		os.Exit(exitErr.ExitCode())
	}
	return err
}

// RunInSandbox runs `sbx exec <name> -- args...` as a child with this
// process's stdio and waits for it. Unlike Exec it returns, so a caller can
// run several sandboxes in turn — `sbxwrap update` walks every agent's
// sandbox for the directory — and the failure says which invocation it was.
// A command is required: execArgv would turn empty args into an interactive
// `bash -l`, which must not happen mid-loop.
func RunInSandbox(name string, args []string) error {
	return runInSandbox(name, args, os.Stdin, os.Stdout)
}

func runInSandbox(name string, args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("sbx exec %s: a command is required", name)
	}
	argv := execArgv(name, args)
	cmd := exec.Command("sbx", argv...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("sbx %s: %w", strings.Join(argv, " "), err)
	}
	return nil
}
