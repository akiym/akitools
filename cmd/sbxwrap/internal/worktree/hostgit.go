package worktree

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/hostgit"
)

// git is hostgit.Command: the repository is mounted read-write into its
// sandboxes, while every git here runs on the host.
func git(extra [][2]string, args ...string) *exec.Cmd {
	return hostgit.Command(extra, args...)
}

// repoFilters names the filter drivers configured by the repository itself:
// .git/config, what it includes, and the per-worktree config. A driver from
// the user's or the system's config (git-lfs) is not listed.
func repoFilters(repoRoot string) ([]string, error) {
	out, err := git(nil, "-C", repoRoot, "config", "--show-scope", "--includes", "--name-only", "-z",
		"--get-regexp", `^filter\.`).Output()
	if err != nil {
		// 1 is git's "no key matched".
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
			return nil, nil
		}
		return nil, fmt.Errorf("git config: list filters: %w", err)
	}
	return parseRepoFilters(out), nil
}

// parseRepoFilters reads `git config --show-scope --name-only -z` output:
// scope and key alternate, each NUL-terminated.
func parseRepoFilters(out []byte) []string {
	fields := bytes.Split(out, []byte{0})
	var names []string
	for i := 0; i+1 < len(fields); i += 2 {
		scope, key := string(fields[i]), string(fields[i+1])
		if scope != "local" && scope != "worktree" {
			continue
		}
		name, ok := strings.CutPrefix(key, "filter.")
		dot := strings.LastIndex(name, ".")
		if !ok || dot < 0 {
			continue
		}
		names = append(names, name[:dot])
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// withoutFilters overrides the named drivers into pass-throughs. `required`
// goes too: a required filter with no command fails the checkout.
func withoutFilters(names []string) [][2]string {
	var overrides [][2]string
	for _, name := range names {
		for _, key := range []string{"smudge", "clean", "process"} {
			overrides = append(overrides, [2]string{"filter." + name + "." + key, ""})
		}
		overrides = append(overrides, [2]string{"filter." + name + ".required", "false"})
	}
	return overrides
}
