package sbx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// failingSbx puts an sbx on PATH that complains on stderr and exits 1.
func failingSbx(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'no such sandbox' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestExecErrorOmitsScript(t *testing.T) {
	failingSbx(t)
	err := Exec("claude-1", "echo SECRET-SCRIPT-BODY")
	if err == nil {
		t.Fatal("Exec returned nil for a failing sbx")
	}
	if msg := err.Error(); strings.Contains(msg, "SECRET-SCRIPT-BODY") ||
		!strings.Contains(msg, "sbx exec claude-1") || !strings.Contains(msg, "no such sandbox") {
		t.Errorf("error = %q, want the sandbox and sbx's stderr without the script", msg)
	}
}

func TestOutputErrorCarriesStderr(t *testing.T) {
	failingSbx(t)
	_, err := Output("policy", "ls", "claude-1", "--json")
	if err == nil {
		t.Fatal("Output returned nil for a failing sbx")
	}
	if msg := err.Error(); !strings.HasPrefix(msg, "sbx policy ls claude-1: ") || !strings.Contains(msg, "no such sandbox") {
		t.Errorf("error = %q, want the head of the invocation and sbx's stderr", msg)
	}
}

func TestOutputDisablesUpdateCheck(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf %s \"$DOCKER_CI\"\n"
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	out, err := Output("ls", "--json")
	if err != nil {
		t.Fatalf("Output: %v", err)
	}
	if string(out) != "true" {
		t.Errorf("DOCKER_CI = %q, want true", out)
	}
}

func TestShellQuote(t *testing.T) {
	if got, want := ShellQuote("it's"), `'it'\''s'`; got != want {
		t.Errorf("ShellQuote() = %s, want %s", got, want)
	}
}
