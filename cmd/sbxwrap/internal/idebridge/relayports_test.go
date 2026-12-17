package idebridge

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// kitSpec is the sbxwrap-claude kit whose permissions.network.allow list is
// what actually lets the sandbox reach a relay port. Both idebridge.go and
// the spec carry a comment telling the reader to keep the two in step; this
// test is what makes that true. A port added to RelayPorts alone binds fine
// on the host and is simply never reachable from the sandbox, so the failure
// presents as "the IDE stopped connecting" with nothing else complaining.
const kitSpec = "../assets/kits/sbxwrap-claude/spec.yaml"

func TestRelayPortsMatchTheSbxwrapClaudeKit(t *testing.T) {
	data, err := os.ReadFile(filepath.Clean(kitSpec))
	if err != nil {
		t.Fatal(err)
	}
	// A commented-out line must not count as an allowed one.
	allowed := map[string]bool{}
	for line := range strings.SplitSeq(string(data), "\n") {
		entry, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if !ok {
			continue
		}
		if host, ok := strings.CutPrefix(strings.TrimSpace(entry), "localhost:"); ok {
			allowed[host] = true
		}
	}
	for _, port := range RelayPorts {
		if !allowed[strconv.Itoa(port)] {
			t.Errorf("%s does not allow localhost:%d, so the sandbox cannot reach that relay", kitSpec, port)
		}
		delete(allowed, strconv.Itoa(port))
	}
	for port := range allowed {
		t.Errorf("%s allows localhost:%s, which no longer is a relay port", kitSpec, port)
	}
}
