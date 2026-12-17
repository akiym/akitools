package carryover

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMergeClaudeJSON(t *testing.T) {
	tests := []struct {
		name string
		old  string
		cur  string
		want string
	}{
		{
			name: "keys only the old file has are added",
			old:  `{"mcpServers": {"x": {}}, "numStartups": 40}`,
			cur:  `{"numStartups": 1}`,
			want: `{"mcpServers": {"x": {}}, "numStartups": 1}`,
		},
		{
			name: "projects merge into each project's keys and the new file wins",
			old:  `{"projects": {"/a": {"trust": true, "n": 1}, "/b": {"n": 2}}}`,
			cur:  `{"projects": {"/a": {"n": 9}}}`,
			want: `{"projects": {"/a": {"trust": true, "n": 9}, "/b": {"n": 2}}}`,
		},
		{
			name: "projects missing from the new file come over whole",
			old:  `{"projects": {"/b": {"n": 2}}}`,
			cur:  `{"x": 1}`,
			want: `{"projects": {"/b": {"n": 2}}, "x": 1}`,
		},
		{
			name: "a non-object old projects is left alone",
			old:  `{"projects": 3}`,
			cur:  `{"projects": {"/a": {}}}`,
			want: `{"projects": {"/a": {}}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := MergeClaudeJSON([]byte(tt.old), []byte(tt.cur))
			if err != nil {
				t.Fatalf("MergeClaudeJSON: %v", err)
			}
			var got, want any
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("output is not JSON: %v\n%s", err, out)
			}
			if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("merged = %s, want %s", out, tt.want)
			}
		})
	}
}

func TestMergeClaudeJSONRejectsNonObjects(t *testing.T) {
	for _, tt := range []struct{ old, cur string }{
		{`{}`, `null`},
		{`{}`, `[1]`},
		{`{}`, `not json`},
		{`[1]`, `{}`},
	} {
		if _, err := MergeClaudeJSON([]byte(tt.old), []byte(tt.cur)); err == nil {
			t.Errorf("MergeClaudeJSON(%s, %s) returned nil error", tt.old, tt.cur)
		}
	}
}

func TestRestoreClaudeJSONWritesTheMerge(t *testing.T) {
	_, stdinFile := fakeSbx(t, "", `{"numStartups": 1}`, 0)
	saved := filepath.Join(t.TempDir(), "x.claude.json")
	writeFile(t, saved, `{"mcpServers": {"x": {}}}`)

	if err := RestoreClaudeJSON("claude-x", saved); err != nil {
		t.Fatalf("RestoreClaudeJSON: %v", err)
	}
	written, err := os.ReadFile(stdinFile)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(written, &got); err != nil {
		t.Fatalf("written file is not JSON: %v\n%s", err, written)
	}
	if _, ok := got["mcpServers"]; !ok || got["numStartups"] != float64(1) {
		t.Errorf("written = %s", written)
	}
}

func TestRestoreClaudeJSONRefusesWhenTheNewSandboxHasNone(t *testing.T) {
	_, stdinFile := fakeSbx(t, "", "", 0)
	saved := filepath.Join(t.TempDir(), "x.claude.json")
	writeFile(t, saved, `{}`)

	if err := RestoreClaudeJSON("claude-x", saved); err == nil {
		t.Fatal("RestoreClaudeJSON returned nil without a new ~/.claude.json")
	}
	if _, err := os.Stat(stdinFile); !os.IsNotExist(err) {
		t.Error("nothing should have been written back")
	}
}
