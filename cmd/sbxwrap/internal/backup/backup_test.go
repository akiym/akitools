package backup

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// extractFixtures unpacks testdata/sbx-images.tar.gz (ext4 images built with
// mkfs.ext4 -d) into a temp dir and returns the paths of the two images.
func extractFixtures(t *testing.T) (projectsVolume, rwlayer string) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "sbx-images.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		out, err := os.Create(filepath.Join(dir, filepath.Base(hdr.Name)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, tr); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "projects-volume.img"), filepath.Join(dir, "rwlayer.img")
}

// fixtureContainerdRoot lays out a containerd root with the fixture images:
// a Claude projects volume for sandbox "claude-tg" and one snapshot rwlayer.
func fixtureContainerdRoot(t *testing.T) string {
	t.Helper()
	vol, rw := extractFixtures(t)
	croot := t.TempDir()

	volDir := filepath.Join(croot, volumeImagesRel)
	if err := os.MkdirAll(volDir, 0o755); err != nil {
		t.Fatal(err)
	}
	copyHostFile(t, vol, filepath.Join(volDir, "sandbox-plugin-claude-tg-claude-691d2fcf7e8e.img"))

	snapDir := filepath.Join(croot, snapshotsRel, "12")
	if err := os.MkdirAll(snapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	copyHostFile(t, rw, filepath.Join(snapDir, "rwlayer.img"))
	if err := os.MkdirAll(filepath.Join(croot, snapshotsRel, "13"), 0o755); err != nil {
		t.Fatal(err)
	}
	return croot
}

func copyHostFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBackupClaudeVolume(t *testing.T) {
	croot := fixtureContainerdRoot(t)
	root := t.TempDir()

	imgs := claudeVolumeImages(croot, "claude-tg")
	if len(imgs) != 1 {
		t.Fatalf("claudeVolumeImages: got %v", imgs)
	}
	if claudeVolumeImages(croot, "claude") != nil {
		t.Error("prefix of a sandbox name must not match")
	}
	if claudeVolumeImages(croot, "other") != nil {
		t.Error("unrelated sandbox must not match")
	}

	ext4, err := openExt4(imgs[0])
	if err != nil {
		t.Fatal(err)
	}
	defer ext4.Close()
	files, err := backupClaudeVolume(ext4.fsys, filepath.Join(root, "claude", "projects"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Errorf("copied %v, want 2 files", files)
	}

	session := filepath.Join(root, "claude", "projects", "-Users-akiym-myproj", "11111111-2222-3333-4444-555555555555.jsonl")
	data, err := os.ReadFile(session)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"cwd":"/Users/akiym/myproj"`; !strings.Contains(string(data), want) {
		t.Errorf("session content missing %q: %s", want, data)
	}
	if _, err := os.Stat(filepath.Join(root, "claude", "projects", "-Users-akiym-myproj", "agent-aaa.jsonl")); err != nil {
		t.Errorf("subagent file must be backed up too: %v", err)
	}
}

func TestBackupSnapshots(t *testing.T) {
	croot := fixtureContainerdRoot(t)
	root := t.TempDir()

	n, err := Snapshots(croot, root)
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Errorf("saved %d files, want 4 (claude session, rollout, db, wal)", n)
	}

	session := filepath.Join(root, "claude", "projects", "-Users-akiym-newproj",
		"22222222-0000-0000-0000-000000000000.jsonl")
	if _, err := os.ReadFile(session); err != nil {
		t.Errorf("a Claude session kept in the root layer must be backed up: %v", err)
	}

	rollout := filepath.Join(root, "codex", "sessions", "2026", "07", "25",
		"rollout-2026-07-25T00-00-00-01982588-1111-2222-3333-444455556666.jsonl")
	data, err := os.ReadFile(rollout)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"cwd":"/repo"`; !strings.Contains(string(data), want) {
		t.Errorf("rollout content missing %q: %s", want, data)
	}

	ocDir := filepath.Join(root, "opencode")
	entries, err := os.ReadDir(ocDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 2 {
		t.Fatalf("opencode files: got %v, want main db and wal", names)
	}
	db, wal := names[0], names[1]
	if !strings.HasSuffix(db, ".opencode.db") {
		t.Errorf("unexpected db name %q", db)
	}
	if wal != db+"-wal" {
		t.Errorf("wal %q does not match db %q", wal, db)
	}

	// Re-running must be idempotent: same hash-based names, no new files.
	if _, err := Snapshots(croot, root); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir(ocDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("re-run produced extra opencode files: %d", len(entries))
	}
}

func TestBackupSnapshotsMissingRoot(t *testing.T) {
	if _, err := Snapshots(filepath.Join(t.TempDir(), "nope"), t.TempDir()); err != nil {
		t.Fatalf("missing snapshots dir must not fail: %v", err)
	}
}
