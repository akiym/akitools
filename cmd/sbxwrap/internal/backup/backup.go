// Package backup copies agent session logs (claude, codex, opencode) out of
// sandboxes by reading the containerd ext4 images directly, so no sandbox is
// started or otherwise touched.
package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	diskfs "github.com/diskfs/go-diskfs"
	"github.com/diskfs/go-diskfs/disk"
	"github.com/diskfs/go-diskfs/filesystem"
)

// Layout under the Docker Sandboxes containerd root:
//
//	com.docker.volume.driver.v1.block/images/sandbox-plugin-<name>-claude-<hash>.img
//	    per-sandbox Claude Code block volumes (ext4, written live). Only the
//	    projects volume has '-<encoded-cwd>' dirs at its root; the sibling
//	    sessions/todos/statsig/shell-snapshots volumes stay empty there.
//	    Only sandboxes created before the v3 kits (sbx 0.51) have them.
//	io.containerd.snapshotter.v1.erofs/snapshots/<N>/rwlayer.img
//	    per-container writable overlay layer (ext4) holding Codex sessions,
//	    the opencode db and, in a sandbox without the volumes above, Claude
//	    Code's projects under /upper/home/agent/..., flushed on stop/destroy.
//	    Snapshot numbers cannot be attributed to a sandbox without parsing
//	    containerd's bolt metadata, so every snapshot is scanned instead.
const (
	volumeImagesRel = "com.docker.volume.driver.v1.block/images"
	snapshotsRel    = "io.containerd.snapshotter.v1.erofs/snapshots"

	claudeProjectsInner = "upper/home/agent/.claude/projects"
	codexSessionsInner  = "upper/home/agent/.codex/sessions"
	opencodeDBInner     = "upper/home/agent/.local/share/opencode/opencode.db"
)

// printFiles lists freshly copied files relative to the backup root.
func printFiles(root string, files []string) {
	for _, f := range files {
		rel, err := filepath.Rel(root, f)
		if err != nil {
			rel = f
		}
		fmt.Printf("  %s\n", rel)
	}
}

// ContainerdRoot locates the containerd root of the Docker Sandboxes daemon.
func ContainerdRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(home, "Library", "Application Support",
		"com.docker.sandboxes", "sandboxes", "sandboxd", "containerd", "root")
	if _, err := os.Stat(root); err != nil {
		return "", fmt.Errorf("containerd root not found: %w", err)
	}
	return root, nil
}

type ext4Image struct {
	disk *disk.Disk
	fsys filesystem.FileSystem
}

func openExt4(imgPath string) (*ext4Image, error) {
	d, err := diskfs.Open(imgPath, diskfs.WithOpenMode(diskfs.ReadOnly))
	if err != nil {
		return nil, err
	}
	fsys, err := d.GetFilesystem(0)
	if err != nil {
		d.Close()
		return nil, err
	}
	return &ext4Image{disk: d, fsys: fsys}, nil
}

func (i *ext4Image) Close() error {
	return i.disk.Close()
}

// readFile reads a whole file out of fsys in a single Read call.
//
// go-diskfs's ext4 File.Read panics ("makeslice: len out of range") when a
// read starts exactly at an extent boundary, which fs.ReadFile triggers on
// any multi-extent file via io.ReadAll's repeated small reads. A single
// full-size Read never re-enters at a nonzero offset, avoiding the bug.
func readFile(fsys fs.FS, p string) ([]byte, error) {
	f, err := fsys.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	buf := make([]byte, info.Size())
	if _, err := io.ReadFull(f, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// Snapshots extracts Claude Code projects, Codex sessions and opencode
// databases from every
// snapshot's rwlayer.img into the backup root, returning the number of files
// saved. It covers every sandbox at once: a snapshot cannot be attributed to
// one.
func Snapshots(croot, root string) (int, error) {
	entries, err := os.ReadDir(filepath.Join(croot, snapshotsRel))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	total := 0
	var failed []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		img := filepath.Join(croot, snapshotsRel, e.Name(), "rwlayer.img")
		if _, err := os.Stat(img); err != nil {
			continue
		}
		n, err := backupSnapshot(img, root)
		total += n
		if err != nil {
			fmt.Printf("warning: snapshot %s: %s\n", e.Name(), err)
			failed = append(failed, e.Name())
		}
	}
	if len(failed) > 0 {
		return total, fmt.Errorf("failed to backup snapshots: %s", strings.Join(failed, ", "))
	}
	return total, nil
}

func backupSnapshot(img, root string) (n int, err error) {
	// go-diskfs panics on some ext4 layouts; contain it to this snapshot.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()

	ext4, err := openExt4(img)
	if err != nil {
		return 0, err
	}
	defer ext4.Close()
	for _, tree := range []struct{ src, dst string }{
		{claudeProjectsInner, filepath.Join(root, "claude", "projects")},
		{codexSessionsInner, filepath.Join(root, "codex", "sessions")},
	} {
		files, err := copyTree(ext4.fsys, tree.src, tree.dst)
		printFiles(root, files)
		n += len(files)
		if err != nil {
			return n, err
		}
	}
	saved, err := backupOpencodeDB(ext4.fsys, root)
	printFiles(root, saved)
	n += len(saved)
	return n, err
}

// backupOpencodeDB copies opencode.db (+ WAL/SHM sidecars) out of a rwlayer
// filesystem. Snapshots cannot be attributed to a sandbox, so the file is
// named by the hash of the main db, which also makes re-runs idempotent.
func backupOpencodeDB(fsys fs.FS, root string) ([]string, error) {
	db, err := readFile(fsys, opencodeDBInner)
	if err != nil {
		return nil, nil
	}
	sum := sha256.Sum256(db)
	dst := filepath.Join(root, "opencode", hex.EncodeToString(sum[:6])+".opencode.db")
	if err := writeFile(dst, db); err != nil {
		return nil, err
	}
	saved := []string{dst}
	for _, suffix := range []string{"-wal", "-shm"} {
		data, err := readFile(fsys, opencodeDBInner+suffix)
		if err != nil {
			continue
		}
		if err := writeFile(dst+suffix, data); err != nil {
			return saved, err
		}
		saved = append(saved, dst+suffix)
	}
	return saved, nil
}

// Claude copies the named sandbox's Claude Code project volumes into the
// backup root, returning the number of files saved.
func Claude(name, croot, root string) (int, error) {
	total := 0
	for _, img := range claudeVolumeImages(croot, name) {
		files, err := backupVolume(img, filepath.Join(root, "claude", "projects"))
		printFiles(root, files)
		total += len(files)
		if err != nil {
			return total, fmt.Errorf("%s: %w", filepath.Base(img), err)
		}
	}
	return total, nil
}

func backupVolume(img, dstRoot string) (files []string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()

	ext4, err := openExt4(img)
	if err != nil {
		fmt.Printf("skip %s: %s\n", filepath.Base(img), err)
		return nil, nil
	}
	defer ext4.Close()
	return backupClaudeVolume(ext4.fsys, dstRoot)
}

// claudeVolumeImages lists the block volume images belonging to the named
// sandbox. The sandbox name may contain '-', so match on the full prefix.
func claudeVolumeImages(croot, name string) []string {
	dir := filepath.Join(croot, volumeImagesRel)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	prefix := "sandbox-plugin-" + name + "-claude-"
	var out []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), ".img") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// backupClaudeVolume copies every '-<encoded-cwd>' project dir found at the
// volume root. Non-projects volumes (sessions/todos/...) have none and
// contribute nothing.
func backupClaudeVolume(fsys fs.FS, dstRoot string) ([]string, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var copied []string
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "-") {
			continue
		}
		files, err := copyTree(fsys, e.Name(), filepath.Join(dstRoot, e.Name()))
		copied = append(copied, files...)
		if err != nil {
			return copied, err
		}
	}
	return copied, nil
}

// copyTree merge-copies all regular files under src (a directory inside fsys)
// into dstRoot, preserving mtimes, and returns the destination paths. A
// missing src is not an error.
func copyTree(fsys fs.FS, src, dstRoot string) ([]string, error) {
	var copied []string
	err := fs.WalkDir(fsys, src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == src {
				return fs.SkipAll
			}
			return err
		}
		if d.IsDir() {
			if d.Name() == "lost+found" {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel := strings.TrimPrefix(p, src)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			rel = path.Base(p)
		}
		data, err := readFile(fsys, p)
		if err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}
		dst := filepath.Join(dstRoot, filepath.FromSlash(rel))
		if err := writeFile(dst, data); err != nil {
			return err
		}
		if info, err := d.Info(); err == nil {
			_ = os.Chtimes(dst, info.ModTime(), info.ModTime())
		}
		copied = append(copied, dst)
		return nil
	})
	return copied, err
}

// writeFile keeps backups unreadable by other users: these files are agent
// conversation logs, which carry whatever the sessions touched (source,
// tokens pasted into prompts, tool output).
func writeFile(dst string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600)
}
