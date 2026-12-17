// Package idebridge bridges the host's Claude Code IDE plugin (JetBrains /
// VS Code) into a sandbox.
//
// The plugin serves WebSocket MCP on 127.0.0.1:<random port> and records the
// port plus an auth token in ~/.claude/ide/<port>.lock; both rotate on every
// IDE restart, while a sandbox's egress allowlist is static. So each launch
// binds one of a few fixed ports — allowed as localhost:<port> by the
// sbxwrap-claude kit — serves a relay from the launcher process itself, and
// seeds a matching lockfile inside the sandbox. Claude there connects to
// ws://host.docker.internal:<fixed port> (CLAUDE_CODE_IDE_HOST_OVERRIDE),
// which the sandbox proxy delivers to the relay.
//
// The relay serves whether or not an IDE is running at launch: the sandbox
// lockfile carries a session token generated here, and the relay resolves
// the IDE's own lockfile per connection — so an IDE started mid-session is
// picked up on claude's next connection attempt.
package idebridge

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/xdg"
)

// RelayPorts are the fixed host loopback ports the sbxwrap-claude kit allows
// egress to; each concurrent session binds the first free one. Ten of them,
// matching the ten concurrent sandboxes this launcher is sized for — the
// list must stay in step with `permissions.network.allow` in
// kits/sbxwrap-claude/spec.yaml, which is what actually lets the sandbox reach
// them.
var RelayPorts = []int{52581, 52582, 52583, 52584, 52585, 52586, 52587, 52588, 52589, 52590}

// HostLock is a ~/.claude/ide/<port>.lock file written by an IDE plugin.
type HostLock struct {
	WorkspaceFolders []string `json:"workspaceFolders"`
	PID              int      `json:"pid"`
	IdeName          string   `json:"ideName"`
	AuthToken        string   `json:"authToken"`
}

// Setup wires the IDE bridge for a sandbox and reports whether a relay is
// now serving from this process. The relay starts even when no IDE serves
// the workspace yet, so an IDE launched later just works. Best-effort: any
// error it returns is worth a warning but must not block the launch.
func Setup(sandbox, workspace string) (background bool, err error) {
	lock, err := FindHostLock(ClaudeIdeDir(), workspace)
	if err != nil {
		return false, fmt.Errorf("IDE bridge: %w", err)
	}
	token, err := newSessionToken()
	if err != nil {
		return false, fmt.Errorf("IDE bridge: %w", err)
	}
	port, listeners, err := bindRelayPort(RelayPorts)
	if err != nil {
		return false, fmt.Errorf("IDE bridge: %w", err)
	}
	relay := &Relay{
		Workspace:    workspace,
		IdeDir:       ClaudeIdeDir(),
		ListenPort:   port,
		SessionToken: token,
		Logger:       relayLogger(port),
	}
	relay.Logger.Printf("listening on 127.0.0.1:%d for %s", port, workspace)
	for _, ln := range listeners {
		go relay.Serve(ln)
	}

	// The lockfile needs an ideName before any IDE has said its name; the
	// field is cosmetic in claude's /ide output.
	ideName := "IDE"
	if lock != nil && lock.IdeName != "" {
		ideName = lock.IdeName
	}
	if err := writeSandboxLock(sandbox, port, ideName, token, workspace); err != nil {
		return true, err
	}
	if lock != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap claude: IDE bridge: %s <-> localhost:%d\n", ideName, port)
	} else {
		fmt.Fprintf(os.Stderr, "sbxwrap claude: IDE bridge: localhost:%d (no IDE yet; connects when one opens %s)\n", port, workspace)
	}
	return true, nil
}

// newSessionToken returns the random token the sandboxed claude presents to
// the relay; the IDE's own token never enters the sandbox.
func newSessionToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// bindRelayPort binds the first free relay port; a bind failure means
// another session's relay is serving there.
func bindRelayPort(ports []int) (int, []net.Listener, error) {
	for _, port := range ports {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		listeners := []net.Listener{ln}
		// Best effort: the sandbox proxy may dial the IPv6 loopback instead.
		if ln6, err := net.Listen("tcp", fmt.Sprintf("[::1]:%d", port)); err == nil {
			listeners = append(listeners, ln6)
		}
		return port, listeners, nil
	}
	return 0, nil, errors.New("all relay ports are busy")
}

// relayLogger logs to relay-<port>.log in the state directory; the
// launcher's stderr belongs to the interactive session and must stay clean.
func relayLogger(port int) *log.Logger {
	dir := StateDir()
	if dir == "" {
		return log.New(io.Discard, "", 0)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return log.New(io.Discard, "", 0)
	}
	file, err := os.Create(filepath.Join(dir, fmt.Sprintf("relay-%d.log", port)))
	if err != nil {
		return log.New(io.Discard, "", 0)
	}
	return log.New(file, "", log.LstdFlags)
}

// StateDir holds relay logs, under the XDG state directory; "" when the
// home directory cannot be determined, which just leaves the relay unlogged.
func StateDir() string {
	dir, err := xdg.StateDir("sbxwrap", "claude-code-relay")
	if err != nil {
		return ""
	}
	return dir
}

// ClaudeIdeDir is where Claude Code and the IDE plugins keep their
// lockfiles; the location is fixed by them, not by us.
func ClaudeIdeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "ide")
}

// eachHostLock parses every <port>.lock file in dir and passes it to fn.
func eachHostLock(dir string, fn func(port int, mtime time.Time, lock *HostLock)) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		name, isLock := strings.CutSuffix(entry.Name(), ".lock")
		if !isLock {
			continue
		}
		port, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var lock HostLock
		if err := json.Unmarshal(data, &lock); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		fn(port, info.ModTime(), &lock)
	}
	return nil
}

// FindHostLock returns the freshest lockfile in dir whose workspaceFolders
// cover workspace and whose pid (if any) is alive, or nil if there is none.
func FindHostLock(dir, workspace string) (*HostLock, error) {
	_, lock, err := freshestHostLock(dir, workspace, -1)
	return lock, err
}

// freshestHostLock is FindHostLock that also skips the lockfile of skipPort
// and returns its port. Setup and the relay both pick through here, so the
// IDE reported at launch is the one the relay later connects to.
func freshestHostLock(dir, workspace string, skipPort int) (port int, best *HostLock, err error) {
	var bestMtime time.Time
	err = eachHostLock(dir, func(lockPort int, mtime time.Time, lock *HostLock) {
		if lockPort == skipPort {
			return
		}
		if !CoversWorkspace(lock.WorkspaceFolders, workspace) {
			return
		}
		if lock.PID > 0 && !PidAlive(lock.PID) {
			return
		}
		if best == nil || mtime.After(bestMtime) {
			port, best, bestMtime = lockPort, lock, mtime
		}
	})
	if err != nil {
		return 0, nil, err
	}
	return port, best, nil
}

// CoversWorkspace reports whether workspace equals or lives under any of
// folders.
func CoversWorkspace(folders []string, workspace string) bool {
	for _, folder := range folders {
		if folder == "" {
			continue
		}
		folder = filepath.Clean(folder)
		if workspace == folder || strings.HasPrefix(workspace, folder+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// PidAlive reports whether pid exists (EPERM still means it exists).
func PidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// writeSandboxLock seeds ~/.claude/ide/<port>.lock inside the sandbox so
// claude's /ide and auto-connect find the bridge. It carries the relay's
// session token, never the IDE's. No pid field on purpose: the IDE's host
// pid does not exist inside the sandbox and a dead pid makes claude delete
// the lockfile.
func writeSandboxLock(sandbox string, port int, ideName, token, workspace string) error {
	payload, err := json.Marshal(map[string]any{
		"workspaceFolders": []string{workspace},
		"ideName":          ideName,
		"transport":        "ws",
		"authToken":        token,
	})
	if err != nil {
		return err
	}
	b64 := base64.StdEncoding.EncodeToString(payload)
	script := fmt.Sprintf(
		"mkdir -p ~/.claude/ide && rm -f ~/.claude/ide/*.lock && printf '%%s' '%s' | base64 -d > ~/.claude/ide/%d.lock",
		b64, port)
	return sbx.Exec(sandbox, script)
}
