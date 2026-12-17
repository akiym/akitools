package idebridge

import (
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// startFakeIDE serves plain HTTP on the loopback, echoing each request head
// back in the response body so tests can assert on what the relay forwarded.
func startFakeIDE(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				head, _, err := readHead(conn)
				if err != nil {
					return
				}
				_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(head), head)
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func writeLock(t *testing.T, dir string, port int, lock string) {
	t.Helper()
	path := filepath.Join(dir, fmt.Sprintf("%d.lock", port))
	if err := os.WriteFile(path, []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}
}

// startRelay serves a Relay for the workspace on an ephemeral port, with
// "session-tok" as its session token, and returns the address to dial.
func startRelay(t *testing.T, ideDir, workspace string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	relay := &Relay{
		Workspace:    workspace,
		IdeDir:       ideDir,
		ListenPort:   ln.Addr().(*net.TCPAddr).Port,
		SessionToken: "session-tok",
		Logger:       log.New(io.Discard, "", 0),
	}
	go relay.Serve(ln)
	return ln.Addr().String()
}

// request dials addr, sends one HTTP request with the given extra headers,
// and returns the full response ("" if the peer closed without replying).
func request(t *testing.T, addr string, headers ...string) string {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	lines := append([]string{"GET /mcp HTTP/1.1", "Host: h"}, headers...)
	if _, err := conn.Write([]byte(strings.Join(lines, "\r\n") + "\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	data, _ := io.ReadAll(conn)
	return string(data)
}

func TestRelay(t *testing.T) {
	idePort := startFakeIDE(t)
	ideDir := t.TempDir()
	workspace := "/work/project"
	writeLock(t, ideDir, idePort, fmt.Sprintf(
		`{"workspaceFolders": ["%s"], "pid": %d, "ideName": "IntelliJ IDEA", "transport": "ws", "authToken": "tok-1"}`,
		workspace, os.Getpid()))
	addr := startRelay(t, ideDir, workspace)

	t.Run("session token is accepted and rewritten to the IDE's", func(t *testing.T) {
		resp := request(t, addr, "X-Claude-Code-Ide-Authorization: session-tok")
		if !strings.HasPrefix(resp, "HTTP/1.1 200 OK") {
			t.Fatalf("expected 200 from the fake IDE, got %q", resp)
		}
		if !strings.Contains(resp, authHeader+": tok-1") {
			t.Errorf("auth header was not rewritten to the IDE's token: %q", resp)
		}
	})

	t.Run("the IDE's own token is not a client credential", func(t *testing.T) {
		if resp := request(t, addr, "X-Claude-Code-Ide-Authorization: tok-1"); resp != "" {
			t.Errorf("expected the connection to close without data, got %q", resp)
		}
	})

	t.Run("unknown token is rejected", func(t *testing.T) {
		if resp := request(t, addr, "X-Claude-Code-Ide-Authorization: tok-evil"); resp != "" {
			t.Errorf("expected the connection to close without data, got %q", resp)
		}
	})

	t.Run("missing token is rejected", func(t *testing.T) {
		if resp := request(t, addr); resp != "" {
			t.Errorf("expected the connection to close without data, got %q", resp)
		}
	})

	t.Run("browser Origin is rejected even with a valid token", func(t *testing.T) {
		resp := request(t, addr,
			"X-Claude-Code-Ide-Authorization: session-tok",
			"Origin: http://evil.example")
		if resp != "" {
			t.Errorf("expected the connection to close without data, got %q", resp)
		}
	})

	t.Run("rotated IDE token is picked up on the next connection", func(t *testing.T) {
		writeLock(t, ideDir, idePort, fmt.Sprintf(
			`{"workspaceFolders": ["%s"], "pid": %d, "ideName": "IntelliJ IDEA", "transport": "ws", "authToken": "tok-2"}`,
			workspace, os.Getpid()))
		resp := request(t, addr, "X-Claude-Code-Ide-Authorization: session-tok")
		if !strings.HasPrefix(resp, "HTTP/1.1 200 OK") {
			t.Fatalf("expected 200 from the fake IDE, got %q", resp)
		}
		if !strings.Contains(resp, authHeader+": tok-2") {
			t.Errorf("auth header was not rewritten to the current token: %q", resp)
		}
	})
}

func TestRelayAcceptsIDEStartedLater(t *testing.T) {
	ideDir := t.TempDir()
	workspace := "/work/project"
	addr := startRelay(t, ideDir, workspace)

	if resp := request(t, addr, "X-Claude-Code-Ide-Authorization: session-tok"); resp != "" {
		t.Fatalf("expected rejection before the IDE starts, got %q", resp)
	}

	idePort := startFakeIDE(t)
	writeLock(t, ideDir, idePort, fmt.Sprintf(
		`{"workspaceFolders": ["%s"], "pid": %d, "ideName": "IntelliJ IDEA", "transport": "ws", "authToken": "tok-late"}`,
		workspace, os.Getpid()))

	resp := request(t, addr, "X-Claude-Code-Ide-Authorization: session-tok")
	if !strings.HasPrefix(resp, "HTTP/1.1 200 OK") {
		t.Fatalf("expected 200 once the IDE is up, got %q", resp)
	}
	if !strings.Contains(resp, authHeader+": tok-late") {
		t.Errorf("auth header was not rewritten to the IDE's token: %q", resp)
	}
}

func TestRelayRejectsWithoutMatchingLock(t *testing.T) {
	addr := startRelay(t, t.TempDir(), "/work/project")
	if resp := request(t, addr, "X-Claude-Code-Ide-Authorization: session-tok"); resp != "" {
		t.Errorf("expected the connection to close without data, got %q", resp)
	}
}

func TestRelaySkipsLocksWithDeadPid(t *testing.T) {
	idePort := startFakeIDE(t)
	ideDir := t.TempDir()
	workspace := "/work/project"
	writeLock(t, ideDir, idePort, fmt.Sprintf(
		`{"workspaceFolders": ["%s"], "pid": %d, "authToken": "tok-dead"}`,
		workspace, deadPid(t)))
	addr := startRelay(t, ideDir, workspace)
	if resp := request(t, addr, "X-Claude-Code-Ide-Authorization: session-tok"); resp != "" {
		t.Errorf("expected the connection to close without data, got %q", resp)
	}
}
