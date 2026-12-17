package worktree

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// copyable lists what the new worktree should inherit from the working tree:
// everything git does not track, ignored files included. --exclude-standard is
// deliberately absent so node_modules and .env come along, and --directory
// folds a wholly untracked directory into a single entry, which lets one
// copy-on-write clone carry a whole dependency tree.
func copyable(repoRoot string) ([]string, error) {
	out, err := git(nil, "-C", repoRoot, "ls-files", "--others", "--directory", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	return filterEntries(parseEntries(out), nocopyPatterns(repoRoot)), nil
}

func parseEntries(out []byte) []string {
	var entries []string
	for entry := range bytes.SplitSeq(out, []byte{0}) {
		if len(entry) > 0 {
			entries = append(entries, string(entry))
		}
	}
	return entries
}

// filterEntries drops the entries matching a nocopy pattern. The trailing
// slash git puts on a directory entry is stripped first, so `node_modules`
// matches without the caller having to spell the slash.
func filterEntries(entries, nocopy []string) []string {
	if len(nocopy) == 0 {
		return entries
	}
	var kept []string
	for _, entry := range entries {
		name := strings.TrimSuffix(entry, "/")
		excluded := slices.ContainsFunc(nocopy, func(pattern string) bool {
			match, err := filepath.Match(strings.TrimSuffix(pattern, "/"), name)
			return err == nil && match
		})
		if !excluded {
			kept = append(kept, entry)
		}
	}
	return kept
}

// nocopyPatterns reads the repository's sbxwrap.worktree.nocopy values. An
// unset key makes git exit non-zero, which is not an error here.
func nocopyPatterns(repoRoot string) []string {
	out, err := git(nil, "-C", repoRoot, "config", "--get-all", "sbxwrap.worktree.nocopy").Output()
	if err != nil {
		return nil
	}
	var patterns []string
	for line := range strings.SplitSeq(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			patterns = append(patterns, line)
		}
	}
	return patterns
}
