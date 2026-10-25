package git_sign

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

var (
	headOnly bool
	doPush   bool
	doForce  bool
)

var Cmd = &cobra.Command{
	Use:   "git-sign",
	Short: "Sign unpushed commits authored by you that are not yet signed",
	RunE: func(cmd *cobra.Command, args []string) error {
		if doForce && !doPush {
			return errors.New("--force only takes effect together with --push")
		}
		if headOnly {
			return runHead()
		}
		if err := run(); err != nil {
			return err
		}
		if doPush {
			return push(doForce)
		}
		return nil
	},
}

func init() {
	Cmd.Flags().BoolVar(&headOnly, "head-only", false, "sign HEAD only if it is unsigned and authored by you (used internally by rebase --exec)")
	_ = Cmd.Flags().MarkHidden("head-only")
	Cmd.Flags().BoolVar(&doPush, "push", false, "run `git push origin HEAD` after signing succeeds")
	Cmd.Flags().BoolVarP(&doForce, "force", "f", false, "pass --force to the push run by --push")
}

// push mirrors `git push origin HEAD`: the current branch always goes to the
// same-named branch on origin, regardless of push.default or where the
// branch's upstream happens to point.
func push(force bool) error {
	args := []string{"push"}
	if force {
		args = append(args, "--force")
	}
	pushCmd := exec.Command("git", append(args, "origin", "HEAD")...)
	pushCmd.Stdin = os.Stdin
	pushCmd.Stdout = os.Stdout
	pushCmd.Stderr = os.Stderr
	return pushCmd.Run()
}

func indent(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = prefix + line
		}
	}
	return strings.Join(lines, "\n")
}

func firstLine(s string) string {
	if before, _, ok := strings.Cut(s, "\n"); ok {
		return before
	}
	return s
}

func gitConfig(key string) (string, error) {
	out, err := exec.Command("git", "config", key).Output()
	if err != nil {
		return "", fmt.Errorf("failed to get git config %s: %w", key, err)
	}
	return strings.TrimSpace(string(out)), nil
}

type commitInfo struct {
	hash        string
	shortHash   string
	authorName  string
	authorEmail string
	authorDate  string
	// committerDate is strict ISO 8601 so it can be fed back verbatim
	// through GIT_COMMITTER_DATE without losing the original offset.
	committerDate string
	sigStatus     string
	body          string
}

func getCommitInfo(ref string) (commitInfo, error) {
	out, err := exec.Command("git", "log", "-1", ref, "--format=%H%n%an%n%ae%n%aD%n%cI%n%G?%n%B").Output()
	if err != nil {
		return commitInfo{}, fmt.Errorf("failed to get commit %s: %w", ref, err)
	}
	parts := strings.SplitN(string(out), "\n", 7)
	if len(parts) < 7 {
		return commitInfo{}, fmt.Errorf("unexpected git log output for %s", ref)
	}
	c := commitInfo{
		hash:          parts[0],
		authorName:    parts[1],
		authorEmail:   parts[2],
		authorDate:    parts[3],
		committerDate: parts[4],
		sigStatus:     parts[5],
		body:          strings.TrimRight(parts[6], "\n"),
	}
	if len(c.hash) >= 7 {
		c.shortHash = c.hash[:7]
	} else {
		c.shortHash = c.hash
	}
	return c, nil
}

func resolveUpstream() (string, bool) {
	for _, spec := range []string{"@{upstream}", "@{push}"} {
		out, err := exec.Command("git", "rev-parse", "--symbolic-full-name", spec).Output()
		if err != nil {
			continue
		}
		ref := strings.TrimSpace(string(out))
		if ref != "" {
			return ref, true
		}
	}
	return "", false
}

// unpushedRevisionArgs selects the commits that are not yet on a remote. With
// an upstream, that is everything past it. Without one (a repository that has
// never pushed, or a local branch forked off a pushed one), fall back to the
// commits unreachable from every remote-tracking ref: that covers the whole
// history of a fresh repository while leaving already-pushed history alone.
func unpushedRevisionArgs() []string {
	if upstream, ok := resolveUpstream(); ok {
		return []string{upstream + "..HEAD"}
	}
	return []string{"HEAD", "--not", "--remotes"}
}

func listUnpushedHashes() ([]string, error) {
	args := append([]string{"log", "--reverse", "--format=%H"}, unpushedRevisionArgs()...)
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("failed to list unpushed commits: %w", err)
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return nil, nil
	}
	return strings.Split(trimmed, "\n"), nil
}

func shouldSign(c commitInfo, userName, userEmail string) (bool, string) {
	if c.authorName != userName || c.authorEmail != userEmail {
		return false, fmt.Sprintf("not yours (%s <%s>)", c.authorName, c.authorEmail)
	}
	if c.sigStatus != "N" && c.sigStatus != "" {
		return false, "already signed"
	}
	return true, ""
}

// hasStagedChanges reports whether the index differs from HEAD. `git commit
// --amend` would silently fold those changes into the commit being signed, so
// signing must refuse to start until the index is clean.
func hasStagedChanges() (bool, error) {
	cmd := exec.Command("git", "diff", "--cached", "--quiet")
	err := cmd.Run()
	if err == nil {
		return false, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() == 1 {
		return true, nil
	}
	return false, fmt.Errorf("failed to inspect the index: %w", err)
}

// amendSign re-creates HEAD with a signature. The index is known to match
// HEAD, so --allow-empty only matters for commits that were empty to begin
// with (e.g. a root `init` commit), which git would otherwise refuse to amend.
// The committer date is carried over because amend would otherwise stamp the
// signing time on it, which GitHub shows as the commit's date.
func amendSign(c commitInfo) error {
	amend := exec.Command("git", "commit", "--amend", "--no-edit", "--allow-empty", "-S")
	amend.Env = append(os.Environ(), "HUSKY=0", "GIT_COMMITTER_DATE="+c.committerDate)
	amend.Stdin = os.Stdin
	amend.Stdout = os.Stdout
	amend.Stderr = os.Stderr
	return amend.Run()
}

func printCommit(c commitInfo) {
	fmt.Fprintf(os.Stderr, "Author: %s <%s>\n", c.authorName, c.authorEmail)
	fmt.Fprintf(os.Stderr, "Date:   %s\n", c.authorDate)
	fmt.Fprintf(os.Stderr, "\n%s\n\n", indent(c.body, "    "))
}

func runHead() error {
	userName, err := gitConfig("user.name")
	if err != nil {
		return err
	}
	userEmail, err := gitConfig("user.email")
	if err != nil {
		return err
	}

	c, err := getCommitInfo("HEAD")
	if err != nil {
		return err
	}

	if ok, reason := shouldSign(c, userName, userEmail); !ok {
		fmt.Fprintf(os.Stderr, "skip: commit %s is %s\n", c.shortHash, reason)
		return nil
	}

	fmt.Fprintf(os.Stderr, "signing commit %s\n", c.shortHash)
	printCommit(c)
	return amendSign(c)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func resolvedExecutable() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("failed to determine executable path: %w", err)
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r, nil
	}
	return p, nil
}

func run() error {
	staged, err := hasStagedChanges()
	if err != nil {
		return err
	}
	if staged {
		return errors.New("the index has staged changes; commit or stash them before signing")
	}

	userName, err := gitConfig("user.name")
	if err != nil {
		return err
	}
	userEmail, err := gitConfig("user.email")
	if err != nil {
		return err
	}

	hashes, err := listUnpushedHashes()
	if err != nil {
		return err
	}
	if len(hashes) == 0 {
		fmt.Fprintln(os.Stderr, "no unpushed commits")
		return nil
	}

	var toSign []commitInfo
	for _, h := range hashes {
		c, err := getCommitInfo(h)
		if err != nil {
			return err
		}
		if ok, _ := shouldSign(c, userName, userEmail); ok {
			toSign = append(toSign, c)
		}
	}

	if len(toSign) == 0 {
		fmt.Fprintln(os.Stderr, "no unsigned commits authored by you among unpushed commits")
		return nil
	}

	headHash := hashes[len(hashes)-1]

	// If only HEAD itself needs signing, just amend.
	if len(toSign) == 1 && toSign[0].hash == headHash {
		c := toSign[0]
		fmt.Fprintf(os.Stderr, "signing commit %s\n", c.shortHash)
		printCommit(c)
		return amendSign(c)
	}

	fmt.Fprintf(os.Stderr, "signing %d commit(s) via rebase:\n", len(toSign))
	for _, c := range toSign {
		fmt.Fprintf(os.Stderr, "  %s %s\n", c.shortHash, firstLine(c.body))
	}

	// Rebase from the parent of the earliest commit that needs signing.
	earliest := toSign[0]
	parentOut, parentErr := exec.Command("git", "rev-parse", earliest.hash+"^").Output()

	executable, err := resolvedExecutable()
	if err != nil {
		return err
	}
	execCmd := shellQuote(executable) + " git-sign --head-only"

	// Commits replayed after the first signed one get rewritten even when
	// they are not signed themselves; pinning their committer date to the
	// author date keeps the rebase time out of the history. The --exec amend
	// then carries that date over for the ones it signs.
	args := []string{"rebase", "--rebase-merges", "--committer-date-is-author-date", "--exec", execCmd}
	if parentErr != nil {
		args = append(args, "--root")
	} else {
		args = append(args, strings.TrimSpace(string(parentOut)))
	}

	rebaseCmd := exec.Command("git", args...)
	rebaseCmd.Env = append(os.Environ(), "HUSKY=0")
	rebaseCmd.Stdin = os.Stdin
	rebaseCmd.Stdout = os.Stdout
	rebaseCmd.Stderr = os.Stderr
	if err := rebaseCmd.Run(); err != nil {
		if !rebaseInProgress() {
			return err
		}
		abort := exec.Command("git", "rebase", "--abort")
		abort.Stderr = os.Stderr
		if abortErr := abort.Run(); abortErr != nil {
			return fmt.Errorf("rebase failed (%w) and `git rebase --abort` also failed: %w; resolve the rebase manually", err, abortErr)
		}
		return fmt.Errorf("signing during rebase failed (%w); rebase aborted, repository restored to its original state", err)
	}
	return nil
}

func rebaseInProgress() bool {
	for _, name := range []string{"rebase-merge", "rebase-apply"} {
		out, err := exec.Command("git", "rev-parse", "--git-path", name).Output()
		if err != nil {
			continue
		}
		if _, err := os.Stat(strings.TrimSpace(string(out))); err == nil {
			return true
		}
	}
	return false
}
