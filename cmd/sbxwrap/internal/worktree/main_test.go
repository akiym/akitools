package worktree

import (
	"os"
	"testing"
)

// The developer's own git config must not reach the tests: commit.gpgsign,
// for one, makes every commit wait on a signing agent. Set for the whole
// process because the code under test spawns git too.
func TestMain(m *testing.M) {
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	os.Exit(m.Run())
}
