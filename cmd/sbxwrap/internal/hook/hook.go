// Package hook runs the hooks declared in the user's profile: each copies
// files from the profile into the sandbox, then runs a script there.
package hook

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/profile"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

var (
	execIn = sbx.Exec
	stream = sbx.Stream
)

// PreRun returns the launcher pre-run function that runs the hooks applying
// to agent, or none when there are no such hooks. They share one function
// because the launcher runs its pre-run functions concurrently, while hooks
// run in the order written: a later one may depend on an earlier one's files.
func PreRun(p *profile.Profile, agent string) []func(sandbox, workspace string) (bool, error) {
	hooks := p.HooksFor(agent)
	if len(hooks) == 0 {
		return nil
	}
	return []func(sandbox, workspace string) (bool, error){
		func(sandbox, workspace string) (bool, error) {
			var errs []error
			for _, h := range hooks {
				if err := runHook(p, h, agent, sandbox, workspace); err != nil {
					errs = append(errs, fmt.Errorf("hook %s: %w", h.Name, err))
				}
			}
			return false, errors.Join(errs...)
		},
	}
}

// runHook does a whole hook in one `sbx exec`, since each sbx call costs a
// few hundred milliseconds of every launch: the files travel as a tar on
// stdin instead of one `sbx cp` each between a mkdir and a chmod.
func runHook(p *profile.Profile, h profile.Hook, agent, sandbox, workspace string) error {
	if len(h.Copy) == 0 {
		if h.Run == "" {
			return nil
		}
		return execIn(sandbox, runScript(h, agent, sandbox, workspace))
	}
	archive, err := copyArchive(p, h.Copy)
	if err != nil {
		return err
	}
	return stream(archive, nil, "exec", "-i", sandbox, "--", "bash", "-c", hookScript(h, agent, sandbox, workspace))
}

// copyArchive packs the hook's files as a tar laid out relative to the
// sandbox home, carrying each entry's mode.
func copyArchive(p *profile.Profile, copies []profile.Copy) (*bytes.Buffer, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, c := range copies {
		src, err := p.Source(c)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return nil, fmt.Errorf("from %q: %w", c.From, err)
		}
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     path.Clean(filepath.ToSlash(c.To)),
			Mode:     int64(c.FileMode().Perm()),
			Size:     int64(len(data)),
			ModTime:  time.Now(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return &buf, nil
}

// extractScript unpacks the archive on stdin into the home. tar unlinks a
// file it replaces, so a binary some other session is running can be
// updated; --no-same-owner because the entries carry no owner worth keeping.
//
// stdout joins stderr first: only stderr reaches the warning a failure prints.
const extractScript = "exec >&2\ntar -C " + sbx.Home + " --no-same-owner -xpf - || exit\n"

// hookScript extracts the copied files, then runs the hook's script with
// stdin detached from what is left of the archive stream.
func hookScript(h profile.Hook, agent, sandbox, workspace string) string {
	if h.Run == "" {
		return extractScript
	}
	return extractScript + "exec </dev/null\n" + runScript(h, agent, sandbox, workspace)
}

func runScript(h profile.Hook, agent, sandbox, workspace string) string {
	var b strings.Builder
	b.WriteString("export SBXWRAP_AGENT=" + quote(agent) + "\n")
	b.WriteString("export SBXWRAP_SANDBOX=" + quote(sandbox) + "\n")
	b.WriteString("export SBXWRAP_WORKSPACE=" + quote(workspace) + "\n")
	b.WriteString(h.Run)
	return b.String()
}

// quote leaves plain words bare so scripts stay readable, and defers to
// sbx.ShellQuote for anything else.
func quote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:@%+=-") == "" {
		return s
	}
	return sbx.ShellQuote(s)
}
