// Package secret registers sbx service secrets on one sandbox as a source
// sbx resolves on the host — a command or a 1Password reference — so the
// value itself never passes through sbxwrap. What was registered is kept
// in a small store, because sbx does not list a service secret's source
// and `sbx rm` drops it with the sandbox.
package secret

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// commandRefresh is how long sbx caches what a default command returns.
// ghtkn is asked for a token with at least that long left, so a cached
// token cannot expire before sbx asks again.
const commandRefresh = "10m"

// DefaultRefRefresh resolves a 1Password reference on every use, so op
// asks each time the sandbox reaches the service.
const DefaultRefRefresh = "on-demand"

// Spec is one secret `sbxwrap secret <Name>` can register.
type Spec struct {
	Name    string
	Service string
	// Command builds the shell command line sbx runs for the value when no
	// --ref is given.
	Command func() (string, error)
}

// Specs lists every secret sbxwrap knows how to register.
var Specs = []Spec{{Name: "github", Service: "github", Command: ghtknCommand}}

// Source is how a secret was registered; an empty Ref means the Spec's
// Command. The store keeps it, so it never holds a secret value.
type Source struct {
	Ref     string `json:"ref,omitempty"`
	Refresh string `json:"refresh,omitempty"`
}

// Entry is a secret registered on a sandbox, as a recreate carries it over.
type Entry struct {
	Spec   Spec
	Source Source
}

// Hint is the sbxwrap command line that registers e again.
func (e Entry) Hint() string {
	hint := "sbxwrap secret " + e.Spec.Name
	if e.Source.Ref == "" {
		return hint
	}
	ref := e.Source.Ref
	if strings.ContainsFunc(ref, func(r rune) bool {
		plain := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./:@%+=,-", r)
		return !plain
	}) {
		ref = sbx.ShellQuote(ref)
	}
	hint += " --ref " + ref
	if e.Source.Refresh != "" && e.Source.Refresh != DefaultRefRefresh {
		hint += " --refresh " + e.Source.Refresh
	}
	return hint
}

// Lookup returns the Spec registered under name.
func Lookup(name string) (Spec, bool) {
	for _, spec := range Specs {
		if spec.Name == name {
			return spec, true
		}
	}
	return Spec{}, false
}

// Names lists the names Lookup accepts, for usage messages.
func Names() []string {
	names := make([]string, 0, len(Specs))
	for _, spec := range Specs {
		names = append(names, spec.Name)
	}
	return names
}

func ghtknCommand() (string, error) {
	path, err := exec.LookPath("ghtkn")
	if err != nil {
		return "", errors.New("ghtkn not found on PATH; install it with `brew install suzuki-shunsuke/ghtkn/ghtkn --cask`")
	}
	return sbx.ShellQuote(path) + " get -m " + commandRefresh, nil
}

func setArgs(sandbox string, spec Spec, src Source, verify bool) ([]string, error) {
	// -f: without a terminal on stdin sbx refuses to replace an existing
	// secret rather than asking.
	args := []string{"secret", "set", spec.Service, "--sandbox", sandbox, "-f"}
	if !verify {
		args = append(args, "--no-verify")
	}
	// --refresh is always spelled out: on sbx v0.49.2 the daemon never
	// resolves a source left on the default cache period.
	if src.Ref != "" {
		refresh := src.Refresh
		if refresh == "" {
			refresh = DefaultRefRefresh
		}
		return append(args, "--ref", src.Ref, "--refresh", refresh), nil
	}
	command, err := spec.Command()
	if err != nil {
		return nil, err
	}
	return append(args, "--refresh", commandRefresh, "--command", command), nil
}

func set(sandbox string, spec Spec, src Source, verify bool) error {
	args, err := setArgs(sandbox, spec, src, verify)
	if err != nil {
		return err
	}
	return sbx.Run(args...)
}

// Register stores src as sandbox's secret for spec, replacing any earlier
// one, once sbx has resolved it to check it works.
func Register(sandbox string, spec Spec, src Source) error {
	args, err := setArgs(sandbox, spec, src, true)
	if err != nil {
		return err
	}
	if err := sbx.Run(args...); err != nil {
		if src.Ref == "" {
			return fmt.Errorf("%w\nrun \"ghtkn auth\" if the token is missing or expired", err)
		}
		return err
	}
	if err := saveSource(sandbox, spec.Name, src); err != nil {
		return fmt.Errorf("registered %s on %s, but recording it for --recreate failed: %w", spec.Name, sandbox, err)
	}
	return nil
}

// Unregister removes spec's secret from sandbox.
func Unregister(sandbox string, spec Spec) error {
	if err := sbx.Run("secret", "rm", spec.Service, "--sandbox", sandbox, "-f"); err != nil {
		return err
	}
	if err := deleteSource(sandbox, spec.Name); err != nil {
		return fmt.Errorf("removed %s from %s, but updating the record failed: %w", spec.Name, sandbox, err)
	}
	return nil
}

// Registered returns the Specs whose service has a secret scoped to
// sandbox. A global secret does not count: it is not lost with the sandbox.
func Registered(sandbox string) ([]Spec, error) {
	out, err := sbx.Output("secret", "ls", "--sandbox", sandbox, "--json")
	if err != nil {
		return nil, err
	}
	return parseRegistered(out, sandbox)
}

func parseRegistered(out []byte, sandbox string) ([]Spec, error) {
	var list struct {
		Secrets []struct {
			Scope string `json:"scope"`
			Type  string `json:"type"`
			Name  string `json:"name"`
		} `json:"secrets"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("sbx secret ls: %w", err)
	}
	var specs []Spec
	for _, spec := range Specs {
		for _, s := range list.Secrets {
			if s.Scope == sandbox && s.Type == "service" && s.Name == spec.Service {
				specs = append(specs, spec)
				break
			}
		}
	}
	return specs, nil
}

// Carried returns what a recreate should register again on sandbox's
// replacement: what sbxwrap registered there and sbx still holds. A
// secret removed with sbx directly stays removed. unrecorded lists what sbx
// holds without a record (set by an older sbxwrap or by `sbx secret set`),
// which cannot be carried over.
func Carried(sandbox string) (entries []Entry, unrecorded []Spec, err error) {
	registered, err := Registered(sandbox)
	if err != nil {
		return nil, nil, err
	}
	sources, err := storedSources(sandbox)
	if err != nil {
		return nil, nil, err
	}
	for _, spec := range registered {
		if src, ok := sources[spec.Name]; ok {
			entries = append(entries, Entry{Spec: spec, Source: src})
		} else {
			unrecorded = append(unrecorded, spec)
		}
	}
	return entries, unrecorded, nil
}

// Restore registers e, carried from oldSandbox, on its replacement sandbox
// and moves the stored record along. It skips the verification, so a
// 1Password reference asks only when the sandbox actually uses it.
func Restore(oldSandbox, sandbox string, e Entry) error {
	if err := set(sandbox, e.Spec, e.Source, false); err != nil {
		return err
	}
	if err := saveSource(sandbox, e.Spec.Name, e.Source); err != nil {
		return err
	}
	if oldSandbox == sandbox {
		return nil
	}
	return deleteSource(oldSandbox, e.Spec.Name)
}

// Stored returns the secrets recorded for sandbox, whether or not sbx still
// holds them: after a failed recreate the sandbox, and its secrets with it,
// are gone, and the record is all that says what to register again.
func Stored(sandbox string) ([]Entry, error) {
	sources, err := storedSources(sandbox)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		if spec, ok := Lookup(name); ok {
			entries = append(entries, Entry{Spec: spec, Source: sources[name]})
		}
	}
	return entries, nil
}
