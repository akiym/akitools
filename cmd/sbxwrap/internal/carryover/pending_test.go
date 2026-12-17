package carryover

import (
	"os"
	"path/filepath"
	"testing"
)

func writeSnapshot(t *testing.T, dir, base string, origin *Origin) {
	t.Helper()
	writeFile(t, filepath.Join(dir, base+".tar"), "TAR")
	if origin != nil {
		if err := writeMeta(filepath.Join(dir, base+metaSuffix), *origin); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSaveRecordsTheOrigin(t *testing.T) {
	fakeSbx(t, "TARDATA", "", 0)
	dir := t.TempDir()
	origin := Origin{Agent: "claude", Sandbox: "claude-x", Workspace: "/w/x"}

	snap, err := Save(origin, []string{".claude"}, nil, dir, stamp)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, ok, err := readMeta(snap.Meta)
	if err != nil || !ok {
		t.Fatalf("readMeta = %v, %v", ok, err)
	}
	if got != origin {
		t.Errorf("record = %+v, want %+v", got, origin)
	}
}

func TestFindPendingMatchesTheWorkspace(t *testing.T) {
	dir := t.TempDir()
	writeSnapshot(t, dir, "claude-old-20261109-090719", &Origin{Agent: "claude", Sandbox: "claude-old", Workspace: "/w/x"})
	writeFile(t, filepath.Join(dir, "claude-old-20261109-090719.claude.json"), "{}")
	writeSnapshot(t, dir, "claude-y-20261109-090800", &Origin{Agent: "claude", Sandbox: "claude-y", Workspace: "/w/y"})
	writeSnapshot(t, dir, "codex-x-20261109-090800", &Origin{Agent: "codex", Sandbox: "codex-x", Workspace: "/w/x"})

	snap, others, err := FindPending(dir, "claude", "claude-x", "/w/x")
	if err != nil {
		t.Fatalf("FindPending: %v", err)
	}
	if snap == nil {
		t.Fatal("FindPending found nothing")
	}
	base := filepath.Join(dir, "claude-old-20261109-090719")
	if snap.Tar != base+".tar" || snap.ClaudeJSON != base+".claude.json" || snap.Persistent != "" {
		t.Errorf("snapshot = %+v", snap)
	}
	if snap.Origin.Sandbox != "claude-old" {
		t.Errorf("Origin.Sandbox = %q, want claude-old", snap.Origin.Sandbox)
	}
	if others != 0 {
		t.Errorf("others = %d, want 0", others)
	}
}

func TestFindPendingTakesTheLatest(t *testing.T) {
	dir := t.TempDir()
	origin := &Origin{Agent: "claude", Sandbox: "claude-x", Workspace: "/w/x"}
	writeSnapshot(t, dir, "claude-x-20261109-090719", origin)
	writeSnapshot(t, dir, "claude-x-20261110-080000", origin)
	writeSnapshot(t, dir, "claude-a-20261108-000000", &Origin{Agent: "claude", Sandbox: "claude-a", Workspace: "/w/x"})

	snap, others, err := FindPending(dir, "claude", "claude-x", "/w/x")
	if err != nil || snap == nil {
		t.Fatalf("FindPending = %v, %v", snap, err)
	}
	if want := filepath.Join(dir, "claude-x-20261110-080000.tar"); snap.Tar != want {
		t.Errorf("Tar = %q, want %q", snap.Tar, want)
	}
	if others != 2 {
		t.Errorf("others = %d, want 2", others)
	}
}

func TestFindPendingMatchesARecordlessSnapshotByName(t *testing.T) {
	dir := t.TempDir()
	writeSnapshot(t, dir, "claude-x-20261109-090719", nil)
	writeFile(t, filepath.Join(dir, "claude-x-20261109-090719.persistent.sh"), "export A=1\n")
	writeSnapshot(t, dir, "claude-xy-20261109-090719", nil)
	writeFile(t, filepath.Join(dir, "claude-x-20261025-212646.tar.tmp-2570914564"), "")

	snap, others, err := FindPending(dir, "claude", "claude-x", "/w/x")
	if err != nil || snap == nil {
		t.Fatalf("FindPending = %v, %v", snap, err)
	}
	base := filepath.Join(dir, "claude-x-20261109-090719")
	if snap.Tar != base+".tar" || snap.Persistent != base+".persistent.sh" || snap.Meta != base+metaSuffix {
		t.Errorf("snapshot = %+v", snap)
	}
	if snap.Origin.Sandbox != "claude-x" || snap.Origin.Agent != "claude" {
		t.Errorf("Origin = %+v", snap.Origin)
	}
	if others != 0 {
		t.Errorf("others = %d, want 0", others)
	}
}

func TestFindPendingSkipsKeptSnapshots(t *testing.T) {
	dir := t.TempDir()
	writeSnapshot(t, dir, "claude-x-20261109-090719", nil)
	snap, _, err := FindPending(dir, "claude", "claude-x", "/w/x")
	if err != nil || snap == nil {
		t.Fatalf("FindPending = %v, %v", snap, err)
	}
	if err := snap.Keep(); err != nil {
		t.Fatalf("Keep: %v", err)
	}

	snap, _, err = FindPending(dir, "claude", "claude-x", "/w/x")
	if err != nil {
		t.Fatalf("FindPending: %v", err)
	}
	if snap != nil {
		t.Errorf("FindPending adopted a kept snapshot: %+v", snap)
	}
}

func TestFindPendingWithoutDir(t *testing.T) {
	snap, _, err := FindPending(filepath.Join(t.TempDir(), "missing"), "claude", "claude-x", "/w/x")
	if err != nil || snap != nil {
		t.Errorf("FindPending = %v, %v; want nothing", snap, err)
	}
}

func TestRestoredRemovesTheTarAndRecord(t *testing.T) {
	dir := t.TempDir()
	writeSnapshot(t, dir, "claude-x-20261109-090719", &Origin{Agent: "claude", Sandbox: "claude-x", Workspace: "/w/x"})
	writeFile(t, filepath.Join(dir, "claude-x-20261109-090719.claude.json"), "{}")
	snap, _, err := FindPending(dir, "claude", "claude-x", "/w/x")
	if err != nil || snap == nil {
		t.Fatalf("FindPending = %v, %v", snap, err)
	}

	snap.Restored()

	for _, path := range []string{snap.Tar, snap.Meta} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s still exists", path)
		}
	}
	if _, err := os.Stat(snap.ClaudeJSON); err != nil {
		t.Errorf("claude.json was removed with the tar: %v", err)
	}
}
