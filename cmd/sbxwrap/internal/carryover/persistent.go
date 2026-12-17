package carryover

import (
	"fmt"
	"os"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// persistentPath is the env file every shell in a sandbox sources. It lives
// on the root filesystem, outside the home tarball, and a new sandbox starts
// with it empty.
const persistentPath = "/etc/sandbox-persistent.sh"

// persistentScript prints the env file, or nothing when there is none.
const persistentScript = "test -f " + persistentPath + " || exit 0; cat " + persistentPath

// appendPersistentScript appends stdin to the env file at path. Appending
// rather than replacing keeps whatever the new sandbox has already written
// there, and needs no write access to /etc, which root owns. A missing
// trailing newline would glue the first carried line onto the last one.
func appendPersistentScript(path string) string {
	q := sbx.ShellQuote(path)
	return fmt.Sprintf("set -e\nif [ -s %[1]s ] && [ -n \"$(tail -c 1 %[1]s)\" ]; then echo >> %[1]s; fi\ncat >> %[1]s\n", q)
}

// RestorePersistent appends the saved env file to the new sandbox's.
func RestorePersistent(sandbox, savedPath string) error {
	f, err := os.Open(savedPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return sbx.Stream(f, nil, "exec", "-i", sandbox, "--", "bash", "-c", appendPersistentScript(persistentPath))
}
