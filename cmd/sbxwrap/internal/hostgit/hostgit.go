// Package hostgit runs git on the host against a repository a sandbox mounts
// read-write. Everything under its .git — hooks and config included — is the
// agent's to write, and git runs what they name, so every host-side git call
// on such a repository goes through here.
package hostgit

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// inert switches off what a repository's own config and hooks directory can
// make git run.
var inert = [][2]string{
	{"core.hooksPath", os.DevNull},
	{"core.fsmonitor", "false"},
}

// Command builds a git invocation with inert applied; extra are further
// config overrides, each a key and its value.
func Command(extra [][2]string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Env = configEnv(append(slices.Clone(inert), extra...))
	return cmd
}

// configEnv returns the environment carrying overrides as command-scope
// config, which outranks every config file. They go through GIT_CONFIG_*
// rather than -c because a filter's name is free text, and -c splits its
// argument at the first '='. Entries the caller's environment already holds
// are kept, ahead of ours.
func configEnv(overrides [][2]string) []string {
	n, err := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	if err != nil || n < 0 {
		n = 0
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_CONFIG_COUNT=")
	})
	for i, kv := range overrides {
		env = append(env,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n+i, kv[0]),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n+i, kv[1]))
	}
	return append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", n+len(overrides)))
}
