// Package assets embeds sbxwrap's built-in kits into the binaries
// built from it, so an `sbxwrap` installed with `go install` — whose
// executable sits in GOBIN, nowhere near this checkout — still finds the kits
// it passes to `sbx create`.
//
// The kits are materialised into a content-addressed cache directory, because
// sbx takes `--kit <dir>`, a real path. Editing a built-in kit therefore takes
// effect after a rebuild, not on the next launch.
package assets

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/atomicfs"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// all: keeps the dotfile-named paths the kits ship (files/home/.config/...),
// which embed otherwise skips.
//
//go:embed all:kits
var assets embed.FS

// agentKits are the agent kits sbx resolves names to; a kit directory of one
// of these names would collide with them in a composition.
var agentKits = []string{"claude", "codex", "opencode", "copilot", "cursor", "devin", "docker-agent", "droid", "gemini", "kiro", "shell"}

// tree is a directory of fsys, starting at root, that is laid out at `as` in
// the materialised output.
type tree struct {
	fsys     fs.FS
	root, as string
}

// logical maps a path inside fsys to its path in the output.
func (t tree) logical(path string) string {
	if t.root == "." {
		return path
	}
	return t.as + strings.TrimPrefix(path, t.root)
}

// Root materialises the embedded trees, plus the kits found under
// profileKits, and returns the directory holding them, laid out exactly as the
// repository is: every kit under kits/. profileKits is a directory of
// kit directories; "" or a path that does not exist means none.
func Root(profileKits string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return root(filepath.Join(cache, "sbxwrap", "assets"), profileKits)
}

// CoreKits lists the embedded kits' names in ascending order.
func CoreKits() ([]string, error) {
	entries, err := fs.ReadDir(assets, "kits")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

// confinedFS is a directory whose symlinks may point anywhere inside it but
// not out of it. A profile can sit inside a workspace an agent writes to, and
// a kit's files end up in the sandbox, so a planted symlink would otherwise
// carry any host file there.
type confinedFS struct{ dir string }

func (c confinedFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(c.dir, filepath.FromSlash(name)))
	if err != nil {
		return nil, err
	}
	if resolved != c.dir && !strings.HasPrefix(resolved, c.dir+string(filepath.Separator)) {
		return nil, fmt.Errorf("profile kit file %s resolves outside %s (%s)", name, c.dir, resolved)
	}
	return os.Open(resolved)
}

// profileTrees finds the kits under profileKits: the directories directly
// inside it that hold a spec.yaml.
func profileTrees(profileKits string) ([]tree, error) {
	if profileKits == "" {
		return nil, nil
	}
	resolved, err := filepath.EvalSymlinks(profileKits)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if resolved, err = filepath.Abs(resolved); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(resolved)
	if err != nil {
		return nil, err
	}
	dfs := confinedFS{dir: resolved}
	var trees []tree
	for _, entry := range entries {
		name := entry.Name()
		dir, err := stat(dfs, name)
		if err != nil {
			return nil, err
		}
		if dir == nil || !dir.IsDir() {
			continue
		}
		spec, err := stat(dfs, name+"/spec.yaml")
		if err != nil {
			return nil, err
		}
		if spec == nil || spec.IsDir() {
			continue
		}
		if slices.Contains(agentKits, name) {
			return nil, fmt.Errorf("profile kit %q is named after the %s agent kit", name, name)
		}
		if _, err := fs.Stat(assets, "kits/"+name); err == nil {
			return nil, fmt.Errorf("profile kit %q collides with the embedded kit of the same name", name)
		}
		trees = append(trees, tree{fsys: dfs, root: name, as: "kits/" + name})
	}
	return trees, nil
}

// stat is fs.Stat with a missing path reported as nil info, not an error.
func stat(fsys fs.FS, name string) (fs.FileInfo, error) {
	info, err := fs.Stat(fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return info, err
}

// root extracts the trees under base, keyed by their content digest, and
// returns the extracted directory. An existing directory for the digest is
// reused: same content, same bytes on disk.
func root(base, profileKits string) (string, error) {
	profile, err := profileTrees(profileKits)
	if err != nil {
		return "", err
	}
	trees := append([]tree{{fsys: assets, root: ".", as: "."}}, profile...)
	sum, err := digest(trees)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, sum)
	err = atomicfs.Dir(dir, func(tmp string) error {
		sweepStale(base)
		return extract(tmp, trees)
	})
	if err != nil {
		return "", err
	}
	return dir, nil
}

// sweepStale removes staging directories a previous run left behind. The
// cleanup in atomicfs.Dir does not survive a signal, so an interrupt during
// the first extraction after a rebuild orphans one for good. Only long-idle
// ones are touched: extraction takes milliseconds, so an hour cannot catch a
// concurrent launch mid-write. Superseded digest directories are deliberately
// left alone — another launcher may still be reading one.
func sweepStale(base string) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.Contains(entry.Name(), ".tmp-") {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(info.ModTime()) < time.Hour {
			continue
		}
		_ = os.RemoveAll(filepath.Join(base, entry.Name()))
	}
}

// extract writes the trees under dir.
func extract(dir string, trees []tree) error {
	for _, t := range trees {
		err := fs.WalkDir(t.fsys, t.root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			logical := t.logical(path)
			target := filepath.Join(dir, filepath.FromSlash(logical))
			if entry.IsDir() {
				return os.MkdirAll(target, 0o755)
			}
			data, err := fs.ReadFile(t.fsys, path)
			if err != nil {
				return err
			}
			if _, ok := kitSpec(logical); ok {
				if data, err = renderSpec(t.fsys, pathpkg.Dir(path), data); err != nil {
					return fmt.Errorf("%s: %w", logical, err)
				}
			}
			return os.WriteFile(target, data, mode(logical))
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// kitSpec reports whether path is a kit's descriptor, and the kit directory
// it belongs to.
func kitSpec(path string) (string, bool) {
	dir, file := pathpkg.Split(path)
	dir = strings.TrimSuffix(dir, "/")
	if file != "spec.yaml" || pathpkg.Dir(dir) != "kits" {
		return "", false
	}
	return dir, true
}

// FilesPlaceholder is the line a kit's lifecycle capability ends with when
// its files/home tree is to be shipped.
const FilesPlaceholder = "      files: []\n"

// renderSpec turns the kit's files/home tree into lifecycle `files` entries
// in place of FilesPlaceholder. Schema v3 dropped v2's automatic files/home
// injection, and its lifecycle files take content inline only; generating
// them here keeps each file a file in the repository, where it can be
// edited, tested and pushed by --sync-dotfiles as one. Content is written as
// JSON strings, which YAML reads as double-quoted scalars.
func renderSpec(fsys fs.FS, kit string, spec []byte) ([]byte, error) {
	home := kit + "/files/home"
	var block strings.Builder
	err := fs.WalkDir(fsys, home, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == home {
			return fs.SkipDir
		}
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		target, err := json.Marshal(sbx.Home + strings.TrimPrefix(path, home))
		if err != nil {
			return err
		}
		content, err := json.Marshal(string(data))
		if err != nil {
			return err
		}
		fmt.Fprintf(&block, "        - path: %s\n          content: %s\n          mode: \"%04o\"\n", target, content, mode(path))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if block.Len() == 0 {
		return spec, nil
	}
	if n := bytes.Count(spec, []byte(FilesPlaceholder)); n != 1 {
		return nil, fmt.Errorf("ships files/home, so it needs exactly one %q line, found %d", strings.TrimSpace(FilesPlaceholder), n)
	}
	return bytes.Replace(spec, []byte(FilesPlaceholder), []byte("      files:\n"+block.String()), 1), nil
}

// mode reports the permissions an extracted file gets. embed.FS drops the
// executable bit, so it is restored by extension: the only executables the
// trees carry are shell scripts a kit installs for the agent to run
// (statusline.sh). TestExecutablesAreShellScripts keeps that true.
func mode(path string) fs.FileMode {
	if strings.HasSuffix(path, ".sh") {
		return 0o755
	}
	return 0o644
}

// extractVersion salts the digest so that changing *how* the trees are
// written — mode(), or extract() itself — invalidates caches materialised by
// an earlier binary. Keyed on content alone, a fix to the extraction would
// never reach any machine that had already run the old code, since the
// embedded bytes it hashes are unchanged. Bump it with any such change.
const extractVersion = 2

// digest hashes the trees. WalkDir visits in lexical order, so the digest is
// stable for a given content, and it covers paths as well as bytes so a rename
// alone still changes it.
func digest(trees []tree) (string, error) {
	hash := sha256.New()
	hash.Write(binary.BigEndian.AppendUint64(nil, extractVersion))
	for _, t := range trees {
		err := fs.WalkDir(t.fsys, t.root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			data, err := fs.ReadFile(t.fsys, path)
			if err != nil {
				return err
			}
			logical := t.logical(path)
			hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(logical))))
			hash.Write([]byte(logical))
			hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(data))))
			hash.Write(data)
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil))[:16], nil
}
