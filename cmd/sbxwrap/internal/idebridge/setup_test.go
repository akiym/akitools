package idebridge

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// installStubSbx puts a fake `sbx` first on PATH whose `exec` runs the
// given command against sandboxHome, so writeSandboxLock lands there.
func installStubSbx(t *testing.T, sandboxHome string) {
	t.Helper()
	dir := t.TempDir()
	script := fmt.Sprintf(`#!/bin/bash
[ "$1" = exec ] || { echo "expected sbx exec, got: $*" >&2; exit 64; }
shift # exec
shift # sandbox name
[ "$1" = "--" ] && shift
HOME=%q "$@"
`, sandboxHome)
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestSetupTwoConcurrentSessions(t *testing.T) {
	home := t.TempDir()
	sandboxHome := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	installStubSbx(t, sandboxHome)

	orig := RelayPorts
	RelayPorts = freePorts(t, 2)
	t.Cleanup(func() { RelayPorts = orig })

	ideDir := filepath.Join(home, ".claude", "ide")
	if err := os.MkdirAll(ideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLock(t, ideDir, 40001, fmt.Sprintf(
		`{"workspaceFolders": ["/work/one"], "pid": %d, "ideName": "IntelliJ IDEA", "authToken": "tok-1"}`,
		os.Getpid()))
	writeLock(t, ideDir, 40002, fmt.Sprintf(
		`{"workspaceFolders": ["/work/two"], "pid": %d, "ideName": "IntelliJ IDEA", "authToken": "tok-2"}`,
		os.Getpid()))

	background, err := Setup("sb1", "/work/one")
	if err != nil {
		t.Fatalf("first Setup: %v", err)
	}
	if !background {
		t.Fatal("first Setup should leave a relay serving")
	}
	lockPath := filepath.Join(sandboxHome, ".claude", "ide", fmt.Sprintf("%d.lock", RelayPorts[0]))
	sboxLock := readSandboxLock(t, lockPath)
	if sboxLock.AuthToken == "" || sboxLock.AuthToken == "tok-1" {
		t.Errorf("sandbox lockfile must carry a generated session token, got %q", sboxLock.AuthToken)
	}

	background, err = Setup("sb2", "/work/two")
	if err != nil {
		t.Fatalf("second Setup: %v", err)
	}
	if !background {
		t.Fatal("second Setup should leave a relay serving")
	}
	// The sandbox homes are shared in this test; the second write removes
	// the first lockfile, which is fine — real sandboxes are distinct.
	lockPath = filepath.Join(sandboxHome, ".claude", "ide", fmt.Sprintf("%d.lock", RelayPorts[1]))
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("second session's sandbox lockfile: %v", err)
	}
}

func TestSetupWithoutIDEServesALaterIDE(t *testing.T) {
	home := t.TempDir()
	sandboxHome := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	installStubSbx(t, sandboxHome)

	orig := RelayPorts
	RelayPorts = freePorts(t, 1)
	t.Cleanup(func() { RelayPorts = orig })

	sandboxIdeDir := filepath.Join(sandboxHome, ".claude", "ide")
	if err := os.MkdirAll(sandboxIdeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLock(t, sandboxIdeDir, 52581, `{"workspaceFolders": ["/work/one"]}`)

	background, err := Setup("sb1", "/work/one")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if !background {
		t.Fatal("Setup without an IDE should still leave a relay serving")
	}
	if _, err := os.Stat(filepath.Join(sandboxIdeDir, "52581.lock")); !os.IsNotExist(err) {
		t.Errorf("stale sandbox lockfile should have been removed, stat err: %v", err)
	}
	lockPath := filepath.Join(sandboxIdeDir, fmt.Sprintf("%d.lock", RelayPorts[0]))
	sboxLock := readSandboxLock(t, lockPath)
	if sboxLock.AuthToken == "" {
		t.Fatal("sandbox lockfile has no session token")
	}

	// The IDE starts after the session; the relay must pick it up.
	idePort := startFakeIDE(t)
	hostIdeDir := filepath.Join(home, ".claude", "ide")
	if err := os.MkdirAll(hostIdeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLock(t, hostIdeDir, idePort, fmt.Sprintf(
		`{"workspaceFolders": ["/work/one"], "pid": %d, "ideName": "IntelliJ IDEA", "authToken": "tok-late"}`,
		os.Getpid()))

	addr := fmt.Sprintf("127.0.0.1:%d", RelayPorts[0])
	resp := request(t, addr, "X-Claude-Code-Ide-Authorization: "+sboxLock.AuthToken)
	if !strings.HasPrefix(resp, "HTTP/1.1 200 OK") {
		t.Fatalf("expected 200 through the relay once the IDE is up, got %q", resp)
	}
	if !strings.Contains(resp, authHeader+": tok-late") {
		t.Errorf("auth header was not rewritten to the IDE's token: %q", resp)
	}
}

func readSandboxLock(t *testing.T, path string) HostLock {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("sandbox lockfile: %v", err)
	}
	var lock HostLock
	if err := json.Unmarshal(data, &lock); err != nil {
		t.Fatalf("sandbox lockfile: %v", err)
	}
	return lock
}
