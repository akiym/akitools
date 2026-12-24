package huibridge

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeSandboxes maps "agent dir" to the sandbox created there. mounted holds
// the ones that only mount the directory.
type fakeSandboxes struct{ primary, mounted map[string]string }

func (f fakeSandboxes) Primary(agent, dir string) (string, bool) {
	name, ok := f.primary[agent+" "+dir]
	return name, ok
}

func (f fakeSandboxes) Launch(agent, dir string) (string, bool) {
	if name, ok := f.Primary(agent, dir); ok {
		return name, true
	}
	name, ok := f.mounted[agent+" "+dir]
	return name, ok
}

func gitRepo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	return dir
}

func testBridge(t *testing.T, workspace string, others []string, mounted map[string]string, run func(context.Context, Spawn) (bool, error)) *Bridge {
	t.Helper()
	sandboxes := fakeSandboxes{primary: map[string]string{"claude " + workspace: "own"}, mounted: mounted}
	for _, dir := range others {
		if filepath.Base(dir) != "nosandbox" {
			sandboxes.primary["claude "+dir] = "other"
		}
	}
	b := newBridge(Config{
		Sandbox:   "own",
		Workspace: workspace,
		Targets:   append([]string{workspace}, others...),
		Sandboxes: func() (Sandboxes, error) { return sandboxes, nil },
		run:       run,
	})
	t.Cleanup(b.Close)
	return b
}

func TestCheck(t *testing.T) {
	repo := gitRepo(t)
	web := gitRepo(t)
	sub := filepath.Join(web, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	b := testBridge(t, repo, []string{web, sub, "/src/nosandbox"},
		map[string]string{"claude " + repo + "-worktrees/mounted": "own"}, nil)
	base := Request{Dir: web, Agent: "claude", Title: "t", Prompt: "p"}

	tests := []struct {
		name       string
		edit       func(*Request)
		wantErr    string
		newSandbox bool
	}{
		{"an allowed directory", func(*Request) {}, "", false},
		{"by name", func(r *Request) { r.Dir = filepath.Base(web) }, "", false},
		{"relative to the workspace", func(r *Request) { r.Dir, _ = filepath.Rel(repo, web) }, "", false},
		{"a new worktree", func(r *Request) { r.Worktree = "feat/x" }, "", true},
		{"a worktree of the session's repository", func(r *Request) { r.Dir, r.Worktree = repo, "feat-x" }, "", true},
		{"the session's own directory", func(r *Request) { r.Dir = repo }, "share this session's sandbox", false},
		{"a worktree the session's sandbox mounts", func(r *Request) { r.Dir, r.Worktree = repo, "mounted" }, "share this session's sandbox", false},
		{"a directory never launched in", func(r *Request) { r.Dir = "/src/nosandbox" }, "has no claude sandbox", false},
		{"a directory not allowed", func(r *Request) { r.Dir = filepath.Dir(web) }, "not a directory this session", false},
		{"below an allowed directory", func(r *Request) { r.Dir = web + "/other" }, "not a directory this session", false},
		{"no directory", func(r *Request) { r.Dir = "" }, "not a directory this session", false},
		{"a worktree from a subdirectory", func(r *Request) { r.Dir, r.Worktree = sub, "x" }, "main worktree", false},
		{"an agent that is no worker", func(r *Request) { r.Agent = "bash" }, "agent must be one of", false},
		{"a branch that is a flag", func(r *Request) { r.Worktree = "--no-prompt=allow" }, "branch name", false},
		{"a branch that climbs", func(r *Request) { r.Worktree = "../../x" }, "branch name", false},
		{"a title that writes to the terminal", func(r *Request) { r.Title = "a\x1b[2J" }, "single line", false},
		{"no title", func(r *Request) { r.Title = " " }, "title is required", false},
		{"no prompt", func(r *Request) { r.Prompt = "\n" }, "prompt is required", false},
		{"a huge prompt", func(r *Request) { r.Prompt = strings.Repeat("x", maxPromptBytes+1) }, "exceeds", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := base
			tt.edit(&r)
			got, err := b.check(r)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("check() error = %v, want one containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !filepath.IsAbs(got.Dir) || got.NewSandbox != tt.newSandbox {
				t.Errorf("check() = %+v, want NewSandbox %v", got, tt.newSandbox)
			}
		})
	}
}

func TestHandlerRequiresToken(t *testing.T) {
	b := testBridge(t, "/w", nil, nil, nil)
	for name, header := range map[string]http.Header{
		"no token":    {},
		"wrong token": {tokenHeader: {"nope"}},
		"browser":     {tokenHeader: {b.token}, "Origin": {"http://evil.test"}},
	} {
		r := httptest.NewRequest(http.MethodGet, "/v1/targets", nil)
		r.Header = header
		w := httptest.NewRecorder()
		b.handler().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", name, w.Code)
		}
	}
}

// client runs client.sh, the script the sandbox gets, against the bridge.
func client(t *testing.T, b *Bridge, stdin string, args ...string) (string, int) {
	t.Helper()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not installed")
	}
	server := httptest.NewServer(b.handler())
	defer server.Close()
	home := t.TempDir()
	conf := filepath.Join(home, ".config", "sbxwrap")
	if err := os.MkdirAll(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "hui.env"), []byte("HUI_URL="+server.URL+"\nHUI_TOKEN="+b.token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", append([]string{"-c", clientScript, "hui"}, args...)...)
	cmd.Env = append(os.Environ(), "HOME="+home, "NO_PROXY=*", "no_proxy=*")
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func TestClientSpawn(t *testing.T) {
	prompt := "-- 一行目 & 'quoted' $HOME\n\n%0a = + \\n"
	tests := []struct {
		name     string
		denied   bool
		err      error
		wantCode int
		wantOut  string
	}{
		{"started", false, nil, 0, "started: ログイン修正"},
		{"refused", true, nil, 3, "refused"},
		{"failed", false, errors.New("hui is not\nrunning"), 1, "hui is not running"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got Spawn
			b := testBridge(t, "/src/api", []string{"/src/web"}, nil, func(_ context.Context, s Spawn) (bool, error) {
				got = s
				return tt.denied, tt.err
			})
			out, code := client(t, b, prompt, "spawn", "--dir", "../web", "--title", "ログイン修正", "--prompt-file", "-")
			if code != tt.wantCode || !strings.Contains(out, tt.wantOut) {
				t.Fatalf("exit %d, output %q; want %d and %q", code, out, tt.wantCode, tt.wantOut)
			}
			want := Spawn{Request: Request{Dir: "/src/web", Agent: "claude", Title: "ログイン修正", Prompt: prompt}}
			if got != want {
				t.Errorf("spawn = %+v, want %+v", got, want)
			}
		})
	}
}

func TestClientReportsRefusedRequest(t *testing.T) {
	b := testBridge(t, "/src/api", nil, nil, func(context.Context, Spawn) (bool, error) {
		t.Error("a request that fails the checks reached hui")
		return false, nil
	})
	out, code := client(t, b, "p", "spawn", "--dir", "/etc", "--title", "t", "--prompt-file", "-")
	if code != 1 || !strings.Contains(out, "not a directory this session") {
		t.Errorf("exit %d, output %q", code, out)
	}
	if out, code := client(t, b, "", "targets"); code != 0 || !strings.HasPrefix(out, "/src/api\t") {
		t.Errorf("targets: exit %d, output %q", code, out)
	}
}

func TestOnePendingRequestAndCloseWithdrawsIt(t *testing.T) {
	started, ended := make(chan struct{}), make(chan struct{})
	b := testBridge(t, "/src/api", []string{"/src/web"}, nil, func(ctx context.Context, _ Spawn) (bool, error) {
		close(started)
		<-ctx.Done()
		close(ended)
		return false, ctx.Err()
	})
	post := func() int {
		r := httptest.NewRequest(http.MethodPost, "/v1/spawn", strings.NewReader("dir=web&agent=claude&title=t&prompt=p"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set(tokenHeader, b.token)
		w := httptest.NewRecorder()
		b.handler().ServeHTTP(w, r)
		return w.Code
	}
	if code := post(); code != http.StatusAccepted {
		t.Fatalf("first request: status %d", code)
	}
	<-started
	if code := post(); code != http.StatusConflict {
		t.Errorf("second request while one is pending: status %d, want 409", code)
	}
	b.Close()
	select {
	case <-ended:
	default:
		t.Error("Close returned before the pending request was withdrawn")
	}
	if code := post(); code != http.StatusConflict {
		t.Errorf("request after Close: status %d, want 409", code)
	}
}

func fakeHuictl(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "huictl"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestRunHuictl(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("OUT", out)
	fakeHuictl(t, `printf '%s\n' "$@" > "$OUT"; cat >> "$OUT"`)
	spawn := Spawn{Request{Dir: "/src/web", Agent: "claude", Title: "t", Worktree: "x", Prompt: "do it"}, true}
	if denied, err := runHuictl(t.Context(), spawn); denied || err != nil {
		t.Fatalf("runHuictl() = %v, %v", denied, err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"spawn", "--dir", "/src/web", "--agent", "claude", "--title", "t", "--worktree", "x", "--new-sandbox", "do it"}
	if !slices.Equal(strings.Split(string(got), "\n"), want) {
		t.Errorf("huictl got %q, want %q", got, want)
	}

	fakeHuictl(t, "exit 3")
	if denied, err := runHuictl(t.Context(), spawn); !denied || err != nil {
		t.Errorf("exit 3: runHuictl() = %v, %v, want denied", denied, err)
	}
	fakeHuictl(t, "echo 'huictl: hui is not connected' >&2; exit 1")
	if denied, err := runHuictl(t.Context(), spawn); denied || err == nil || err.Error() != "huictl: hui is not connected" {
		t.Errorf("exit 1: runHuictl() = %v, %v", denied, err)
	}
	fakeHuictl(t, "exec sleep 30")
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if denied, err := runHuictl(ctx, spawn); denied || err == nil {
		t.Errorf("cancelled: runHuictl() = %v, %v, want an error", denied, err)
	}
}

func TestSeedScriptIsValidShell(t *testing.T) {
	b := testBridge(t, "/w", nil, nil, nil)
	home := t.TempDir()
	cmd := exec.Command("bash", "-c", b.seedScript(52591))
	cmd.Env = append(os.Environ(), "HOME="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(home, ".local", "bin", "hui"))
	if err != nil || string(got) != clientScript {
		t.Errorf("the client was not written as it is: %v", err)
	}
	conf, err := os.ReadFile(filepath.Join(home, ".config", "sbxwrap", "hui.env"))
	if err != nil || !strings.Contains(string(conf), b.token) {
		t.Errorf("hui.env = %q, %v", conf, err)
	}
}
