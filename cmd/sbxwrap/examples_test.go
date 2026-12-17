package sbxwrap

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/assets"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/profile"
)

// The example is documentation that people copy, so it has to keep passing
// what `sbxwrap profile check` and a launch ask of a profile.
func TestExampleProfile(t *testing.T) {
	p, err := profile.LoadDir(filepath.Join("examples", "profile"))
	if err != nil {
		t.Fatal(err)
	}
	if !p.Present() {
		t.Fatal("examples/profile is not a profile")
	}
	core, err := assets.CoreKits()
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range profile.Check(p, core, func(string) error { return nil }) {
		t.Error(err)
	}
	for _, tmpl := range p.Templates {
		if _, err := p.Build(tmpl); err != nil {
			t.Errorf("template %s: %v", tmpl.Name, err)
		}
	}

	// os.UserCacheDir reads XDG_CACHE_HOME on Linux and HOME on macOS.
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)
	if _, err := assets.Root(p.KitsDir()); err != nil {
		t.Errorf("materialising the kits: %v", err)
	}

	// Claude Code refuses to start on a managed settings drop-in that is
	// not a JSON object.
	dropIns, err := filepath.Glob(filepath.Join(p.KitsDir(), "claude-config", "files", "home", ".config", "sbxwrap", "claude-config", "*.json"))
	if err != nil || len(dropIns) == 0 {
		t.Fatalf("no managed settings in the claude-config kit (%v)", err)
	}
	for _, path := range dropIns {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var object map[string]any
		if err := json.Unmarshal(data, &object); err != nil || object == nil {
			t.Errorf("%s is not a JSON object: %v", path, err)
		}
	}
}
