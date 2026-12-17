package hostgit

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestConfigEnvAppendsToTheCallersOwn(t *testing.T) {
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.name")
	t.Setenv("GIT_CONFIG_VALUE_0", "me")
	env := configEnv([][2]string{{"core.fsmonitor", "false"}})
	for _, want := range []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_1=core.fsmonitor", "GIT_CONFIG_VALUE_1=false"} {
		if !slices.Contains(env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
	// Later entries win in exec's environment, so the old count must not
	// trail the new one.
	if i, j := slices.Index(env, "GIT_CONFIG_COUNT=1"), slices.Index(env, "GIT_CONFIG_COUNT=2"); i > j {
		t.Errorf("the caller's GIT_CONFIG_COUNT comes after ours")
	}
}

func TestCommandIgnoresTheRepositorysHooksAndFsmonitor(t *testing.T) {
	repo := t.TempDir()
	ran := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "mark.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho ran >> "+ran+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "core.fsmonitor", script},
		{"config", "core.hooksPath", filepath.Dir(script)},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	out, err := Command(nil, "-C", repo, "config", "--get-regexp", `^core\.(hookspath|fsmonitor)$`).Output()
	if err != nil {
		t.Fatalf("git config: %v", err)
	}
	for _, want := range []string{"core.hookspath " + os.DevNull, "core.fsmonitor false"} {
		// The last value listed for a key is the one git uses.
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		key, _, _ := strings.Cut(want, " ")
		last := ""
		for _, line := range lines {
			if strings.HasPrefix(line, key+" ") {
				last = line
			}
		}
		if last != want {
			t.Errorf("effective %s = %q, want %q", key, last, want)
		}
	}
	if err := Command(nil, "-C", repo, "status", "--porcelain").Run(); err != nil {
		t.Fatalf("git status: %v", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the repository's fsmonitor ran")
	}
}
