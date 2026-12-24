package launcher

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/huibridge"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// sandboxList is a listing of sandboxes as huibridge looks things up in it.
type sandboxList []sbx.Sandbox

func (l sandboxList) Primary(agent, dir string) (string, bool) {
	sb, ok := SelectSandbox(l, agent, dir)
	if !ok || sb.Workspaces[0] != dir {
		return "", false
	}
	return sb.Name, true
}

func (l sandboxList) Launch(agent, dir string) (string, bool) {
	sb, ok := SelectSandbox(l, agent, dir)
	return sb.Name, ok
}

func listSandboxes() (huibridge.Sandboxes, error) {
	sandboxes, err := sbx.List()
	return sandboxList(sandboxes), err
}

// requireExisting is Options.Existing: workspace has to be where one of the
// agent's sandboxes was created from.
func requireExisting(agent, workspace string, forWorktree bool) error {
	sandboxes, err := listSandboxes()
	if err != nil {
		return err
	}
	if _, ok := sandboxes.Primary(agent, workspace); !ok {
		return huibridge.NoSandboxError(agent, workspace)
	}
	if !forWorktree {
		return nil
	}
	return huibridge.CheckWorktreeRoot(workspace)
}

// resolveHuiTargets returns the directories workers may be started in: the
// session's workspace, then the --hui-allow ones. Each of the latter must
// already have a sandbox of an agent that can be a worker.
func resolveHuiTargets(workspace string, allow []string) ([]string, error) {
	if err := huibridge.Preflight(); err != nil {
		return nil, err
	}
	targets := []string{workspace}
	if len(allow) == 0 {
		return targets, nil
	}
	sandboxes, err := listSandboxes()
	if err != nil {
		return nil, err
	}
	for _, value := range allow {
		for entry := range strings.SplitSeq(value, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			abs, err := filepath.Abs(entry)
			if err != nil {
				return nil, fmt.Errorf("--hui-allow: %w", err)
			}
			dir, err := filepath.EvalSymlinks(abs)
			if err != nil {
				return nil, fmt.Errorf("--hui-allow: %w", err)
			}
			if !slices.ContainsFunc(huibridge.WorkerAgents, func(agent string) bool {
				_, ok := sandboxes.Primary(agent, dir)
				return ok
			}) {
				return nil, fmt.Errorf("--hui-allow: %w", huibridge.NoSandboxError(strings.Join(huibridge.WorkerAgents, "/"), dir))
			}
			if !slices.Contains(targets, dir) {
				targets = append(targets, dir)
			}
		}
	}
	return targets, nil
}

// startHui serves the hui bridge from this process and returns what ends it.
// The network rule lasts as long as the bridge: another session may bind the
// port later.
func startHui(agentName, sandbox, workspace string, targets []string) (stop func(), err error) {
	bridge, port, err := huibridge.Start(huibridge.Config{
		Sandbox:   sandbox,
		Workspace: workspace,
		Targets:   targets,
		Sandboxes: listSandboxes,
	})
	if err != nil {
		return nil, fmt.Errorf("hui bridge: %w", err)
	}
	host := fmt.Sprintf("localhost:%d", port)
	stop = func() {
		bridge.Close()
		if err := sbx.Run("policy", "rm", "network", "--sandbox", sandbox, "--resource", host); err != nil {
			fmt.Fprintf(os.Stderr, "sbxwrap %s: hui bridge: %v\n", agentName, err)
		}
	}
	if err := allowOnce(sandbox, host); err != nil {
		bridge.Close()
		return nil, fmt.Errorf("hui bridge: %w", err)
	}
	if err := bridge.Seed(port); err != nil {
		stop()
		return nil, fmt.Errorf("hui bridge: %w", err)
	}
	fmt.Fprintf(os.Stderr, "sbxwrap %s: hui bridge: workers may be started in %s\n", agentName, strings.Join(targets, ", "))
	return stop, nil
}
