package idebridge

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// deadPid returns the pid of a process that has already been reaped.
func deadPid(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestCoversWorkspace(t *testing.T) {
	tests := []struct {
		folders   []string
		workspace string
		want      bool
	}{
		{[]string{"/work/project"}, "/work/project", true},
		{[]string{"/work/project"}, "/work/project/sub/dir", true},
		{[]string{"/work/project"}, "/work/project2", false},
		{[]string{"/work/other", "/work/project"}, "/work/project", true},
		{[]string{"/work/project/"}, "/work/project", true},
		{[]string{""}, "/work/project", false},
		{nil, "/work/project", false},
	}
	for _, tt := range tests {
		if got := CoversWorkspace(tt.folders, tt.workspace); got != tt.want {
			t.Errorf("CoversWorkspace(%q, %q) = %v, want %v", tt.folders, tt.workspace, got, tt.want)
		}
	}
}

func TestFindHostLock(t *testing.T) {
	dir := t.TempDir()
	workspace := "/work/project"
	alive := os.Getpid()

	writeLock(t, dir, 40001, fmt.Sprintf(`{"workspaceFolders": ["/work/other"], "pid": %d, "authToken": "other-ws"}`, alive))
	writeLock(t, dir, 40002, fmt.Sprintf(`{"workspaceFolders": ["%s"], "pid": %d, "authToken": "dead"}`, workspace, deadPid(t)))
	writeLock(t, dir, 40003, fmt.Sprintf(`{"workspaceFolders": ["%s"], "pid": %d, "authToken": "old"}`, workspace, alive))
	writeLock(t, dir, 40004, fmt.Sprintf(`{"workspaceFolders": ["%s"], "pid": %d, "authToken": "new"}`, workspace, alive))
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "40003.lock"), old, old); err != nil {
		t.Fatal(err)
	}

	lock, err := FindHostLock(dir, workspace)
	if err != nil {
		t.Fatal(err)
	}
	if lock == nil {
		t.Fatal("expected a lock, got nil")
	}
	if lock.AuthToken != "new" {
		t.Errorf("expected the freshest matching lock (token %q), got %q", "new", lock.AuthToken)
	}

	lock, err = FindHostLock(dir, "/nowhere")
	if err != nil {
		t.Fatal(err)
	}
	if lock != nil {
		t.Errorf("expected no lock for an uncovered workspace, got %+v", lock)
	}

	lock, err = FindHostLock(filepath.Join(dir, "missing"), workspace)
	if err != nil {
		t.Fatal(err)
	}
	if lock != nil {
		t.Errorf("expected no lock for a missing dir, got %+v", lock)
	}
}

func TestFindHostLockWithoutPid(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, 40001, `{"workspaceFolders": ["/work/project"], "authToken": "no-pid"}`)
	lock, err := FindHostLock(dir, "/work/project")
	if err != nil {
		t.Fatal(err)
	}
	if lock == nil || lock.AuthToken != "no-pid" {
		t.Errorf("expected the pid-less lock to match, got %+v", lock)
	}
}

func TestBindRelayPort(t *testing.T) {
	ports := freePorts(t, 2)

	port1, listeners1, err := bindRelayPort(ports)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(listeners1)
	if port1 != ports[0] {
		t.Errorf("expected the first port %d, got %d", ports[0], port1)
	}

	port2, listeners2, err := bindRelayPort(ports)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(listeners2)
	if port2 != ports[1] {
		t.Errorf("expected the second port %d, got %d", ports[1], port2)
	}

	if _, _, err := bindRelayPort(ports); err == nil {
		t.Error("expected an error when all ports are busy")
	}
}

// freePorts reserves n distinct loopback ports and releases them, so the
// test can bind them again immediately.
func freePorts(t *testing.T, n int) []int {
	t.Helper()
	var (
		ports     []int
		listeners []net.Listener
	)
	for range n {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, ln)
		ports = append(ports, ln.Addr().(*net.TCPAddr).Port)
	}
	closeAll(listeners)
	return ports
}

func closeAll(listeners []net.Listener) {
	for _, ln := range listeners {
		_ = ln.Close()
	}
}
