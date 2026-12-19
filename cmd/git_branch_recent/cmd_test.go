package git_branch_recent

import (
	"testing"
	"time"
)

func TestFormatRef(t *testing.T) {
	merged := map[string]bool{"origin/done": true}
	tests := []struct {
		name string
		line string
		want string
		ok   bool
	}{
		{
			"local", "1700000000\x00alice\x00refs/heads/topic\x00\x00",
			"\x1b[34m[2023-11-14 22:13]\x1b[0m \x1b[33malice           \x1b[0m topic", true,
		},
		{
			"remote", "1700000000\x00alice\x00refs/remotes/origin/topic\x00\x00",
			"\x1b[34m[2023-11-14 22:13]\x1b[0m \x1b[33malice           \x1b[0m \x1b[31morigin/topic\x1b[0m", true,
		},
		{
			"annotated tag", "\x00\x00refs/tags/v1\x001700000000\x00bob",
			"\x1b[34m[2023-11-14 22:13]\x1b[0m \x1b[33mbob             \x1b[0m \x1b[36mv1\x1b[0m", true,
		},
		{
			"other ref", "1700000000\x00alice\x00refs/notes/commits\x00\x00",
			"\x1b[34m[2023-11-14 22:13]\x1b[0m \x1b[33malice           \x1b[0m refs/notes/commits", true,
		},
		{"merged remote", "1700000000\x00alice\x00refs/remotes/origin/done\x00\x00", "", false},
		{"stash", "1700000000\x00alice\x00refs/stash\x00\x00", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := formatRef(tt.line, merged, time.UTC)
			if ok != tt.ok || got != tt.want {
				t.Errorf("formatRef() = %q, %v; want %q, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}
