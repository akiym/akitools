package sbxwrap

import (
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// dfSample is `sbx df --format json` on v0.54.0, cut down to a few entries
// and to one image; the field set is untouched.
const dfSample = `{
  "containers": [
    {"created_at": "2026-11-09T02:32:14.569722Z", "id": "86e1cd2d51f7", "image": "sandbox-kit-assembled:4d0cc077afc06928", "local_volumes": 0, "name": "claude-burp", "size": 1000, "state": "stopped"},
    {"created_at": "2026-09-01T00:00:00Z", "id": "caacd538810a", "image": "my-sbx-templates:claude-code", "local_volumes": 2, "name": "claude-burp-rsc", "size": 300, "state": "running"},
    {"created_at": "2026-11-18T00:00:00Z", "id": "cd3dc52b1d9b", "image": "sandbox-kit-assembled:f71a6e334b89f7b3", "local_volumes": 0, "name": "codex-x", "size": 5000, "state": "stopped"}
  ],
  "images": [
    {"containers": 0, "created_at": "2026-07-19T17:59:28.397891Z", "id": "sha256:ae8a46a10575", "names": ["docker.io/docker/sandbox-templates:claude-code-docker"], "shared_size": 1556361216, "size": 2727557118, "unique_size": 1171195902}
  ],
  "summaries": [
    {"active": 4, "reclaimable": 11928667930, "size": 22754370468, "total_count": 58, "type": "Images"},
    {"active": 3, "reclaimable": 27843821568, "size": 46760554496, "total_count": 29, "type": "Containers"},
    {"active": 85, "reclaimable": 0, "size": 5452275712, "total_count": 85, "type": "Local Volumes"}
  ],
  "volumes": [
    {"links": 1, "name": "sandbox-plugin-claude-burp-rsc-claude-691d2fcf7e8e", "size": 40},
    {"links": 1, "name": "sandbox-plugin-claude-burp-rsc-claude-a7a1bbdca8f1", "size": 2},
    {"links": 1, "name": "sandbox-plugin-claude-gone-claude-a7a1bbdca8f1", "size": 7},
    {"links": 1, "name": "something-else", "size": 1}
  ]
}`

func TestDuRows(t *testing.T) {
	var df diskUsage
	if err := json.Unmarshal([]byte(dfSample), &df); err != nil {
		t.Fatal(err)
	}
	list := []sbx.Sandbox{
		{Name: "claude-burp", Agent: "claude"},
		{Name: "claude-burp-rsc", Agent: "claude"},
		{Name: "codex-x", Agent: "codex"},
	}
	rows, orphaned := duRows(df, list)
	// claude-burp は claude-burp-rsc の接頭辞だが、その volume を取らない
	want := []duRow{
		{name: "codex-x", status: "stopped", rootfs: 5000},
		{name: "claude-burp", status: "stopped", rootfs: 1000},
		{name: "claude-burp-rsc", status: "running", rootfs: 300, volumes: 42},
	}
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d: %+v", len(rows), len(want), rows)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, rows[i], want[i])
		}
	}
	if orphaned != 8 {
		t.Errorf("orphaned = %d, want 8", orphaned)
	}
	if got := df.imagesSize(); got != 22754370468 {
		t.Errorf("imagesSize = %d, want 22754370468", got)
	}
}

func TestFormatDuTable(t *testing.T) {
	rows := []duRow{
		{name: "claude-website", status: "running", rootfs: 20935319552, volumes: 5476083712},
		{name: "claude-data-pipeline-v2", status: "stopped", rootfs: 54837248, volumes: 4298752},
	}
	got := formatDuTable(rows, 0, 12670992384)
	want := strings.Join([]string{
		"NAME                     STATUS    ROOTFS  VOLUMES     TOTAL",
		"claude-website           running    19.5G     5.1G     24.6G",
		"claude-data-pipeline-v2  stopped    52.3M     4.1M     56.4M",
		"images (templates, kits)                               11.8G",
		"total                                                  36.5G",
		"",
	}, "\n")
	if got != want {
		t.Errorf("table mismatch\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestFormatDuTableOrphanedVolumes(t *testing.T) {
	got := formatDuTable(nil, 2048, 1024)
	want := strings.Join([]string{
		"NAME  STATUS   ROOTFS  VOLUMES     TOTAL",
		"volumes of no listed sandbox        2.0K",
		"images (templates, kits)            1.0K",
		"total                               3.0K",
		"",
	}, "\n")
	if got != want {
		t.Errorf("table mismatch\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestHumanSize(t *testing.T) {
	tests := []struct {
		n    int64
		want string
	}{
		{0, "0B"},
		{1023, "1023B"},
		{1024, "1.0K"},
		{1536, "1.5K"},
		{1 << 20, "1.0M"},
		{3 << 29, "1.5G"},
		{20 << 30, "20.0G"},
		{157<<30 + 200<<20, "157.2G"},
		{1 << 40, "1.0T"},
	}
	for _, tt := range tests {
		if got := humanSize(tt.n); got != tt.want {
			t.Errorf("humanSize(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}
