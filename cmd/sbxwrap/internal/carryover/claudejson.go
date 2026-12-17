package carryover

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// writeClaudeJSONScript replaces ~/.claude.json in one rename, keeping the
// 0600 mode Claude Code gives it.
const writeClaudeJSONScript = "umask 077 && cat > " + sbx.Home + "/.claude.json.sbxwrap-tmp && mv " +
	sbx.Home + "/.claude.json.sbxwrap-tmp " + sbx.Home + "/.claude.json"

// RestoreClaudeJSON merges the saved ~/.claude.json into the one sbx seeded
// into the new sandbox and writes the result back.
func RestoreClaudeJSON(sandbox, savedPath string) error {
	old, err := os.ReadFile(savedPath)
	if err != nil {
		return err
	}
	var cur bytes.Buffer
	if err := sbx.Stream(nil, &cur, "exec", sandbox, "--", "bash", "-c", claudeJSONScript); err != nil {
		return err
	}
	if cur.Len() == 0 {
		return errors.New("the new sandbox has no ~/.claude.json to merge into")
	}
	merged, err := MergeClaudeJSON(old, cur.Bytes())
	if err != nil {
		return err
	}
	return sbx.Stream(bytes.NewReader(merged), nil, "exec", "-i", sandbox, "--", "bash", "-c", writeClaudeJSONScript)
}

// MergeClaudeJSON lays the old ~/.claude.json under the new one. sbx seeds
// the file on every create, so whatever the new file holds wins; the old one
// only fills in what is missing — top-level keys such as mcpServers, and
// under "projects" both whole per-project entries and the keys inside an
// entry the new file also has.
func MergeClaudeJSON(old, cur []byte) ([]byte, error) {
	var o, c map[string]jsontext.Value
	if err := json.Unmarshal(old, &o); err != nil || o == nil {
		return nil, fmt.Errorf("saved ~/.claude.json is not a JSON object: %w", err)
	}
	if err := json.Unmarshal(cur, &c); err != nil || c == nil {
		return nil, fmt.Errorf("new ~/.claude.json is not a JSON object: %w", err)
	}
	for key, value := range o {
		if _, ok := c[key]; !ok {
			c[key] = value
		}
	}
	var oldProjects, curProjects map[string]jsontext.Value
	if json.Unmarshal(o["projects"], &oldProjects) == nil && json.Unmarshal(c["projects"], &curProjects) == nil &&
		oldProjects != nil && curProjects != nil {
		for path, entry := range oldProjects {
			curEntry, ok := curProjects[path]
			if !ok {
				curProjects[path] = entry
				continue
			}
			var oldKeys, curKeys map[string]jsontext.Value
			if json.Unmarshal(entry, &oldKeys) != nil || json.Unmarshal(curEntry, &curKeys) != nil ||
				oldKeys == nil || curKeys == nil {
				continue
			}
			for key, value := range oldKeys {
				if _, ok := curKeys[key]; !ok {
					curKeys[key] = value
				}
			}
			merged, err := json.Marshal(curKeys, json.Deterministic(true))
			if err != nil {
				return nil, err
			}
			curProjects[path] = merged
		}
		projects, err := json.Marshal(curProjects, json.Deterministic(true))
		if err != nil {
			return nil, err
		}
		c["projects"] = projects
	}
	return json.Marshal(c, json.Deterministic(true), jsontext.WithIndent("  "))
}
