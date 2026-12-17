package assets

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// repoFiles lists the files the source trees hold, as slash-separated paths
// relative to the repository root.
func repoFiles(t *testing.T) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir("kits", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			paths = append(paths, filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk kits: %v", err)
	}
	slices.Sort(paths)
	return paths
}

// The embed patterns are easy to get subtly wrong — dropping `all:` silently
// loses every dotfile-named path — so compare against the trees on disk.
func TestEmbeddedTreesMatchRepository(t *testing.T) {
	var got []string
	err := fs.WalkDir(assets, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			got = append(got, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk embedded assets: %v", err)
	}
	slices.Sort(got)

	if want := repoFiles(t); !slices.Equal(got, want) {
		t.Errorf("embedded files = %v, want %v", got, want)
	}
}

// mode restores the executable bit by extension, which only holds while every
// executable in the trees is a .sh script.
func TestExecutablesAreShellScripts(t *testing.T) {
	for _, path := range repoFiles(t) {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		executable := info.Mode()&0o111 != 0
		if want := mode(path)&0o111 != 0; executable != want {
			t.Errorf("%s: executable = %v, but mode() gives %v", path, executable, want)
		}
	}
}

func TestRootExtractsTrees(t *testing.T) {
	dir, err := root(t.TempDir(), "")
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	for _, path := range repoFiles(t) {
		if _, ok := kitSpec(path); ok {
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil {
			t.Fatalf("read extracted %s: %v", path, err)
		}
		if string(got) != string(want) {
			t.Errorf("%s: extracted content differs from the repository", path)
		}
	}
}

func TestRootRestoresTheExecutableBit(t *testing.T) {
	profile := t.TempDir()
	writeProfileKit(t, profile, "mykit", "echo hi\n")
	dir, err := root(t.TempDir(), profile)
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	script := filepath.Join(dir, "kits", "mykit", "files", "home", ".config", "x.sh")
	info, err := os.Stat(script)
	if err != nil {
		t.Fatalf("stat %s: %v", script, err)
	}
	if info.Mode()&0o111 == 0 {
		t.Errorf("%s is not executable (mode %v)", script, info.Mode())
	}
}

// os.MkdirTemp creates the staging directory 0700 and os.Rename carries the
// mode over, so without an explicit chmod the tree's root is owner-only while
// every directory inside it is 0755 — and a consumer reading `--kit <dir>`
// under another uid fails on the first path
// component.
func TestRootIsTraversable(t *testing.T) {
	dir, err := root(t.TempDir(), "")
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat %s: %v", dir, err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("%s has mode %v, want -rwxr-xr-x", dir, info.Mode())
	}
}

// A second call must reuse the first extraction rather than fail on the
// directory it already created.
func TestRootIsIdempotent(t *testing.T) {
	base := t.TempDir()
	first, err := root(base, "")
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	second, err := root(base, "")
	if err != nil {
		t.Fatalf("root again: %v", err)
	}
	if first != second {
		t.Errorf("root() = %q then %q, want the same directory", first, second)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("%d entries under the cache base, want 1: %v", len(entries), entries)
	}
}

func TestRenderSpecInlinesHomeFiles(t *testing.T) {
	fsys := fstest.MapFS{
		"kits/k/files/home/.config/a.sh": {Data: []byte("#!/bin/sh\necho \"hi\"\n")},
		"kits/k/files/home/b.txt":        {Data: []byte("x: 'y' # z\n")},
	}
	spec := "schemaVersion: \"3\"\ncapabilities:\n  - type: com.docker.sandbox/lifecycle@1\n    config:\n      files: []\n"

	got, err := renderSpec(fsys, "kits/k", []byte(spec))
	if err != nil {
		t.Fatalf("renderSpec: %v", err)
	}
	want := "schemaVersion: \"3\"\ncapabilities:\n  - type: com.docker.sandbox/lifecycle@1\n    config:\n      files:\n" +
		"        - path: \"/home/agent/.config/a.sh\"\n          content: \"#!/bin/sh\\necho \\\"hi\\\"\\n\"\n          mode: \"0755\"\n" +
		"        - path: \"/home/agent/b.txt\"\n          content: \"x: 'y' # z\\n\"\n          mode: \"0644\"\n"
	if string(got) != want {
		t.Errorf("renderSpec =\n%s\nwant\n%s", got, want)
	}
}

func TestRenderSpecLeavesKitsWithoutHomeFiles(t *testing.T) {
	spec := "schemaVersion: \"3\"\n"
	got, err := renderSpec(fstest.MapFS{"kits/k/spec.yaml": {Data: []byte(spec)}}, "kits/k", []byte(spec))
	if err != nil || string(got) != spec {
		t.Errorf("renderSpec = %q, %v; want the spec unchanged", got, err)
	}
}

func TestRenderSpecRequiresThePlaceholder(t *testing.T) {
	fsys := fstest.MapFS{"kits/k/files/home/b.txt": {Data: []byte("x")}}
	if _, err := renderSpec(fsys, "kits/k", []byte("schemaVersion: \"3\"\n")); err == nil {
		t.Error("renderSpec accepted a spec with nowhere to put its files")
	}
}

// Every kit that ships files/home must get them into its materialized spec,
// one entry per file.
func TestRootRendersKitHomeFiles(t *testing.T) {
	dir, err := root(t.TempDir(), "")
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	for _, path := range repoFiles(t) {
		kit, rel, ok := strings.Cut(path, "/files/home/")
		if !ok {
			continue
		}
		spec, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(kit), "spec.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(spec), "        - path: \"/home/agent/"+rel+"\"\n") {
			t.Errorf("%s/spec.yaml has no lifecycle file for %s", kit, rel)
		}
		if strings.Contains(string(spec), FilesPlaceholder) {
			t.Errorf("%s/spec.yaml still has the placeholder", kit)
		}
	}
}

// v1/v2 kits cannot be combined with the v3 agent kits sbx resolves since
// v0.51, so a kit left behind on an older schema breaks every create.
func TestKitsAreSchemaV3(t *testing.T) {
	for _, path := range repoFiles(t) {
		if _, ok := kitSpec(path); !ok {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(data), "schemaVersion: \"3\"\n") {
			t.Errorf("%s does not start with schemaVersion: \"3\"", path)
		}
	}
}

// A kit is named after its directory, and sbx refuses a composition holding
// two kits of one name — so a kit directory named after an agent collides
// with the agent kit sbx resolves the name to.
func TestKitNamesAvoidAgentKits(t *testing.T) {
	for _, path := range repoFiles(t) {
		if kit, ok := kitSpec(path); ok && slices.Contains(agentKits, filepath.Base(kit)) {
			t.Errorf("%s is named after the %s agent kit", kit, filepath.Base(kit))
		}
	}
}

func writeProfileKit(t *testing.T, dir, name, script string) {
	t.Helper()
	kit := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Join(kit, "files", "home", ".config"), 0o755); err != nil {
		t.Fatal(err)
	}
	spec := "schemaVersion: \"3\"\ncapabilities:\n  - type: com.docker.sandbox/lifecycle@1\n    config:\n      files: []\n"
	if err := os.WriteFile(filepath.Join(kit, "spec.yaml"), []byte(spec), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kit, "files", "home", ".config", "x.sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRootMergesProfileKits(t *testing.T) {
	profile := t.TempDir()
	writeProfileKit(t, profile, "mykit", "echo hi\n")
	dir, err := root(t.TempDir(), profile)
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	spec, err := os.ReadFile(filepath.Join(dir, "kits", "mykit", "spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`path: "/home/agent/.config/x.sh"`, `mode: "0755"`} {
		if !strings.Contains(string(spec), want) {
			t.Errorf("mykit/spec.yaml lacks %s:\n%s", want, spec)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "kits", "network-balanced", "spec.yaml")); err != nil {
		t.Errorf("embedded kit missing: %v", err)
	}
}

func TestRootDigestCoversProfileKits(t *testing.T) {
	base, profile := t.TempDir(), t.TempDir()
	writeProfileKit(t, profile, "mykit", "echo hi\n")
	first, err := root(base, profile)
	if err != nil {
		t.Fatal(err)
	}
	again, err := root(base, profile)
	if err != nil {
		t.Fatal(err)
	}
	if first != again {
		t.Errorf("same content gave %q then %q", first, again)
	}
	writeProfileKit(t, profile, "mykit", "echo ho\n")
	changed, err := root(base, profile)
	if err != nil {
		t.Fatal(err)
	}
	if changed == first {
		t.Error("changing a profile kit file kept the same directory")
	}
}

func TestRootRejectsKitNameCollision(t *testing.T) {
	profile := t.TempDir()
	writeProfileKit(t, profile, "network-balanced", "x\n")
	_, err := root(t.TempDir(), profile)
	if err == nil || !strings.Contains(err.Error(), "network-balanced") {
		t.Errorf("err = %v, want one naming network-balanced", err)
	}
}

func TestRootRejectsAgentNamedProfileKit(t *testing.T) {
	profile := t.TempDir()
	writeProfileKit(t, profile, "claude", "x\n")
	if _, err := root(t.TempDir(), profile); err == nil {
		t.Error("root accepted a profile kit named after an agent kit")
	}
}

func TestRootIgnoresMissingProfileKits(t *testing.T) {
	base := t.TempDir()
	want, err := root(base, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := root(base, filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("root = %q, want %q", got, want)
	}
}

func TestCoreKits(t *testing.T) {
	names, err := CoreKits()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(names, "network-balanced") {
		t.Errorf("CoreKits = %v, want network-balanced among them", names)
	}
	if !slices.IsSorted(names) {
		t.Errorf("CoreKits = %v, want ascending", names)
	}
}

func assertRefusedOutside(t *testing.T, base, profile, name string) {
	t.Helper()
	_, err := root(base, profile)
	if err == nil || !strings.Contains(err.Error(), name) {
		t.Fatalf("root() = %v, want an error naming %s", err, name)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("a refused profile left %v in the cache", entries)
	}
}

func TestRootRefusesProfileKitFileOutsideKits(t *testing.T) {
	profile := t.TempDir()
	writeProfileKit(t, profile, "mykit", "echo hi\n")
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("TOPSECRET\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(profile, "mykit", "files", "home", ".config", "leak")); err != nil {
		t.Fatal(err)
	}
	assertRefusedOutside(t, t.TempDir(), profile, "mykit/files/home/.config/leak")
}

func TestRootRefusesProfileKitSpecOutsideKits(t *testing.T) {
	profile := t.TempDir()
	writeProfileKit(t, profile, "mykit", "echo hi\n")
	spec := filepath.Join(profile, "mykit", "spec.yaml")
	outside := filepath.Join(t.TempDir(), "spec.yaml")
	if err := os.Rename(spec, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, spec); err != nil {
		t.Fatal(err)
	}
	assertRefusedOutside(t, t.TempDir(), profile, "mykit/spec.yaml")
}

func TestRootRefusesProfileKitDirOutsideKits(t *testing.T) {
	elsewhere := t.TempDir()
	writeProfileKit(t, elsewhere, "mykit", "echo hi\n")
	profile := t.TempDir()
	if err := os.Symlink(filepath.Join(elsewhere, "mykit"), filepath.Join(profile, "mykit")); err != nil {
		t.Fatal(err)
	}
	assertRefusedOutside(t, t.TempDir(), profile, "mykit")
}

func TestRootFollowsSymlinksInsideTheKit(t *testing.T) {
	profile := t.TempDir()
	writeProfileKit(t, profile, "mykit", "echo hi\n")
	if err := os.Symlink("x.sh", filepath.Join(profile, "mykit", "files", "home", ".config", "y.sh")); err != nil {
		t.Fatal(err)
	}
	dir, err := root(t.TempDir(), profile)
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	spec, err := os.ReadFile(filepath.Join(dir, "kits", "mykit", "spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := `path: "/home/agent/.config/y.sh"` + "\n          content: \"echo hi\\n\""
	if !strings.Contains(string(spec), want) {
		t.Errorf("mykit/spec.yaml lacks %s:\n%s", want, spec)
	}
}

func TestRootSkipsNonKitEntries(t *testing.T) {
	profile := t.TempDir()
	writeProfileKit(t, profile, "mykit", "echo hi\n")
	if err := os.WriteFile(filepath.Join(profile, "README"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(profile, "notakit"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := root(t.TempDir(), profile)
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "kits", "notakit")); err == nil {
		t.Error("a directory without spec.yaml was materialised as a kit")
	}
}
