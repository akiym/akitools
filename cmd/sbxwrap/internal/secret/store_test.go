package secret

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStoreRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := saveSource("claude-1", "github", Source{}); err != nil {
		t.Fatal(err)
	}
	if err := saveSource("codex-1", "github", Source{Ref: "op://a/b/c", Refresh: "on-demand"}); err != nil {
		t.Fatal(err)
	}
	got, err := storedSources("claude-1")
	if err != nil {
		t.Fatal(err)
	}
	if src, ok := got["github"]; !ok || src != (Source{}) {
		t.Errorf("claude-1 = %+v, want github with the default source", got)
	}

	if err := deleteSource("claude-1", "github"); err != nil {
		t.Fatal(err)
	}
	if got, _ := storedSources("claude-1"); len(got) != 0 {
		t.Errorf("claude-1 = %+v after delete, want nothing", got)
	}
	if got, _ := storedSources("codex-1"); got["github"].Ref != "op://a/b/c" {
		t.Errorf("codex-1 = %+v, want it untouched", got)
	}
}

func TestStoreFileFormatAndMode(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if err := saveSource("claude-1", "github", Source{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg, "sbxwrap", "secrets.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"claude-1\": {\n    \"github\": {}\n  }\n}\n"; string(data) != want {
		t.Errorf("secrets.json = %q, want %q", data, want)
	}
}

// 壊れたストアを空とみなして上書きすると、ほかの sandbox の記録まで消える。
func TestStoreRejectsBrokenJSON(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	path := filepath.Join(cfg, "sbxwrap", "secrets.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "{not json", 0o600)
	if _, err := storedSources("claude-1"); err == nil {
		t.Error("storedSources accepted a broken store")
	}
	if err := saveSource("claude-1", "github", Source{}); err == nil {
		t.Error("saveSource overwrote a broken store")
	}
}

func TestStoredReturnsTheRecordsOfAGoneSandbox(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	src := Source{Ref: "op://a/b/c", Refresh: "on-demand"}
	if err := saveSource("claude-old", "github", src); err != nil {
		t.Fatal(err)
	}
	if err := saveSource("claude-old", "unknown", Source{}); err != nil {
		t.Fatal(err)
	}

	entries, err := Stored("claude-old")
	if err != nil {
		t.Fatalf("Stored: %v", err)
	}
	if len(entries) != 1 || entries[0].Spec.Name != "github" || entries[0].Source != src {
		t.Errorf("entries = %+v, want the github record alone", entries)
	}
	if entries, err := Stored("claude-other"); err != nil || len(entries) != 0 {
		t.Errorf("Stored(claude-other) = %+v, %v; want nothing", entries, err)
	}
}
