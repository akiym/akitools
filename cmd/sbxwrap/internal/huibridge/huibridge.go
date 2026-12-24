// Package huibridge lets the agent in one sandbox ask hui, the terminal
// workspace on the host, to start further sandboxed agents.
//
// The sandbox cannot be given hui's own socket: whoever connects to it can
// type into every pane and run commands on the host. So the launcher serves
// a small HTTP endpoint on the host's loopback for the length of the
// session, reached from the sandbox the way the IDE bridge is, and that
// endpoint takes one kind of request: start a worker in one of the
// directories the person named when launching. A request that passes the
// checks here goes to hui through `huictl spawn`, where a person approves it.
package huibridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/xdg"
)

// ports are the host loopback ports a session can serve on; it binds the
// first free one. They follow the IDE bridge's ten.
var ports = []int{52591, 52592, 52593, 52594, 52595, 52596, 52597, 52598, 52599, 52600}

const (
	tokenHeader = "X-Sbxwrap-Hui-Token"
	maxBody     = 256 * 1024
	// maxWait bounds one status poll, to stay under whatever idle limit the
	// sandbox's proxy has.
	maxWait = 25 * time.Second
	// deniedExit is how huictl says that the person refused.
	deniedExit = 3
)

//go:embed client.sh
var clientScript string

// Sandboxes answers the two questions the checks ask of `sbx ls`.
type Sandboxes interface {
	// Primary finds the agent's sandbox created from dir.
	Primary(agent, dir string) (name string, ok bool)
	// Launch finds the sandbox a launch from dir would attach to, which can
	// also be one that merely mounts it.
	Launch(agent, dir string) (name string, ok bool)
}

// Config describes the session a Bridge serves.
type Config struct {
	Sandbox   string
	Workspace string
	// Targets are the directories workers may be started in, resolved, the
	// session's own workspace among them.
	Targets   []string
	Sandboxes func() (Sandboxes, error)
	Logger    *log.Logger
	// run hands a spawn to hui and waits for the person's answer. nil means
	// huictl.
	run func(context.Context, Spawn) (denied bool, err error)
}

// Bridge is one session's endpoint.
type Bridge struct {
	cfg    Config
	token  string
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	nextID   int
	requests map[string]*request
	// pending is the request waiting for the person, or being checked. One at
	// a time: a pile of dialogs invites clicking through them.
	pending bool
	wg      sync.WaitGroup
}

// request is one accepted spawn. status and message are set before done is
// closed and not written after.
type request struct {
	done    chan struct{}
	status  string
	message string
}

// Preflight reports what on the host is missing for a bridge.
func Preflight() error {
	if os.Getenv("HUI_PANE") == "" {
		return errors.New("--hui works only in a hui pane (HUI_PANE is not set)")
	}
	if _, err := exec.LookPath("huictl"); err != nil {
		return fmt.Errorf("--hui needs hui's huictl on PATH: %w", err)
	}
	return nil
}

func newBridge(cfg Config) *Bridge {
	if cfg.Logger == nil {
		cfg.Logger = log.New(io.Discard, "", 0)
	}
	if cfg.run == nil {
		cfg.run = runHuictl
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Bridge{cfg: cfg, token: rand.Text(), ctx: ctx, cancel: cancel, requests: map[string]*request{}}
}

// Start binds a port and serves the bridge from this process. The sandbox
// still needs a network rule for the port, and Seed to learn of it.
func Start(cfg Config) (*Bridge, int, error) {
	port, listeners, err := bind(ports)
	if err != nil {
		return nil, 0, err
	}
	if cfg.Logger == nil {
		cfg.Logger = logger(port)
	}
	b := newBridge(cfg)
	server := &http.Server{Handler: b.handler(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: b.cfg.Logger}
	for _, ln := range listeners {
		go func() { _ = server.Serve(ln) }()
	}
	go func() {
		<-b.ctx.Done()
		_ = server.Close()
	}()
	b.cfg.Logger.Printf("listening on 127.0.0.1:%d for %s; targets: %s", port, cfg.Sandbox, strings.Join(cfg.Targets, ", "))
	return b, port, nil
}

func bind(ports []int) (int, []net.Listener, error) {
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
	return 0, nil, errors.New("all of the hui bridge's ports are busy")
}

// logger writes to the state directory: the launcher's stderr belongs to the
// interactive session.
func logger(port int) *log.Logger {
	discard := log.New(io.Discard, "", 0)
	dir, err := xdg.StateDir("sbxwrap", "hui-bridge")
	if err != nil || os.MkdirAll(dir, 0o700) != nil {
		return discard
	}
	file, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("bridge-%d.log", port)), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return discard
	}
	return log.New(file, "", log.LstdFlags)
}

// Seed puts the client command and this session's address and token into the
// sandbox.
func (b *Bridge) Seed(port int) error {
	return sbx.Exec(b.cfg.Sandbox, b.seedScript(port))
}

func (b *Bridge) seedScript(port int) string {
	conf := fmt.Sprintf("HUI_URL=http://host.docker.internal:%d\nHUI_TOKEN=%s\n", port, b.token)
	encode := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	return fmt.Sprintf(`set -e
umask 077
mkdir -p ~/.local/bin ~/.config/sbxwrap
printf '%%s' '%s' | base64 -d > ~/.config/sbxwrap/hui.env
printf '%%s' '%s' | base64 -d > ~/.local/bin/hui
chmod 755 ~/.local/bin/hui
`, encode(conf), encode(clientScript))
}

// Close ends the session: a request still waiting for the person is
// withdrawn, workers already started are left alone.
func (b *Bridge) Close() {
	b.cancel()
	b.wg.Wait()
}

func (b *Bridge) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/targets", b.handleTargets)
	mux.HandleFunc("POST /v1/spawn", b.handleSpawn)
	mux.HandleFunc("GET /v1/requests/{id}", b.handleStatus)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Browsers send Origin; nothing in a browser has business here.
		if r.Header.Get("Origin") != "" ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get(tokenHeader)), []byte(b.token)) != 1 {
			b.cfg.Logger.Printf("reject: %s without this session's token", r.URL.Path)
			http.Error(w, "this session may not use the hui bridge", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (b *Bridge) handleTargets(w http.ResponseWriter, _ *http.Request) {
	for _, target := range b.cfg.Targets {
		note := ""
		if target == b.cfg.Workspace {
			note = "\t(this session's directory: needs --worktree)"
		}
		fmt.Fprintf(w, "%s%s\n", target, note)
	}
}

func (b *Bridge) handleSpawn(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	if b.pending || b.ctx.Err() != nil {
		b.mu.Unlock()
		http.Error(w, "another request is still waiting for an answer in hui", http.StatusConflict)
		return
	}
	b.pending = true
	b.wg.Add(1)
	b.mu.Unlock()

	spawn, err := b.check(Request{
		Dir:      r.PostForm.Get("dir"),
		Agent:    r.PostForm.Get("agent"),
		Title:    r.PostForm.Get("title"),
		Worktree: r.PostForm.Get("worktree"),
		Prompt:   r.PostForm.Get("prompt"),
	})
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.pending = false
		b.wg.Done()
		b.cfg.Logger.Printf("refused: dir=%q agent=%q worktree=%q: %v",
			r.PostForm.Get("dir"), r.PostForm.Get("agent"), r.PostForm.Get("worktree"), err)
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	b.nextID++
	id := strconv.Itoa(b.nextID)
	req := &request{done: make(chan struct{})}
	b.requests[id] = req
	b.cfg.Logger.Printf("request %s: dir=%q agent=%q worktree=%q title=%q", id, spawn.Dir, spawn.Agent, spawn.Worktree, spawn.Title)
	go b.ask(id, req, spawn)
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprintln(w, id)
}

func (b *Bridge) ask(id string, req *request, spawn Spawn) {
	defer b.wg.Done()
	denied, err := b.cfg.run(b.ctx, spawn)
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case denied:
		req.status, req.message = "denied", "the person refused this in hui"
	case err != nil:
		req.status, req.message = "failed", strings.Join(strings.Fields(err.Error()), " ")
	default:
		req.status, req.message = "launched", spawn.Title
	}
	b.pending = false
	b.cfg.Logger.Printf("request %s: %s: %s", id, req.status, req.message)
	close(req.done)
}

func (b *Bridge) handleStatus(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	req, ok := b.requests[r.PathValue("id")]
	b.mu.Unlock()
	if !ok {
		http.Error(w, "no such request", http.StatusNotFound)
		return
	}
	seconds, _ := strconv.Atoi(r.URL.Query().Get("wait"))
	timer := time.NewTimer(min(time.Duration(max(seconds, 0))*time.Second, maxWait))
	defer timer.Stop()
	select {
	case <-req.done:
		fmt.Fprintf(w, "%s %s\n", req.status, req.message)
	case <-timer.C:
		fmt.Fprintln(w, "pending")
	case <-r.Context().Done():
	}
}

func huictlArgs(s Spawn) []string {
	args := []string{"spawn", "--dir", s.Dir, "--agent", s.Agent, "--title", s.Title}
	if s.Worktree != "" {
		args = append(args, "--worktree", s.Worktree)
	}
	if s.NewSandbox {
		args = append(args, "--new-sandbox")
	}
	return args
}

// runHuictl asks hui through huictl, which finds the session's pane in
// HUI_PANE and returns once the person has answered. Killing it withdraws
// the request.
func runHuictl(ctx context.Context, s Spawn) (denied bool, err error) {
	cmd := exec.CommandContext(ctx, "huictl", huictlArgs(s)...)
	cmd.Stdin = strings.NewReader(s.Prompt)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// Out of the terminal's foreground group: Ctrl+C is the agent's.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	if err == nil {
		return false, nil
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == deniedExit {
		return true, nil
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return false, errors.New(msg)
	}
	return false, fmt.Errorf("huictl: %w", err)
}
