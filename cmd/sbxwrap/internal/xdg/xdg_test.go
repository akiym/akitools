package xdg

import (
	"path/filepath"
	"testing"
)

func TestConfigDirHonoursTheEnvironment(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)

	got, err := ConfigDir("sbxwrap", "network.json")
	if err != nil {
		t.Fatalf("ConfigDir: %v", err)
	}
	if want := filepath.Join(base, "sbxwrap", "network.json"); got != want {
		t.Errorf("ConfigDir() = %q, want %q", got, want)
	}
}

func TestDirsFallBackUnderHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")

	tests := []struct {
		name string
		fn   func(...string) (string, error)
		want string
	}{
		{"config", ConfigDir, filepath.Join(home, ".config", "sbxwrap")},
		{"data", DataDir, filepath.Join(home, ".local", "share", "sbxwrap")},
		{"state", StateDir, filepath.Join(home, ".local", "state", "sbxwrap")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.fn("sbxwrap")
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
