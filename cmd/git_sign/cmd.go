package git_sign

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
)

var (
	doPush  bool
	doForce bool
)

var Cmd = &cobra.Command{
	Use:   "git-sign",
	Short: "Sign unpushed commits authored by you that are not yet signed",
	RunE: func(cmd *cobra.Command, args []string) error {
		if doForce && !doPush {
			return errors.New("--force only takes effect together with --push")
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
	sigStatus   string
	body        string
}

func getCommitInfo(ref string) (commitInfo, error) {
	out, err := exec.Command("git", "log", "-1", ref, "--format=%H%n%an%n%ae%n%G?%n%B").Output()
	if err != nil {
		return commitInfo{}, fmt.Errorf("failed to get commit %s: %w", ref, err)
	}
	parts := strings.SplitN(string(out), "\n", 5)
	if len(parts) < 5 {
		return commitInfo{}, fmt.Errorf("unexpected git log output for %s", ref)
	}
	c := commitInfo{
		hash:        parts[0],
		authorName:  parts[1],
		authorEmail: parts[2],
		sigStatus:   parts[3],
		body:        strings.TrimRight(parts[4], "\n"),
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

// listUnpushedHashes returns parents before children, so that by the time a
// commit is re-created all of its rewritten parents are known.
func listUnpushedHashes() ([]string, error) {
	args := append([]string{"rev-list", "--topo-order", "--reverse"}, unpushedRevisionArgs()...)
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

func isMine(c commitInfo, userName, userEmail string) bool {
	return c.authorName == userName && c.authorEmail == userEmail
}

func isSigned(c commitInfo) bool {
	return c.sigStatus != "N" && c.sigStatus != ""
}

// rawCommit is a commit object taken apart just far enough to re-create it
// with other parents.
type rawCommit struct {
	tree      string
	parents   []string
	author    string
	committer string
	encoding  string
	// extra holds every header not covered above, continuation lines
	// included, except the signature: that one covers the parents and is
	// void as soon as they change.
	extra   []string
	message string
}

func readRawCommit(hash string) (rawCommit, error) {
	out, err := exec.Command("git", "cat-file", "commit", hash).Output()
	if err != nil {
		return rawCommit{}, fmt.Errorf("failed to read commit %s: %w", hash, err)
	}
	head, message, _ := strings.Cut(string(out), "\n\n")
	c := rawCommit{message: message}
	inSignature := false
	for line := range strings.SplitSeq(head, "\n") {
		if strings.HasPrefix(line, " ") {
			if !inSignature {
				c.extra = append(c.extra, line)
			}
			continue
		}
		key, value, _ := strings.Cut(line, " ")
		inSignature = key == "gpgsig" || key == "gpgsig-sha256"
		switch key {
		case "tree":
			c.tree = value
		case "parent":
			c.parents = append(c.parents, value)
		case "author":
			c.author = value
		case "committer":
			c.committer = value
		case "encoding":
			c.encoding = value
		case "gpgsig", "gpgsig-sha256":
		default:
			c.extra = append(c.extra, line)
		}
	}
	if c.tree == "" || c.author == "" || c.committer == "" {
		return rawCommit{}, fmt.Errorf("unexpected commit object for %s", hash)
	}
	return c, nil
}

// identEnv turns a raw `Name <email> <epoch> <tz>` ident into the environment
// git reads it back from. The date keeps git's internal form, marked with @
// so that a small epoch is not mistaken for a calendar date.
func identEnv(role, ident string) ([]string, error) {
	name, rest, ok := strings.Cut(ident, " <")
	if !ok {
		return nil, fmt.Errorf("malformed %s ident %q", strings.ToLower(role), ident)
	}
	email, date, ok := strings.Cut(rest, "> ")
	if !ok {
		return nil, fmt.Errorf("malformed %s ident %q", strings.ToLower(role), ident)
	}
	return []string{
		"GIT_" + role + "_NAME=" + name,
		"GIT_" + role + "_EMAIL=" + email,
		"GIT_" + role + "_DATE=@" + date,
	}, nil
}

// writeSigned creates the commit through commit-tree, the only plumbing that
// signs. Headers in c.extra (e.g. mergetag) cannot be passed to it and are
// dropped.
func writeSigned(c rawCommit) (string, error) {
	var args []string
	if c.encoding != "" {
		args = append(args, "-c", "i18n.commitEncoding="+c.encoding)
	}
	args = append(args, "commit-tree", "-S", c.tree)
	for _, p := range c.parents {
		args = append(args, "-p", p)
	}
	cmd := exec.Command("git", args...)
	cmd.Env = os.Environ()
	for role, ident := range map[string]string{"AUTHOR": c.author, "COMMITTER": c.committer} {
		env, err := identEnv(role, ident)
		if err != nil {
			return "", err
		}
		cmd.Env = append(cmd.Env, env...)
	}
	cmd.Stdin = strings.NewReader(c.message)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// writeUnsigned stores the commit byte for byte apart from its parents.
// commit-tree is avoided here because it would sign under commit.gpgSign and
// thereby put your signature on someone else's commit.
func writeUnsigned(c rawCommit) (string, error) {
	var b strings.Builder
	b.WriteString("tree " + c.tree + "\n")
	for _, p := range c.parents {
		b.WriteString("parent " + p + "\n")
	}
	b.WriteString("author " + c.author + "\n")
	b.WriteString("committer " + c.committer + "\n")
	if c.encoding != "" {
		b.WriteString("encoding " + c.encoding + "\n")
	}
	for _, line := range c.extra {
		b.WriteString(line + "\n")
	}
	b.WriteString("\n" + c.message)

	cmd := exec.Command("git", "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = strings.NewReader(b.String())
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// run re-creates the unpushed commits with their trees untouched and only
// the parents swapped for the re-created ones. Replaying them (rebase, amend)
// is not an option: a merge would be merged afresh, which stops on any
// conflict that was resolved by hand and silently loses changes made in the
// merge commit itself.
func run() error {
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

	infos := make([]commitInfo, len(hashes))
	pending := 0
	for i, h := range hashes {
		if infos[i], err = getCommitInfo(h); err != nil {
			return err
		}
		if isMine(infos[i], userName, userEmail) && !isSigned(infos[i]) {
			pending++
		}
	}
	if pending == 0 {
		fmt.Fprintln(os.Stderr, "no unsigned commits authored by you among unpushed commits")
		return nil
	}

	headOut, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return fmt.Errorf("failed to resolve HEAD: %w", err)
	}
	oldHead := strings.TrimSpace(string(headOut))

	rewritten := map[string]string{}
	signed := 0
	for _, info := range infos {
		c, err := readRawCommit(info.hash)
		if err != nil {
			return err
		}
		parentRewritten := false
		for i, p := range c.parents {
			if n, ok := rewritten[p]; ok {
				c.parents[i] = n
				parentRewritten = true
			}
		}
		mine := isMine(info, userName, userEmail)
		if !parentRewritten && (!mine || isSigned(info)) {
			continue
		}

		// A commit of yours that was already signed loses that signature
		// once an ancestor is rewritten, so it is signed again.
		var newHash string
		if mine {
			fmt.Fprintf(os.Stderr, "signing commit %s %s\n", info.shortHash, firstLine(info.body))
			newHash, err = writeSigned(c)
			signed++
		} else {
			newHash, err = writeUnsigned(c)
		}
		if err != nil {
			return fmt.Errorf("failed to re-create commit %s (%w); nothing was changed", info.shortHash, err)
		}
		rewritten[info.hash] = newHash
	}

	newHead, ok := rewritten[oldHead]
	if !ok {
		return nil
	}
	// The trees are identical, so moving the ref leaves the index and the
	// working tree exactly as consistent with HEAD as they were.
	update := exec.Command("git", "update-ref", "-m", fmt.Sprintf("git-sign: sign %d commit(s)", signed), "HEAD", newHead, oldHead)
	update.Stderr = os.Stderr
	if err := update.Run(); err != nil {
		return fmt.Errorf("failed to move HEAD to the signed history: %w", err)
	}
	return nil
}
