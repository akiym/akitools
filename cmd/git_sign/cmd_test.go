package git_sign

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// setupRepo creates an isolated git environment under a tmpdir: a global
// gitconfig detached from the real one, a fresh SSH signing key, a bare
// origin, and a work repo with one pushed commit. It chdirs into the repo.
func setupRepo(t *testing.T) string {
	t.Helper()

	tmp, origin := setupEnv(t)

	repo := filepath.Join(tmp, "repo")
	git(t, tmp, "init", repo)
	git(t, repo, "remote", "add", "origin", origin)
	commit(t, repo, "initial commit")
	git(t, repo, "push", "-u", "origin", "main")

	t.Chdir(repo)
	return repo
}

// setupEnv prepares the isolated gitconfig, signing key and bare origin, and
// returns the tmpdir and the origin path.
func setupEnv(t *testing.T) (tmp, origin string) {
	t.Helper()

	tmp = t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))

	keyPath := filepath.Join(home, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "signer@example.com", "-f", keyPath).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pub, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	allowedSigners := filepath.Join(home, "allowed_signers")
	if err := os.WriteFile(allowedSigners, []byte("signer@example.com "+string(pub)), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, kv := range [][2]string{
		{"user.name", "Test Signer"},
		{"user.email", "signer@example.com"},
		{"gpg.format", "ssh"},
		{"user.signingkey", keyPath},
		{"gpg.ssh.allowedSignersFile", allowedSigners},
		{"commit.gpgsign", "false"},
		{"init.defaultBranch", "main"},
	} {
		git(t, tmp, "config", "--global", kv[0], kv[1])
	}

	origin = filepath.Join(tmp, "origin.git")
	git(t, tmp, "init", "--bare", origin)
	return tmp, origin
}

func commit(t *testing.T, repo, msg string, extraConfig ...string) {
	t.Helper()
	f := filepath.Join(repo, "file.txt")
	if err := os.WriteFile(f, []byte(msg+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{}
	for _, c := range extraConfig {
		args = append(args, "-c", c)
	}
	git(t, repo, append(args, "add", "file.txt")...)
	git(t, repo, append(args, "commit", "-m", msg)...)
}

func signedCommit(t *testing.T, repo, msg string) {
	t.Helper()
	f := filepath.Join(repo, "file.txt")
	if err := os.WriteFile(f, []byte(msg+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "file.txt")
	git(t, repo, "commit", "-S", "-m", msg)
}

func revParse(t *testing.T, repo, ref string) string {
	t.Helper()
	return git(t, repo, "rev-parse", ref)
}

// unpushedLog returns "sigStatus subject" lines for origin/main..HEAD in
// oldest-first order.
func unpushedLog(t *testing.T, repo string) []string {
	t.Helper()
	out := git(t, repo, "log", "--reverse", "--format=%G? %s", "origin/main..HEAD")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func TestRunNoUnpushedCommits(t *testing.T) {
	repo := setupRepo(t)
	head := revParse(t, repo, "HEAD")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	if got := revParse(t, repo, "HEAD"); got != head {
		t.Errorf("HEAD changed: %s -> %s", head, got)
	}
}

func TestRunSignsHead(t *testing.T) {
	repo := setupRepo(t)
	base := revParse(t, repo, "HEAD")
	commit(t, repo, "unsigned head")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"G unsigned head"}
	if got := unpushedLog(t, repo); !slices.Equal(got, want) {
		t.Errorf("unpushed log = %v, want %v", got, want)
	}
	if got := revParse(t, repo, "HEAD^"); got != base {
		t.Errorf("parent commit rewritten: %s -> %s", base, got)
	}
}

func TestRunSignsMultiple(t *testing.T) {
	repo := setupRepo(t)
	base := revParse(t, repo, "HEAD")
	commit(t, repo, "first")
	commit(t, repo, "second")
	commit(t, repo, "third")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"G first", "G second", "G third"}
	if got := unpushedLog(t, repo); !slices.Equal(got, want) {
		t.Errorf("unpushed log = %v, want %v", got, want)
	}
	if got := revParse(t, repo, "HEAD~3"); got != base {
		t.Errorf("pushed base rewritten: %s -> %s", base, got)
	}
}

func TestRunSkipsOtherAuthors(t *testing.T) {
	repo := setupRepo(t)
	commit(t, repo, "mine first")
	commit(t, repo, "theirs", "user.name=Other", "user.email=other@example.com")
	commit(t, repo, "mine second")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"G mine first", "N theirs", "G mine second"}
	if got := unpushedLog(t, repo); !slices.Equal(got, want) {
		t.Errorf("unpushed log = %v, want %v", got, want)
	}
	if got := git(t, repo, "log", "-1", "--format=%an <%ae>", "HEAD^"); got != "Other <other@example.com>" {
		t.Errorf("author of other's commit changed: %s", got)
	}
}

func TestRunSkipsAlreadySignedBelowUnsignedHead(t *testing.T) {
	repo := setupRepo(t)
	signedCommit(t, repo, "already signed")
	signedHash := revParse(t, repo, "HEAD")
	commit(t, repo, "unsigned head")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"G already signed", "G unsigned head"}
	if got := unpushedLog(t, repo); !slices.Equal(got, want) {
		t.Errorf("unpushed log = %v, want %v", got, want)
	}
	// Only HEAD needed signing, so the signed commit must not be rewritten.
	if got := revParse(t, repo, "HEAD^"); got != signedHash {
		t.Errorf("already-signed commit rewritten: %s -> %s", signedHash, got)
	}
}

// Commits are re-created one by one before the branch moves, so a signing
// failure partway through (e.g. the signing key is unusable) must leave the
// branch where it was.
func TestRunLeavesBranchAloneWhenSigningFails(t *testing.T) {
	repo := setupRepo(t)
	commit(t, repo, "first")
	commit(t, repo, "second")
	head := revParse(t, repo, "HEAD")
	git(t, repo, "config", "--global", "user.signingkey", filepath.Join(repo, "no-such-key"))

	if err := run(); err == nil {
		t.Fatal("run succeeded despite broken signing key")
	}

	if got := revParse(t, repo, "HEAD"); got != head {
		t.Errorf("HEAD moved: %s -> %s", head, got)
	}
}

func TestRunThenPushUpdatesRemote(t *testing.T) {
	repo := setupRepo(t)
	origin := filepath.Join(filepath.Dir(repo), "origin.git")
	commit(t, repo, "unsigned head")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if err := push(false); err != nil {
		t.Fatalf("push: %v", err)
	}

	if local, remote := revParse(t, repo, "HEAD"), revParse(t, origin, "main"); local != remote {
		t.Errorf("remote main = %s, want %s", remote, local)
	}
}

// push must behave like `git push origin HEAD`, so a push.default that makes a
// bare `git push` refuse to pick a refspec must not affect it.
func TestPushIgnoresPushDefault(t *testing.T) {
	repo := setupRepo(t)
	origin := filepath.Join(filepath.Dir(repo), "origin.git")
	git(t, repo, "config", "push.default", "nothing")
	commit(t, repo, "unsigned head")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if err := push(false); err != nil {
		t.Fatalf("push: %v", err)
	}

	if local, remote := revParse(t, repo, "HEAD"), revParse(t, origin, "main"); local != remote {
		t.Errorf("remote main = %s, want %s", remote, local)
	}
}

// A brand-new repository that has `git remote add origin` but has never
// pushed has no upstream and no remote-tracking refs, so every commit is
// unpushed and must be signed.
func TestRunSignsAllCommitsInRepoWithoutUpstream(t *testing.T) {
	tmp, origin := setupEnv(t)
	repo := filepath.Join(tmp, "repo")
	git(t, tmp, "init", repo)
	git(t, repo, "remote", "add", "origin", origin)
	commit(t, repo, "first")
	commit(t, repo, "second")
	git(t, repo, "branch", "-M", "main")
	t.Chdir(repo)

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"G first", "G second"}
	if got := strings.Split(git(t, repo, "log", "--reverse", "--format=%G? %s"), "\n"); !slices.Equal(got, want) {
		t.Errorf("log = %v, want %v", got, want)
	}
}

// A local branch created off a pushed branch without an upstream must only
// sign the commits that are not on any remote-tracking branch; the pushed
// history below the fork point must stay untouched.
func TestRunWithoutUpstreamStopsAtRemoteTrackingRefs(t *testing.T) {
	repo := setupRepo(t)
	commit(t, repo, "pushed but unsigned")
	git(t, repo, "push", "origin", "main")
	base := revParse(t, repo, "HEAD")
	git(t, repo, "checkout", "-b", "feature")
	commit(t, repo, "feature work")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"G feature work"}
	if got := unpushedLog(t, repo); !slices.Equal(got, want) {
		t.Errorf("unpushed log = %v, want %v", got, want)
	}
	if got := revParse(t, repo, "HEAD^"); got != base {
		t.Errorf("pushed commit rewritten: %s -> %s", base, got)
	}
	if got := git(t, repo, "log", "-1", "--format=%G?", "HEAD^"); got != "N" {
		t.Errorf("pushed commit signed: status %q", got)
	}
}

// An intentionally empty commit (typically the root `init` commit of a fresh
// repository) has no parent to fall back on and no change of its own, and must
// still be signed.
func TestRunSignsEmptyRootCommit(t *testing.T) {
	tmp, origin := setupEnv(t)
	repo := filepath.Join(tmp, "repo")
	git(t, tmp, "init", repo)
	git(t, repo, "remote", "add", "origin", origin)
	git(t, repo, "commit", "--allow-empty", "-m", "init")
	commit(t, repo, "second")
	t.Chdir(repo)

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"G init", "G second"}
	if got := strings.Split(git(t, repo, "log", "--reverse", "--format=%G? %s"), "\n"); !slices.Equal(got, want) {
		t.Errorf("log = %v, want %v", got, want)
	}
}

func TestRunSignsEmptyHead(t *testing.T) {
	repo := setupRepo(t)
	git(t, repo, "commit", "--allow-empty", "-m", "empty head")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"G empty head"}
	if got := unpushedLog(t, repo); !slices.Equal(got, want) {
		t.Errorf("unpushed log = %v, want %v", got, want)
	}
}

// datedCommit sets the dates only on the commit process: exporting them via
// t.Setenv would leak into run() and mask a signing step that resets them.
func datedCommit(t *testing.T, repo, msg, authorDate, committerDate string, extraConfig ...string) {
	t.Helper()
	f := filepath.Join(repo, "file.txt")
	if err := os.WriteFile(f, []byte(msg+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "file.txt")
	args := []string{}
	for _, c := range extraConfig {
		args = append(args, "-c", c)
	}
	cmd := exec.Command("git", append(args, "commit", "-m", msg)...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+authorDate, "GIT_COMMITTER_DATE="+committerDate)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
}

// unpushedDates returns "subject author-date committer-date" lines for
// origin/main..HEAD in oldest-first order.
func unpushedDates(t *testing.T, repo string) []string {
	t.Helper()
	return strings.Split(git(t, repo, "log", "--reverse", "--format=%s %aI %cI", "origin/main..HEAD"), "\n")
}

// Signing must not touch the committer date, so a HEAD whose committer date
// already differs from its author date (e.g. amended earlier) keeps it as is.
func TestRunPreservesCommitterDateOfHead(t *testing.T) {
	repo := setupRepo(t)
	datedCommit(t, repo, "head", "2020-01-01T00:00:00Z", "2020-01-02T00:00:00Z")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"head 2020-01-01T00:00:00Z 2020-01-02T00:00:00Z"}
	if got := unpushedDates(t, repo); !slices.Equal(got, want) {
		t.Errorf("dates = %v, want %v", got, want)
	}
	if got := unpushedLog(t, repo); !slices.Equal(got, []string{"G head"}) {
		t.Errorf("unpushed log = %v", got)
	}
}

// A history that diverges from origin (e.g. re-signed after an earlier push)
// is rejected by a plain push and only goes through with force.
func TestPushForceOverwritesDivergedRemote(t *testing.T) {
	repo := setupRepo(t)
	origin := filepath.Join(filepath.Dir(repo), "origin.git")
	commit(t, repo, "pushed")
	git(t, repo, "push", "origin", "main")
	git(t, repo, "commit", "--amend", "-m", "rewritten")

	if err := push(false); err == nil {
		t.Fatal("non-force push of a diverged history succeeded")
	}
	if err := push(true); err != nil {
		t.Fatalf("push(true): %v", err)
	}

	if local, remote := revParse(t, repo, "HEAD"), revParse(t, origin, "main"); local != remote {
		t.Errorf("remote main = %s, want %s", remote, local)
	}
}

func TestForceWithoutPushIsRejected(t *testing.T) {
	setupRepo(t)
	t.Cleanup(func() { doPush, doForce = false, false })
	Cmd.SetArgs([]string{"-f"})
	Cmd.SilenceUsage = true

	if err := Cmd.Execute(); err == nil {
		t.Fatal("-f without --push succeeded")
	}
}

// unpushedSnapshot captures everything about origin/main..HEAD that signing
// must leave alone: tree, identities, both dates, parent count and message.
func unpushedSnapshot(t *testing.T, repo string) string {
	t.Helper()
	return git(t, repo, "log", "--topo-order", "--format=%T|%an <%ae> %aI|%cn <%ce> %cI|%p|%B%x00", "origin/main..HEAD")
}

// stripParents drops the abbreviated parent hashes from a snapshot, keeping
// only how many there are: the hashes legitimately change when signing.
func stripParents(snapshot string) string {
	var b strings.Builder
	for record := range strings.SplitSeq(snapshot, "\x00") {
		fields := strings.SplitN(record, "|", 5)
		if len(fields) == 5 {
			fields[3] = strconv.Itoa(len(strings.Fields(fields[3])))
		}
		b.WriteString(strings.Join(fields, "|"))
		b.WriteByte(0)
	}
	return b.String()
}

// mergeSide merges the side branch into the current one. A conflict in
// file.txt is resolved by hand with the given content; extra files are staged
// into the merge commit on top of whatever the merge produced.
func mergeSide(t *testing.T, repo, resolved string, extra map[string]string) {
	t.Helper()
	cmd := exec.Command("git", "merge", "--no-ff", "--no-commit", "side")
	cmd.Dir = repo
	_ = cmd.Run()
	if resolved != "" {
		if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte(resolved), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "add", "file.txt")
	}
	for name, content := range extra {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "add", name)
	}
	git(t, repo, "commit", "-m", "merge side")
}

// Re-merging would hit the same conflict again with the resolution nowhere to
// be found, so a hand-resolved merge must be carried over as is.
func TestRunSignsAcrossHandResolvedMerge(t *testing.T) {
	repo := setupRepo(t)
	commit(t, repo, "before")
	git(t, repo, "checkout", "-b", "side")
	commit(t, repo, "side work")
	git(t, repo, "checkout", "main")
	commit(t, repo, "main work")
	mergeSide(t, repo, "resolved by hand\n", nil)
	commit(t, repo, "after")
	before := stripParents(unpushedSnapshot(t, repo))

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	if got := stripParents(unpushedSnapshot(t, repo)); got != before {
		t.Errorf("history changed:\n got %q\nwant %q", got, before)
	}
	for _, line := range strings.Split(git(t, repo, "log", "--format=%G? %s", "origin/main..HEAD"), "\n") {
		if !strings.HasPrefix(line, "G ") {
			t.Errorf("commit not signed: %s", line)
		}
	}
	if got := git(t, repo, "status", "--porcelain"); got != "" {
		t.Errorf("working tree not clean after signing:\n%s", got)
	}
}

// A merge commit can carry changes that neither parent has even when the
// merge itself is clean; re-merging would silently drop them.
func TestRunKeepsChangesMadeInMergeCommit(t *testing.T) {
	repo := setupRepo(t)
	commit(t, repo, "before")
	git(t, repo, "checkout", "-b", "side")
	if err := os.WriteFile(filepath.Join(repo, "side.txt"), []byte("side\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "side.txt")
	git(t, repo, "commit", "-m", "side work")
	git(t, repo, "checkout", "main")
	mergeSide(t, repo, "", map[string]string{"extra.txt": "only in the merge\n"})
	tree := revParse(t, repo, "HEAD^{tree}")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	if got := revParse(t, repo, "HEAD^{tree}"); got != tree {
		t.Errorf("tree of the merge commit changed: %s -> %s", tree, got)
	}
	if got := git(t, repo, "log", "-1", "--format=%G?"); got != "G" {
		t.Errorf("merge commit not signed: status %q", got)
	}
}

// Rewriting an ancestor invalidates the signature of every descendant, so an
// already-signed commit of yours sitting on top of an unsigned one has to be
// signed again.
func TestRunResignsSignedCommitAboveUnsignedOne(t *testing.T) {
	repo := setupRepo(t)
	commit(t, repo, "unsigned")
	signedCommit(t, repo, "already signed")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"G unsigned", "G already signed"}
	if got := unpushedLog(t, repo); !slices.Equal(got, want) {
		t.Errorf("unpushed log = %v, want %v", got, want)
	}
}

// Signing never goes through the index, so staged work must neither block it
// nor leak into the signed commit.
func TestRunLeavesStagedChangesAlone(t *testing.T) {
	repo := setupRepo(t)
	commit(t, repo, "unsigned head")
	tree := revParse(t, repo, "HEAD^{tree}")
	if err := os.WriteFile(filepath.Join(repo, "staged.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "staged.txt")

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	if got := revParse(t, repo, "HEAD^{tree}"); got != tree {
		t.Errorf("staged change leaked into the signed commit: tree %s -> %s", tree, got)
	}
	if got := git(t, repo, "status", "--porcelain"); got != "A  staged.txt" {
		t.Errorf("status = %q, want the file still staged", got)
	}
	if got := unpushedLog(t, repo); !slices.Equal(got, []string{"G unsigned head"}) {
		t.Errorf("unpushed log = %v", got)
	}
}

// Committer identity and date belong to whoever made the commit; signing
// rewrites the object but must not claim either.
func TestRunPreservesCommitterOfEveryRewrittenCommit(t *testing.T) {
	repo := setupRepo(t)
	datedCommit(t, repo, "first", "2020-01-01T00:00:00Z", "2020-01-11T00:00:00+09:00")
	datedCommit(t, repo, "theirs", "2020-01-02T00:00:00Z", "2020-01-12T00:00:00Z", "user.name=Other", "user.email=other@example.com")
	datedCommit(t, repo, "second", "2020-01-03T00:00:00Z", "2020-01-13T00:00:00Z")
	before := stripParents(unpushedSnapshot(t, repo))

	if err := run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	if got := stripParents(unpushedSnapshot(t, repo)); got != before {
		t.Errorf("history changed:\n got %q\nwant %q", got, before)
	}
	if got := unpushedLog(t, repo); !slices.Equal(got, []string{"G first", "N theirs", "G second"}) {
		t.Errorf("unpushed log = %v", got)
	}
}
