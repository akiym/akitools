package worktree

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// copyEntries copies each entry from repoRoot into dst, preferring the
// platform's copy-on-write path. cp does the work rather than a hand-rolled
// walk: it already knows how to ask the filesystem to clone a whole tree, and
// keeping it out of process means no new module dependency for one syscall.
// Errors are returned per entry instead of aborting — the copy is a
// convenience, and a launch should not fail because one file was unreadable.
func copyEntries(repoRoot, dst string, entries []string) []error {
	var errs []error
	for _, entry := range entries {
		if err := checkTarget(dst, entry); err != nil {
			errs = append(errs, fmt.Errorf("copy %s: %w", entry, err))
			continue
		}
		src := filepath.Join(repoRoot, entry)
		target := filepath.Join(dst, entry)
		// Whatever is already at the target came from the branch's own
		// checkout and stays: cp would nest a directory inside it
		// (dst/dir/dir) and overwrite a file, undoing the checkout. A
		// directory is worth saying out loud, since the caller asked for a
		// whole tree and is not getting it; a tracked file quietly winning
		// over an untracked copy of itself is unremarkable.
		if info, err := os.Lstat(target); err == nil {
			if info.IsDir() {
				errs = append(errs, fmt.Errorf("copy %s: the worktree already has it; keeping what the branch checked out", entry))
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			errs = append(errs, fmt.Errorf("copy %s: %w", entry, err))
			continue
		}
		if err := copyOne(src, target); err != nil {
			errs = append(errs, fmt.Errorf("copy %s: %w", entry, err))
		}
	}
	return errs
}

// checkTarget refuses an entry that would land outside dst. The directories
// already in dst came from the branch's checkout, and the agent that can
// commit to the branch can make one of them a symlink to anywhere on the
// host; MkdirAll and cp would both follow it. A component that does not
// exist yet is created here, as a directory, so the walk stops at it.
func checkTarget(dst, entry string) error {
	rel := filepath.Clean(entry)
	if !filepath.IsLocal(rel) {
		return errors.New("the path leaves the repository")
	}
	at := dst
	for dir := range strings.SplitSeq(filepath.Dir(rel), string(filepath.Separator)) {
		at = filepath.Join(at, dir)
		info, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink in the worktree; not copying through it", at)
		}
	}
	return nil
}

// copyOne runs cp, falling back to the non-clone form when the filesystem
// cannot clone (a non-APFS volume, or a copy across devices).
func copyOne(src, dst string) error {
	err := runCp(copyArgs(src, dst))
	if err == nil {
		return nil
	}
	if retry := retryArgs(src, dst); retry != nil {
		return runCp(retry)
	}
	return err
}

func runCp(args []string) error {
	out, err := exec.Command("cp", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("cp %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
