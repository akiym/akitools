// Package sbx wraps the handful of sbx CLI calls the launcher hooks make
// against an existing sandbox.
package sbx

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Home is the agent's home in every sandbox: templates run it as uid 1000
// `agent`, and neither `sbx exec` nor `sbx cp` does an expansion that would
// let us ask.
const Home = "/home/agent"

// Sandbox is one entry of `sbx ls --json`, holding the fields the launcher
// and its hooks read.
type Sandbox struct {
	Name       string   `json:"name"`
	Agent      string   `json:"agent"`
	Status     string   `json:"status"`
	Workspaces []string `json:"workspaces"`
}

// List returns every sandbox sbx knows about, running or not.
func List() ([]Sandbox, error) {
	out, err := Output("ls", "--json")
	if err != nil {
		return nil, err
	}
	return parseList(out)
}

func parseList(out []byte) ([]Sandbox, error) {
	var list []Sandbox
	if err := DecodeJSON(out, &list); err != nil {
		return nil, fmt.Errorf("sbx ls: %w", err)
	}
	return list, nil
}

// DecodeJSON reads the JSON value at the head of sbx's stdout into v and
// ignores whatever follows: the update notice sbx prints after it, even
// under --json, if command does not manage to suppress it.
func DecodeJSON(out []byte, v any) error {
	return json.UnmarshalDecode(jsontext.NewDecoder(bytes.NewReader(out)), v)
}

// command builds an sbx invocation whose output is ours to read. sbx skips
// its daily update check, whose notice lands on stdout, under DOCKER_CI=true;
// otherwise the variable only skips the diagnostics consent prompt, which
// nobody could answer here anyway.
func command(args ...string) *exec.Cmd {
	cmd := exec.Command("sbx", args...)
	cmd.Env = append(os.Environ(), "DOCKER_CI=true")
	return cmd
}

// Exec runs script inside the sandbox and waits for it. This must be
// `sbx exec`: the trailing arguments of `sbx run` belong to the agent, not
// to an arbitrary command. The error leaves the script out — some carry a
// whole CA certificate or relay program.
func Exec(sandbox, script string) error {
	out, err := command("exec", sandbox, "--", "bash", "-c", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("sbx exec %s: %w: %s", sandbox, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Run invokes the sbx CLI, folding its output into the error so a failure
// says what sbx complained about.
func Run(args ...string) error {
	out, err := command(args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("sbx %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Output runs sbx and returns its stdout, which is data and so kept apart
// from the stderr the error carries.
func Output(args ...string) ([]byte, error) {
	var out bytes.Buffer
	if err := Stream(nil, &out, args...); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Stream runs sbx with the given stdin and stdout, either of which may be
// nil. The error names only the sbx subcommand and sandbox: the rest can be
// a whole script.
func Stream(stdin io.Reader, stdout io.Writer, args ...string) error {
	cmd := command(args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		head := args
		if len(head) > 3 {
			head = head[:3]
		}
		return fmt.Errorf("sbx %s: %w: %s", strings.Join(head, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// ShellQuote wraps s for the sandbox's bash. Paths are the user's own
// directory names, where a space is ordinary and a quote is not impossible.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
