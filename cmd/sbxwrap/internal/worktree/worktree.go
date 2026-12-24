// Package worktree creates the per-branch git worktree a sandbox is bound to,
// carrying the working tree's untracked and ignored files across with
// copy-on-write where the filesystem supports it.
package worktree

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Root returns the main worktree of the repository containing dir, with
// symlinks resolved so it matches the workspace paths sbx records. It is
// deliberately not `rev-parse --show-toplevel`: called from inside a linked
// worktree that answers with the worktree itself, and a worktree added from
// there would carry a .git pointing at the repository — which the sandbox
// does not mount, leaving git broken inside it.
func Root(dir string) (string, error) {
	out, err := git(nil, "-C", dir, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return "", fmt.Errorf("git worktree list: %w", err)
	}
	root, err := mainWorktree(out)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(root)
}

// mainWorktree reads the path out of the first record of
// `git worktree list --porcelain`, which git always emits for the main
// worktree no matter which worktree the command ran from. Records are
// separated by a blank line.
func mainWorktree(out []byte) (string, error) {
	path := ""
	for line := range strings.SplitSeq(string(out), "\n") {
		switch {
		case line == "" && path != "":
			return path, nil
		case line == "bare":
			return "", fmt.Errorf("git worktree list: %s is a bare repository", path)
		default:
			if p, ok := strings.CutPrefix(line, "worktree "); ok && path == "" {
				path = p
			}
		}
	}
	if path == "" {
		return "", errors.New("git worktree list: no worktree reported")
	}
	return path, nil
}

// branchName is stricter than git: what it admits is safe as an argument, as
// a path below the worktrees directory, and to show to a person.
var branchName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`)

// CheckBranch vets a branch name that comes from inside a sandbox.
func CheckBranch(branch string) error {
	if len(branch) > 100 || !branchName.MatchString(branch) || strings.Contains(branch, "..") ||
		strings.HasSuffix(branch, ".") || slices.ContainsFunc(strings.Split(branch, "/"), func(part string) bool {
		return strings.HasSuffix(part, ".lock")
	}) {
		return fmt.Errorf("not an acceptable branch name: %q", branch)
	}
	return nil
}

// Path is where branch's worktree lives: a sibling of the repository rather
// than a directory inside it. Inside would make agents read CLAUDE.md from
// both trees, and would nest the worktree's mount inside the repository's
// when both are handed to sbx as workspaces.
func Path(repoRoot, branch string) string {
	return filepath.Join(filepath.Dir(repoRoot), filepath.Base(repoRoot)+"-worktrees", branch)
}

// Ensure returns the worktree for branch, creating it — and the branch, if it
// does not exist yet — when it is not there. An existing worktree is reused
// as is: nothing here removes or resets one, so an unpushed session can never
// be destroyed by a launch. The warnings are the non-fatal failures the
// caller should report; they are returned rather than printed so the message
// carries the launcher's usual `sbxwrap <agent>:` prefix.
func Ensure(repoRoot, branch string) (string, []error, error) {
	path := Path(repoRoot, branch)
	switch _, err := os.Stat(path); {
	case err == nil:
		if err := verify(path, repoRoot, branch); err != nil {
			return "", nil, err
		}
		return path, nil, nil
	case !errors.Is(err, fs.ErrNotExist):
		return "", nil, err
	}
	// Listed before the checkout and fatal when it fails: checking out
	// without knowing them would run them.
	filters, err := repoFilters(repoRoot)
	if err != nil {
		return "", nil, err
	}
	args := addArgs(repoRoot, path, branch, branchExists(repoRoot, branch))
	if out, err := git(withoutFilters(filters), args...).CombinedOutput(); err != nil {
		return "", nil, fmt.Errorf("git worktree add: %w: %s", err, strings.TrimSpace(string(out)))
	}
	var warnings []error
	if len(filters) > 0 {
		warnings = append(warnings, fmt.Errorf("filters set in the repository's own git config were not run for the checkout: %s; "+
			"the files they convert are in %s as stored (move a filter you trust to your global git config)",
			strings.Join(filters, ", "), path))
	}
	entries, err := copyable(repoRoot)
	if err != nil {
		// The worktree is usable without the carried-over files, so listing
		// them failing is reported rather than fatal — same as a copy failing.
		return path, append(warnings, err), nil
	}
	return path, append(warnings, copyEntries(repoRoot, path, entries)...), nil
}

// verify checks that what already sits at path really is this repository's
// worktree for branch. Anything else is fatal rather than repaired: checking
// the branch out over it, or removing it, would destroy work that is not
// ours, and binding the sandbox to it would put the agent on the wrong tree.
func verify(path, repoRoot, branch string) error {
	// repoRoot may still carry symlinks when it did not come from Root, while
	// the path git reports for the main worktree never does.
	if resolved, err := filepath.EvalSymlinks(repoRoot); err == nil {
		repoRoot = resolved
	}
	root, err := Root(path)
	if err != nil {
		return fmt.Errorf("%s already exists and is not a worktree of %s: %w", path, repoRoot, err)
	}
	if root != repoRoot {
		return fmt.Errorf("%s already exists and is a worktree of %s, not of %s", path, root, repoRoot)
	}
	out, err := git(nil, "-C", path, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return fmt.Errorf("%s already exists and its branch cannot be read: %w", path, err)
	}
	if head := strings.TrimSpace(string(out)); head != branch {
		return fmt.Errorf("%s already exists and is checked out on %s, not on %s", path, head, branch)
	}
	return nil
}

// addArgs builds the `git worktree add` argument list. A branch that does not
// exist yet is created from HEAD with -b; an existing one is named as the
// commit-ish instead, since -b would fail on it.
func addArgs(repoRoot, path, branch string, branchExists bool) []string {
	args := []string{"-C", repoRoot, "worktree", "add"}
	if branchExists {
		return append(args, path, branch)
	}
	return append(args, "-b", branch, path)
}

func branchExists(repoRoot, branch string) bool {
	return git(nil, "-C", repoRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}
