package profile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func checkProfile(t *testing.T, cfg string, files map[string]string, core []string, validate func(kit string) error) ([]error, *[]string) {
	t.Helper()
	dir := t.TempDir()
	writeConfig(t, dir, cfg)
	for name, body := range files {
		write(t, filepath.Join(dir, name), body)
	}
	p, err := LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var called []string
	if validate == nil {
		validate = func(string) error { return nil }
	}
	errs := Check(p, core, func(kit string) error {
		called = append(called, kit)
		return validate(kit)
	})
	return errs, &called
}

const homeSpec = "lifecycle:\n  x:\n      files: []\n"

func TestCheckCleanProfile(t *testing.T) {
	cfg := `
[agents.claude]
kits = ["mine", "other"]
[agents.codex]
kits = ["mine"]
[[hooks]]
name = "h"
[[hooks.copy]]
from = "hooks/a.sh"
to = ".a.sh"
`
	errs, called := checkProfile(t, cfg, map[string]string{
		"kits/mine/spec.yaml":     homeSpec,
		"kits/mine/files/home/.x": "x",
		"kits/other/spec.yaml":    "a: b\n",
		"hooks/a.sh":              "#!/bin/sh\n",
	}, []string{"network-balanced"}, nil)
	if errs != nil {
		t.Fatalf("errs = %v", errs)
	}
	if want := []string{"mine", "other"}; !slices.Equal(*called, want) {
		t.Errorf("validate called with %v, want %v", *called, want)
	}
}

func TestCheckRejectsReferencedCoreKit(t *testing.T) {
	errs, called := checkProfile(t, "[agents.claude]\nkits = [\"network-balanced\"]\n", nil, []string{"network-balanced"}, nil)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "network-balanced") || !strings.Contains(errs[0].Error(), "claude") {
		t.Fatalf("errs = %v", errs)
	}
	if len(*called) != 0 {
		t.Errorf("validate called: %v", *called)
	}
}

func TestCheckMissingKit(t *testing.T) {
	errs, called := checkProfile(t, "[agents.claude]\nkits = [\"nope\"]\n", nil, nil, nil)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "nope") || !strings.Contains(errs[0].Error(), "claude") {
		t.Fatalf("errs = %v", errs)
	}
	if len(*called) != 0 {
		t.Errorf("validate called for missing kit: %v", *called)
	}
}

func TestCheckKitNameCollidesWithCore(t *testing.T) {
	errs, _ := checkProfile(t, "", map[string]string{"kits/network-balanced/spec.yaml": "a: b\n"}, []string{"network-balanced"}, nil)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "network-balanced") {
		t.Fatalf("errs = %v", errs)
	}
}

func TestCheckHomeFilesNeedOnePlaceholder(t *testing.T) {
	for name, spec := range map[string]string{
		"none": "a: b\n",
		"two":  homeSpec + homeSpec,
	} {
		t.Run(name, func(t *testing.T) {
			errs, _ := checkProfile(t, "[agents.claude]\nkits = [\"mine\"]\n", map[string]string{
				"kits/mine/spec.yaml":     spec,
				"kits/mine/files/home/.x": "x",
			}, nil, nil)
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "mine") {
				t.Fatalf("errs = %v", errs)
			}
		})
	}
}

func TestCheckReportsValidateFailure(t *testing.T) {
	want := os.ErrInvalid
	errs, _ := checkProfile(t, "[agents.claude]\nkits = [\"mine\"]\n", map[string]string{"kits/mine/spec.yaml": "a: b\n"}, nil,
		func(string) error { return want })
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), want.Error()) {
		t.Fatalf("errs = %v", errs)
	}
}

func TestCheckHookSource(t *testing.T) {
	cfg := `
[[hooks]]
name = "missing-hook"
[[hooks.copy]]
from = "hooks/none.sh"
to = ".a"
[[hooks]]
name = "escape-hook"
[[hooks.copy]]
from = "link"
to = ".b"
`
	dir := t.TempDir()
	writeConfig(t, dir, cfg)
	outside := filepath.Join(t.TempDir(), "secret")
	write(t, outside, "s")
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	p, err := LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	errs := Check(p, nil, func(string) error { return nil })
	if len(errs) != 2 || !strings.Contains(errs[0].Error(), "missing-hook") || !strings.Contains(errs[1].Error(), "escape-hook") {
		t.Fatalf("errs = %v", errs)
	}
}

func TestCheckHookSourceDirectory(t *testing.T) {
	cfg := "[[hooks]]\nname = \"dir-hook\"\n[[hooks.copy]]\nfrom = \"bin\"\nto = \".a\"\n"
	errs, _ := checkProfile(t, cfg, map[string]string{"bin/tool": "x"}, nil, nil)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "dir-hook") || !strings.Contains(errs[0].Error(), "regular file") {
		t.Fatalf("errs = %v", errs)
	}
}

func TestCheckCollectsEverything(t *testing.T) {
	cfg := "[agents.claude]\nkits = [\"nope\"]\n[[hooks]]\nname = \"h\"\n[[hooks.copy]]\nfrom = \"gone\"\nto = \".a\"\n"
	errs, _ := checkProfile(t, cfg, nil, nil, nil)
	if len(errs) != 2 {
		t.Fatalf("errs = %v", errs)
	}
}
