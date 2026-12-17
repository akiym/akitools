package launcher

import (
	"fmt"
	"os"
	"strings"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/hostgit"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// gitIdentityConfig is git's XDG global config rather than ~/.gitconfig: sbx
// seeds and rewrites the latter, and since it wins over the XDG file, an
// identity set by hand inside the sandbox (`git config --global`) keeps
// overriding what is synced here.
const gitIdentityConfig = sbx.Home + "/.config/git/config"

// hostGitIdentity returns the user.name and user.email git would commit
// with in dir on the host, "" for one that is not configured. Asking from
// dir rather than --global honours the repository's own config and any
// includeIf the host keys on the directory.
func hostGitIdentity(dir string) (name, email string) {
	get := func(key string) string {
		// dir is mounted into the sandbox, so its .git is the agent's to write.
		out, err := hostgit.Command(nil, "-C", dir, "config", "--get", key).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	return get("user.name"), get("user.email")
}

// gitIdentityScript builds the sandbox-side script writing the identity, or
// "" when there is nothing to write.
func gitIdentityScript(name, email string) string {
	var cmds []string
	set := func(key, value string) {
		if value != "" {
			cmds = append(cmds, "git config --file "+gitIdentityConfig+" "+key+" "+sbx.ShellQuote(value))
		}
	}
	set("user.name", name)
	set("user.email", email)
	if len(cmds) == 0 {
		return ""
	}
	return "mkdir -p " + sbx.Home + "/.config/git && " + strings.Join(cmds, " && ")
}

// syncGitIdentity gives the sandbox the host's commit identity for
// workspace. The sandbox's git config starts without one, so a commit in a
// repository that relies on the host's global config fails there. Like
// updateAgent, a failure is reported but does not block the launch.
func syncGitIdentity(agentName, sandbox, workspace string) {
	script := gitIdentityScript(hostGitIdentity(workspace))
	if script == "" {
		return
	}
	if err := sbx.Exec(sandbox, script); err != nil {
		fmt.Fprintf(os.Stderr, "sbxwrap %s: git identity not synced: %v\n", agentName, err)
	}
}
