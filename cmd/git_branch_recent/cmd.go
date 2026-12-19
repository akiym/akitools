package git_branch_recent

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// Requirements:
// - git
//
// in your .zshrc:
//
//	function fzf-git-branch-activity-checkout () {
//	    local selected_branch_name=( $(git branch-recent |
//	      FZF_DEFAULT_OPTS="--height ${FZF_TMUX_HEIGHT:-40%} $FZF_DEFAULT_OPTS" fzf |
//	      perl -ne 'print $1 if /(\S+)$/')
//	    )
//	    local ret=$?
//	    if [ -n "$selected_branch_name" ]; then
//	        BUFFER="git checkout ${selected_branch_name}"
//	        zle accept-line
//	    fi
//	    zle redisplay
//	    typeset -f zle-line-init >/dev/null && zle zle-line-init
//	    return $ret
//	}
//	zle -N fzf-git-branch-activity-checkout
//	bindkey '^g' fzf-git-branch-activity-checkout

var Cmd = &cobra.Command{
	Use:   "git-branch-recent",
	Short: "",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return run(os.Stdout)
	},
}

const (
	blue   = "\x1b[34m"
	yellow = "\x1b[33m"
	red    = "\x1b[31m"
	cyan   = "\x1b[36m"
	reset  = "\x1b[0m"
)

// The dereferenced fields are only filled for annotated tags, whose own
// author fields are empty because the ref points at a tag object.
const refFormat = "%(authordate:unix)%00%(authorname)%00%(refname)%00%(*authordate:unix)%00%(*authorname)"

func run(w io.Writer) error {
	merged, err := mergedRemoteBranches()
	if err != nil {
		return err
	}
	out, err := git("for-each-ref", "--count=1000", "--sort=-committerdate", "refs/", "--format="+refFormat)
	if err != nil {
		return err
	}

	bw := bufio.NewWriter(w)
	for line := range strings.Lines(out) {
		if s, ok := formatRef(strings.TrimSuffix(line, "\n"), merged, time.Local); ok {
			fmt.Fprintln(bw, s)
		}
	}
	return bw.Flush()
}

func formatRef(line string, merged map[string]bool, loc *time.Location) (string, bool) {
	f := strings.Split(line, "\x00")
	if len(f) != 5 {
		return "", false
	}
	date, author, ref := f[0], f[1], f[2]
	if date == "" {
		date, author = f[3], f[4]
	}
	if ref == "refs/stash" {
		return "", false
	}

	name, color := ref, ""
	switch {
	case strings.HasPrefix(ref, "refs/heads/"):
		name = strings.TrimPrefix(ref, "refs/heads/")
	case strings.HasPrefix(ref, "refs/remotes/"):
		name, color = strings.TrimPrefix(ref, "refs/remotes/"), red
	case strings.HasPrefix(ref, "refs/tags/"):
		name, color = strings.TrimPrefix(ref, "refs/tags/"), cyan
	}
	if merged[name] {
		return "", false
	}

	stamp := strings.Repeat(" ", len("[2006-01-02 15:04]"))
	if sec, err := strconv.ParseInt(date, 10, 64); err == nil {
		stamp = time.Unix(sec, 0).In(loc).Format("[2006-01-02 15:04]")
	}
	if color != "" {
		name = color + name + reset
	}
	return fmt.Sprintf("%s%s%s %s%-16s%s %s", blue, stamp, reset, yellow, author, reset, name), true
}

func mergedRemoteBranches() (map[string]bool, error) {
	out, err := git("branch", "--remotes", "--merged")
	if err != nil {
		return nil, err
	}
	merged := map[string]bool{}
	for line := range strings.Lines(out) {
		name := strings.TrimSpace(line)
		if name == "" || strings.Contains(name, "origin/HEAD -> ") {
			continue
		}
		merged[name] = true
	}
	return merged, nil
}

func git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	return string(out), err
}
