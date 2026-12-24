package huibridge

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/worktree"
)

// WorkerAgents are the agents a session may ask hui to start. The launcher
// knows more of them, but how each takes its first prompt has to be checked
// against a live sandbox before it is offered here.
var WorkerAgents = []string{"claude"}

// Limits on what a request may carry. hui shows all of it to the person who
// approves, and huictl refuses more than this too.
const (
	maxTitleBytes  = 80
	maxPromptBytes = 32 * 1024
)

// Request is everything the sandbox gets to say about a worker. There is no
// field for a command, a flag or a mount: what runs is always sbxwrap, on
// the terms hui builds the command line with.
type Request struct {
	Dir      string
	Agent    string
	Title    string
	Worktree string
	Prompt   string
}

// Spawn is a Request that passed the checks, as handed to huictl.
type Spawn struct {
	Request
	// NewSandbox says the launch will create a sandbox, which only happens
	// for a worktree that has none yet.
	NewSandbox bool
}

func checkText(r Request) error {
	if !slices.Contains(WorkerAgents, r.Agent) {
		return fmt.Errorf("agent must be one of %s, got %q", strings.Join(WorkerAgents, ", "), r.Agent)
	}
	switch {
	case strings.TrimSpace(r.Title) == "":
		return errors.New("a title is required")
	case len(r.Title) > maxTitleBytes:
		return fmt.Errorf("the title exceeds %d bytes", maxTitleBytes)
	case !utf8.ValidString(r.Title) || strings.ContainsFunc(r.Title, unicode.IsControl):
		return errors.New("the title must be a single line of text")
	case strings.TrimSpace(r.Prompt) == "":
		return errors.New("a prompt is required")
	case len(r.Prompt) > maxPromptBytes:
		return fmt.Errorf("the prompt exceeds %d bytes", maxPromptBytes)
	case !utf8.ValidString(r.Prompt) || strings.ContainsRune(r.Prompt, 0):
		return errors.New("the prompt must be text")
	}
	if r.Worktree != "" {
		return worktree.CheckBranch(r.Worktree)
	}
	return nil
}

// resolveTarget maps what the sandbox wrote for a directory to one of
// targets: its path, a path relative to workspace, or its bare name when
// only one target has it. It compares names and never touches the file
// system, so an answer tells the sandbox nothing about other paths.
func resolveTarget(raw, workspace string, targets []string) (string, error) {
	path := raw
	if !filepath.IsAbs(path) {
		path = filepath.Join(workspace, path)
	}
	if path = filepath.Clean(path); raw != "" && slices.Contains(targets, path) {
		return path, nil
	}
	var named []string
	for _, target := range targets {
		if filepath.Base(target) == raw {
			named = append(named, target)
		}
	}
	if len(named) == 1 {
		return named[0], nil
	}
	return "", fmt.Errorf("%q is not a directory this session may start workers in; it may use: %s",
		raw, strings.Join(targets, ", "))
}

// check decides whether a request may go to hui at all. hui's approval comes
// on top of it.
func (b *Bridge) check(r Request) (Spawn, error) {
	if err := checkText(r); err != nil {
		return Spawn{}, err
	}
	dir, err := resolveTarget(r.Dir, b.cfg.Workspace, b.cfg.Targets)
	if err != nil {
		return Spawn{}, err
	}
	r.Dir = dir
	sandboxes, err := b.cfg.Sandboxes()
	if err != nil {
		return Spawn{}, err
	}
	if _, ok := sandboxes.Primary(r.Agent, dir); !ok {
		return Spawn{}, NoSandboxError(r.Agent, dir)
	}
	launchDir := dir
	if r.Worktree != "" {
		if err := CheckWorktreeRoot(dir); err != nil {
			return Spawn{}, err
		}
		launchDir = worktree.Path(dir, r.Worktree)
	}
	// A worker in the session's own sandbox could read the session's token
	// and start workers itself.
	name, found := sandboxes.Launch(r.Agent, launchDir)
	if found && name == b.cfg.Sandbox {
		return Spawn{}, fmt.Errorf("a worker in %s would share this session's sandbox; pass --worktree <branch>", launchDir)
	}
	return Spawn{Request: r, NewSandbox: !found}, nil
}

// NoSandboxError says that dir was never launched with agent.
func NoSandboxError(agent, dir string) error {
	return fmt.Errorf("%s has no %s sandbox; launch one there first (sbxwrap %s)", dir, agent, agent)
}

// CheckWorktreeRoot refuses --worktree from anywhere but a repository's main
// worktree. From a subdirectory or another worktree it would mount the main
// repository: more than the directory that was allowed.
func CheckWorktreeRoot(dir string) error {
	root, err := worktree.Root(dir)
	if err != nil {
		return err
	}
	if root != dir {
		return fmt.Errorf("%s is not the root of a repository's main worktree, so a worker there cannot use a worktree", dir)
	}
	return nil
}
