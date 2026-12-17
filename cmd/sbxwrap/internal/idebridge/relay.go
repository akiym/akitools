package idebridge

import (
	"bytes"
	"crypto/subtle"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"time"
)

// Relay bridges a sandboxed Claude Code to the IDE plugin's WebSocket
// server. It runs inside the launcher process for the lifetime of the
// session and re-resolves the IDE's current lockfile on every incoming
// connection, rewriting the X-Claude-Code-Ide-Authorization header to the
// current token — so an IDE started after the session, or a port or token
// rotated by an IDE restart, doesn't strand the running session.
//
// The sandbox authenticates with SessionToken, generated at launch and
// seeded into the sandbox's lockfile; the IDE's own token never enters the
// sandbox. Connections are only accepted when they carry that token and no
// Origin header (browsers always send one) — the relay must not become an
// auth bypass for the IDE server.
type Relay struct {
	Workspace    string
	IdeDir       string
	ListenPort   int
	SessionToken string
	Logger       *log.Logger
}

const (
	authHeader  = "x-claude-code-ide-authorization"
	maxHeadSize = 64 * 1024
	headTimeout = 10 * time.Second
)

// Serve accepts connections until the listener is closed or the process
// exits.
func (r *Relay) Serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			r.Logger.Printf("accept: %v", err)
			return
		}
		go r.handle(conn)
	}
}

// findIDELock returns the port and token of the freshest lockfile in
// r.IdeDir covering r.Workspace, skipping our own listen port and locks
// whose pid is dead.
func (r *Relay) findIDELock() (port int, token string, ok bool) {
	port, lock, err := freshestHostLock(r.IdeDir, r.Workspace, r.ListenPort)
	if err != nil || lock == nil {
		return 0, "", false
	}
	return port, lock.AuthToken, true
}

func (r *Relay) handle(conn net.Conn) {
	defer func() { _ = conn.Close() }()

	head, rest, err := readHead(conn)
	if err != nil {
		r.Logger.Printf("reject: reading request head: %v", err)
		return
	}

	var (
		out         [][]byte
		clientToken string
	)
	for i, line := range bytes.Split(head, []byte("\r\n")) {
		if i == 0 {
			out = append(out, line)
			continue
		}
		name, value, found := bytes.Cut(line, []byte(":"))
		if !found {
			out = append(out, line)
			continue
		}
		switch strings.ToLower(strings.TrimSpace(string(name))) {
		case "origin":
			r.Logger.Print("reject: connection carries an Origin header (browser)")
			return
		case authHeader:
			clientToken = strings.TrimSpace(string(value))
		default:
			out = append(out, line)
		}
	}

	if r.SessionToken == "" ||
		subtle.ConstantTimeCompare([]byte(clientToken), []byte(r.SessionToken)) != 1 {
		r.Logger.Print("reject: missing or unrecognized auth token")
		return
	}
	idePort, currentToken, ok := r.findIDELock()
	if !ok {
		r.Logger.Print("reject: no IDE lockfile matches the workspace (IDE not running?)")
		return
	}
	if currentToken != "" {
		out = append(out, []byte(authHeader+": "+currentToken))
	}

	upstream, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", idePort))
	if err != nil {
		r.Logger.Printf("dial IDE at 127.0.0.1:%d: %v", idePort, err)
		return
	}
	defer func() { _ = upstream.Close() }()

	payload := append(bytes.Join(out, []byte("\r\n")), "\r\n\r\n"...)
	payload = append(payload, rest...)
	if _, err := upstream.Write(payload); err != nil {
		r.Logger.Printf("write to IDE: %v", err)
		return
	}

	go func() {
		_, _ = io.Copy(upstream, conn)
		_ = upstream.Close()
	}()
	_, _ = io.Copy(conn, upstream)
}

// readHead reads until the end of the HTTP request head and returns the
// head (without the trailing CRLFCRLF) plus whatever body bytes were
// over-read along with it.
func readHead(conn net.Conn) (head, rest []byte, err error) {
	if err := conn.SetReadDeadline(time.Now().Add(headTimeout)); err != nil {
		return nil, nil, err
	}
	defer func() {
		if err == nil {
			err = conn.SetReadDeadline(time.Time{})
		}
	}()

	var buf []byte
	chunk := make([]byte, 4096)
	for {
		if i := bytes.Index(buf, []byte("\r\n\r\n")); i >= 0 {
			return buf[:i], buf[i+4:], nil
		}
		if len(buf) > maxHeadSize {
			return nil, nil, fmt.Errorf("request head exceeds %d bytes", maxHeadSize)
		}
		n, err := conn.Read(chunk)
		if err != nil {
			return nil, nil, err
		}
		buf = append(buf, chunk[:n]...)
	}
}
