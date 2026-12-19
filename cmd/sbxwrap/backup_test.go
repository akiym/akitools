package sbxwrap

import (
	"slices"
	"strings"
	"testing"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

func TestBackupTargets(t *testing.T) {
	list := []sbx.Sandbox{
		{Name: "claude-api", Status: "stopped"},
		{Name: "claude-web", Status: "running"},
		{Name: "codex-api", Status: "stopped"},
	}
	tests := []struct {
		name    string
		names   []string
		all     bool
		want    []string
		wantErr string
	}{
		{name: "every stopped sandbox by default", want: []string{"claude-api", "codex-api"}},
		{name: "--all adds the running ones", all: true, want: []string{"claude-api", "claude-web", "codex-api"}},
		{name: "named, in the order given", names: []string{"codex-api", "claude-api"}, want: []string{"codex-api", "claude-api"}},
		{name: "named running sandbox is refused", names: []string{"claude-web"}, wantErr: "is running"},
		{name: "named running sandbox with --all", names: []string{"claude-web"}, all: true, want: []string{"claude-web"}},
		{name: "unknown name", names: []string{"claude-api", "nope"}, wantErr: "sandbox not found: nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			targets, err := backupTargets(list, tt.names, tt.all)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range targets {
				got = append(got, s.Name)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBackupTargetsWithNothingStopped(t *testing.T) {
	targets, err := backupTargets([]sbx.Sandbox{{Name: "claude-web", Status: "running"}}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 0 {
		t.Errorf("got %v, want none", targets)
	}
}
