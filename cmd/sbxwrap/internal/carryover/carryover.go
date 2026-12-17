// Package carryover moves an agent's home state from a sandbox about to be
// removed by --recreate into its replacement. sbx drops the sandbox's root
// filesystem and its kit volumes together on `sbx rm`, so the state goes
// through a tarball on the host: written by tar inside the old sandbox,
// unpacked by tar inside the new one, both over `sbx exec` stdio.
package carryover

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// Snapshot is the host-side copy of one sandbox's home state. ClaudeJSON and
// Persistent are "" when the sandbox had no ~/.claude.json or an empty
// /etc/sandbox-persistent.sh.
type Snapshot struct {
	Tar        string
	ClaudeJSON string
	Persistent string

	// Meta is the path of the record of Origin kept beside the tar.
	Meta   string
	Origin Origin
}

// Remove deletes the snapshot's files.
func (s *Snapshot) Remove() {
	for _, path := range []string{s.Tar, s.ClaudeJSON, s.Persistent, s.Meta} {
		if path != "" {
			_ = os.Remove(path)
		}
	}
}

// Dir is where snapshots wait between the old sandbox's removal and the new
// one's creation, and where they stay when restoring fails.
func Dir() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "sbxwrap", "carryover"), nil
}

// Excludes returns the tar --exclude patterns, relative to home, for a
// carry-over: every file the agent's kits ship under files/home — creation
// has just put the current version there, which the snapshot's copy must not
// overwrite — and extra.
func Excludes(root string, kits []string, extra []string) ([]string, error) {
	excludes := slices.Clone(extra)
	for _, kit := range kits {
		base := filepath.Join(root, "kits", kit, "files", "home")
		if _, err := os.Stat(base); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(base, path)
			if err != nil {
				return err
			}
			excludes = append(excludes, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("kit %s: %w", kit, err)
		}
	}
	slices.Sort(excludes)
	return slices.Compact(excludes), nil
}

// claudeJSONScript prints ~/.claude.json, or nothing when there is none —
// cat alone would fail the exec and read as an error.
const claudeJSONScript = "test -f " + sbx.Home + "/.claude.json || exit 0; cat " + sbx.Home + "/.claude.json"

const stampLayout = "20060102-150405"

// Save writes the home state of origin's sandbox under dir. The names carry
// a timestamp so a snapshot kept after a failed restore is not overwritten
// by the next recreate's, which would hold the replacement's empty state.
func Save(origin Origin, paths, excludes []string, dir string, now time.Time) (*Snapshot, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	sandbox := origin.Sandbox
	base := filepath.Join(dir, sandbox+"-"+now.Format(stampLayout))
	snap := &Snapshot{Tar: base + ".tar", Origin: origin}
	if err := capture(snap.Tar, "exec", sandbox, "--", "bash", "-c", saveScript(sbx.Home, paths, excludes)); err != nil {
		return nil, fmt.Errorf("save home: %w", err)
	}
	var err error
	if snap.ClaudeJSON, err = captureOptional(base+".claude.json", sandbox, claudeJSONScript); err != nil {
		snap.Remove()
		return nil, fmt.Errorf("save ~/.claude.json: %w", err)
	}
	if snap.Persistent, err = captureOptional(base+".persistent.sh", sandbox, persistentScript); err != nil {
		snap.Remove()
		return nil, fmt.Errorf("save %s: %w", persistentPath, err)
	}
	// Written last, so a snapshot carrying a record is a complete one.
	if err := writeMeta(base+metaSuffix, origin); err != nil {
		snap.Remove()
		return nil, fmt.Errorf("save the snapshot record: %w", err)
	}
	snap.Meta = base + metaSuffix
	return snap, nil
}

// captureOptional runs script in the sandbox into path and returns path, or
// "" when the script printed nothing.
func captureOptional(path, sandbox, script string) (string, error) {
	if err := capture(path, "exec", sandbox, "--", "bash", "-c", script); err != nil {
		return "", err
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 0 {
		return path, nil
	}
	_ = os.Remove(path)
	return "", nil
}

// saveScript tars the paths that exist under home. Missing roots are dropped
// first because tar fails on them, and `-T /dev/null` keeps an archive with
// no roots at all valid instead of tar refusing to write an empty one.
//
// The excludes are anchored to the archive root with wildcards stopping at
// '/', so ".claude/settings.json" does not take out a same-named file deeper
// in a project tree. Only lost+found (the root of each ext4 kit volume) is
// matched at any depth. A file changing while it is read makes tar exit 1,
// which is expected for live session logs; only 2 and up is a failure.
func saveScript(home string, paths, excludes []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "cd %s || exit 1\nset --\n", sbx.ShellQuote(home))
	for _, path := range paths {
		fmt.Fprintf(&b, "[ -e %[1]s ] && set -- \"$@\" %[1]s\n", sbx.ShellQuote(path))
	}
	b.WriteString("tar -cf - --warning=no-file-changed --anchored --no-wildcards-match-slash")
	for _, exclude := range excludes {
		b.WriteString(" --exclude=" + sbx.ShellQuote(exclude))
	}
	b.WriteString(" --no-anchored --exclude=lost+found -T /dev/null \"$@\"\n")
	b.WriteString("rc=$?\n[ \"$rc\" -le 1 ] || exit \"$rc\"\n")
	return b.String()
}

// capture runs sbx with stdout going to path, through a sibling temp file so
// a failed run leaves nothing behind that could pass for a snapshot.
func capture(path string, args ...string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	runErr := sbx.Stream(nil, tmp, args...)
	if err := tmp.Close(); err != nil && runErr == nil {
		runErr = err
	}
	if runErr != nil {
		return runErr
	}
	return os.Rename(tmp.Name(), path)
}

// RestoreHome unpacks the tarball into the sandbox's home.
func RestoreHome(sandbox, tarPath string) error {
	f, err := os.Open(tarPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return sbx.Stream(f, nil, "exec", "-i", sandbox, "--", "tar", "-C", sbx.Home, "-xpf", "-")
}
