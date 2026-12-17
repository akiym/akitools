package carryover

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAppendPersistentScript(t *testing.T) {
	tests := []struct {
		name, cur, want string
	}{
		{"empty", "", "export A=1\n"},
		{"ends with newline", "export B=2\n", "export B=2\nexport A=1\n"},
		{"no trailing newline", "export B=2", "export B=2\nexport A=1\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sandbox-persistent.sh")
			writeFile(t, path, tt.cur)
			cmd := exec.Command("bash", "-c", appendPersistentScript(path))
			stdin, err := os.Open(writeTemp(t, "export A=1\n"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = stdin.Close() }()
			cmd.Stdin = stdin
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("script: %v\n%s", err, out)
			}
			if got, _ := os.ReadFile(path); string(got) != tt.want {
				t.Errorf("file = %q, want %q", got, tt.want)
			}
		})
	}
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in")
	writeFile(t, path, content)
	return path
}

func TestRestorePersistentStreamsTheFile(t *testing.T) {
	argsFile, stdinFile := fakeSbx(t, "", "", 0)
	saved := writeTemp(t, "export A=1\n")

	if err := RestorePersistent("codex-x", saved); err != nil {
		t.Fatalf("RestorePersistent: %v", err)
	}
	if got, _ := os.ReadFile(stdinFile); string(got) != "export A=1\n" {
		t.Errorf("stdin = %q", got)
	}
	if got, _ := os.ReadFile(argsFile); len(got) == 0 {
		t.Error("sbx was not called")
	}
}

func TestRestorePersistentReportsFailure(t *testing.T) {
	fakeSbx(t, "", "", 1)
	if err := RestorePersistent("codex-x", writeTemp(t, "x\n")); err == nil {
		t.Fatal("RestorePersistent returned nil for a failing sbx")
	}
}
