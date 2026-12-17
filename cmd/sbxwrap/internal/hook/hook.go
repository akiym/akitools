// Package hook runs the hooks declared in the user's profile: each copies
// files from the profile into the sandbox, then runs a script there.
package hook

import (
	"fmt"
	"path"
	"strings"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/profile"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

var (
	execIn = sbx.Exec
	run    = sbx.Run
)

// PreRun returns one launcher pre-run function per hook that applies to agent.
func PreRun(p *profile.Profile, agent string) []func(sandbox, workspace string) (bool, error) {
	var fns []func(sandbox, workspace string) (bool, error)
	for _, h := range p.HooksFor(agent) {
		fns = append(fns, func(sandbox, workspace string) (bool, error) {
			// Hooks never background: later hooks may depend on their files.
			if err := runHook(p, h, agent, sandbox, workspace); err != nil {
				return false, fmt.Errorf("hook %s: %w", h.Name, err)
			}
			return false, nil
		})
	}
	return fns
}

func runHook(p *profile.Profile, h profile.Hook, agent, sandbox, workspace string) error {
	for _, c := range h.Copy {
		src, err := p.Source(c)
		if err != nil {
			return err
		}
		if err := execIn(sandbox, prepareScript(c)); err != nil {
			return err
		}
		if err := run("cp", src, sandbox+":"+sandboxPath(c)); err != nil {
			return err
		}
		if err := execIn(sandbox, finishScript(c)); err != nil {
			return err
		}
	}
	if h.Run == "" {
		return nil
	}
	return execIn(sandbox, runScript(h, agent, sandbox, workspace))
}

func sandboxPath(c profile.Copy) string {
	return path.Join(sbx.Home, c.To)
}

func prepareScript(c profile.Copy) string {
	return "mkdir -p " + quote(path.Dir(sandboxPath(c)))
}

func finishScript(c profile.Copy) string {
	return fmt.Sprintf("chmod %04o %s", uint32(c.FileMode().Perm()), quote(sandboxPath(c)))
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
