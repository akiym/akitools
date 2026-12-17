package sbx

import "testing"

// From `sbx ls --json` on macOS (v0.37.0), trimmed to three sandboxes: one
// stopped and two running, with the top-level array of v0.48 instead of the
// former {"sandboxes": [...]} wrapper. The "ports" arrays the launcher does
// not read are kept as a record of the shape — the stopped sandbox carries no
// "ports" key at all even though it has been published to before.
const listSample = `[
    {
      "name": "claude-api",
      "id": "3e286d58-e213-4761-a8a5-1a0474fb9071",
      "agent": "claude",
      "status": "stopped",
      "workspaces": [
        "/Users/you/src/api"
      ]
    },
    {
      "name": "claude-website",
      "id": "f6aa951c-e57a-4167-8bd6-bb0537bf2de5",
      "agent": "claude",
      "status": "running",
      "ports": [
        {
          "host_ip": "127.0.0.1",
          "host_port": 52591,
          "sandbox_port": 52591,
          "protocol": "tcp"
        },
        {
          "host_ip": "127.0.0.1",
          "host_port": 52592,
          "sandbox_port": 52592,
          "protocol": "tcp"
        }
      ],
      "workspaces": [
        "/Users/you/src/website"
      ]
    },
    {
      "name": "claude-sbx-templates",
      "id": "0942741d-1004-410e-81ea-35301aa62137",
      "agent": "claude",
      "status": "running",
      "ports": [
        {
          "host_ip": "127.0.0.1",
          "host_port": 23453,
          "sandbox_port": 52593,
          "protocol": "tcp"
        },
        {
          "host_ip": "127.0.0.1",
          "host_port": 52593,
          "sandbox_port": 52593,
          "protocol": "tcp"
        }
      ],
      "workspaces": [
        "/Users/you/src/sbx-templates"
      ]
    }
]`

func TestParseListReadsTheFieldsTheLauncherNeeds(t *testing.T) {
	sandboxes, err := parseList([]byte(listSample))
	if err != nil {
		t.Fatalf("parseList: %v", err)
	}
	if len(sandboxes) != 3 {
		t.Fatalf("got %d sandboxes, want 3", len(sandboxes))
	}

	stopped := sandboxes[0]
	if stopped.Name != "claude-api" || stopped.Agent != "claude" || stopped.Status != "stopped" {
		t.Errorf("stopped sandbox = %+v", stopped)
	}
	if len(stopped.Workspaces) != 1 || stopped.Workspaces[0] != "/Users/you/src/api" {
		t.Errorf("workspaces = %v", stopped.Workspaces)
	}

	if running := sandboxes[2]; running.Name != "claude-sbx-templates" || running.Status != "running" {
		t.Errorf("running sandbox = %+v", running)
	}
}

func TestParseListRejectsNonJSON(t *testing.T) {
	if _, err := parseList([]byte("not json")); err == nil {
		t.Fatal("parseList accepted output that is not JSON")
	}
}

// sbx v0.50 prints its update notice on stdout once a day, after the JSON
// even under --json.
func TestParseListIgnoresTrailingUpdateNotice(t *testing.T) {
	out := listSample + "\n╭──────────────────────────────╮\n│  Update available: v0.50.1   │\n╰──────────────────────────────╯\n"
	sandboxes, err := parseList([]byte(out))
	if err != nil {
		t.Fatalf("parseList: %v", err)
	}
	if len(sandboxes) != 3 {
		t.Fatalf("got %d sandboxes, want 3", len(sandboxes))
	}
}
