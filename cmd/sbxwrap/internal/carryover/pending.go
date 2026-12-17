package carryover

import (
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/atomicfs"
)

// Origin says which sandbox a snapshot was taken from, so a later launch can
// tell whether a snapshot left behind by a failed --recreate belongs to the
// sandbox it has just created.
type Origin struct {
	Agent     string `json:"agent"`
	Sandbox   string `json:"sandbox"`
	Workspace string `json:"workspace"`

	// Kept is set once a restore into some sandbox has been attempted and
	// failed: the snapshot then stays for a manual restore, but must not be
	// picked up again by the next sandbox created for the workspace.
	Kept bool `json:"kept,omitempty"`
}

const metaSuffix = ".meta.json"

var snapshotTar = regexp.MustCompile(`^(.+)-[0-9]{8}-[0-9]{6}\.tar$`)

func writeMeta(path string, origin Origin) error {
	data, err := json.Marshal(origin)
	if err != nil {
		return err
	}
	return atomicfs.WriteFile(path, append(data, '\n'), 0o600)
}

func readMeta(path string) (Origin, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Origin{}, false, nil
	}
	if err != nil {
		return Origin{}, false, err
	}
	var origin Origin
	if err := json.Unmarshal(data, &origin); err != nil {
		return Origin{}, false, err
	}
	return origin, true, nil
}

// Keep records that restoring the snapshot failed, so it stays on disk for a
// manual restore without being adopted by a later sandbox.
func (s *Snapshot) Keep() error {
	if s.Meta == "" {
		return nil
	}
	s.Origin.Kept = true
	return writeMeta(s.Meta, s.Origin)
}

// Restored drops the tar and its record once the tar is in a sandbox. The
// files kept beside it are each removed by whoever restores them.
func (s *Snapshot) Restored() {
	for _, path := range []string{s.Tar, s.Meta} {
		if path != "" {
			_ = os.Remove(path)
		}
	}
}

// FindPending returns the latest snapshot in dir that a failed --recreate
// left without a sandbox to restore it into, and that belongs to the agent's
// newly created sandbox: taken from the same workspace, or from a sandbox of
// the same name. Snapshots saved before origins were recorded carry no
// record and are matched by sandbox name alone. others counts the older
// matches that are left where they are.
func FindPending(dir, agent, sandbox, workspace string) (snap *Snapshot, others int, err error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	type match struct{ base, sandbox string }
	var matches []match
	for _, entry := range entries {
		m := snapshotTar.FindStringSubmatch(entry.Name())
		if m == nil || entry.IsDir() {
			continue
		}
		base := filepath.Join(dir, strings.TrimSuffix(entry.Name(), ".tar"))
		origin, ok, err := readMeta(base + metaSuffix)
		if err != nil {
			return nil, 0, err
		}
		if ok {
			if origin.Kept || origin.Agent != agent || (origin.Workspace != workspace && origin.Sandbox != sandbox) {
				continue
			}
		} else if m[1] != sandbox {
			continue
		}
		matches = append(matches, match{base, m[1]})
	}
	if len(matches) == 0 {
		return nil, 0, nil
	}
	// Matches may come from differently named sandboxes, so only the
	// timestamp suffix orders them; it sorts lexically.
	latest := slices.MaxFunc(matches, func(a, b match) int {
		return strings.Compare(a.base[len(a.base)-len(stampLayout):], b.base[len(b.base)-len(stampLayout):])
	})
	base := latest.base
	// A record-less snapshot gets one written by Keep, so a failed restore
	// stops it from being adopted again just the same.
	snap = &Snapshot{Tar: base + ".tar", Meta: base + metaSuffix, Origin: Origin{Agent: agent, Sandbox: latest.sandbox}}
	if origin, ok, err := readMeta(snap.Meta); err != nil {
		return nil, 0, err
	} else if ok {
		snap.Origin = origin
	}
	for path, field := range map[string]*string{base + ".claude.json": &snap.ClaudeJSON, base + ".persistent.sh": &snap.Persistent} {
		if _, err := os.Stat(path); err == nil {
			*field = path
		}
	}
	return snap, len(matches) - 1, nil
}
