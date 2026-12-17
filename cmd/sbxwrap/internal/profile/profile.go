// Package profile loads the user's private sbxwrap profile: a directory
// holding sbxwrap.toml plus the kits, Dockerfiles and files it refers to.
package profile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/xdg"
)

const configName = "sbxwrap.toml"

var AgentNames = []string{"claude", "codex", "opencode"}

type Profile struct {
	// Dir is the symlink-resolved profile directory, or "" when there is no profile.
	Dir string `toml:"-"`
	// Notice, set alongside an empty Dir, says why a profile that was asked
	// for is not there: an explicit $SBXWRAP_PROFILE that does not exist or a
	// dangling profile symlink. Callers print it and carry on.
	Notice    string           `toml:"-"`
	Agents    map[string]Agent `toml:"agents"`
	Templates []Template       `toml:"templates"`
	Hooks     []Hook           `toml:"hooks"`
}

type Agent struct {
	Template string   `toml:"template"`
	Skills   string   `toml:"skills"`
	Kits     []string `toml:"kits"`
	// RemoteControlSuspend names the managed settings drop-ins that stand
	// in the way of the agent's Remote Control, by file name. The launcher
	// sets them aside for a launch that asks for Remote Control and puts
	// them back for one that does not.
	RemoteControlSuspend []string `toml:"remote_control_suspend"`
}

// A drop-in name ends up in a shell script run as root inside the sandbox.
var dropInName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.json$`)

type Template struct {
	Name       string   `toml:"name"`
	Target     string   `toml:"target"`
	Dockerfile string   `toml:"dockerfile"`
	Context    string   `toml:"context"`
	BuildArgs  []string `toml:"build_args"`
	Secrets    []string `toml:"secrets"`
}

type Hook struct {
	Name   string   `toml:"name"`
	Agents []string `toml:"agents"`
	Copy   []Copy   `toml:"copy"`
	Run    string   `toml:"run"`
}

type Copy struct {
	From string `toml:"from"`
	To   string `toml:"to"`
	Mode string `toml:"mode"`
}

// Dir resolves where the profile lives without checking that it exists.
func Dir() (string, error) {
	if d := os.Getenv("SBXWRAP_PROFILE"); d != "" {
		return d, nil
	}
	return xdg.ConfigDir("sbxwrap", "profile")
}

func Load() (*Profile, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		_, lerr := os.Lstat(dir)
		if os.Getenv("SBXWRAP_PROFILE") != "" || lerr == nil {
			return &Profile{Notice: fmt.Sprintf("profile %s does not exist; continuing without a profile", dir)}, nil
		}
		return &Profile{}, nil
	}
	return LoadDir(dir)
}

// LoadDir returns an empty Profile when dir does not exist, but fails when
// dir exists and its sbxwrap.toml is missing or invalid.
func LoadDir(dir string) (*Profile, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return &Profile{}, nil
	}
	if err != nil {
		return nil, err
	}
	path := filepath.Join(resolved, configName)
	p := &Profile{}
	md, err := toml.DecodeFile(path, p)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("%s: unknown keys: %s", path, strings.Join(keys, ", "))
	}
	p.Dir = resolved
	if err := p.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

func (p *Profile) validate() error {
	for name, a := range p.Agents {
		if !slices.Contains(AgentNames, name) {
			return fmt.Errorf("agents.%s: unknown agent (want one of %v)", name, AgentNames)
		}
		switch a.Skills {
		case "", "off", "readonly", "readwrite":
		default:
			return fmt.Errorf("agents.%s: skills must be off, readonly or readwrite, got %q", name, a.Skills)
		}
		for _, k := range a.Kits {
			if k == "" || k == "." || k == ".." || strings.Contains(k, "/") {
				return fmt.Errorf("agents.%s: kit %q must be a plain directory name", name, k)
			}
		}
		for _, f := range a.RemoteControlSuspend {
			if !dropInName.MatchString(f) {
				return fmt.Errorf("agents.%s: remote_control_suspend %q must be a plain .json file name", name, f)
			}
		}
	}
	for i := range p.Templates {
		t := &p.Templates[i]
		if t.Name == "" || t.Target == "" {
			return fmt.Errorf("templates[%d]: name and target are required", i)
		}
		if t.Dockerfile == "" {
			t.Dockerfile = "docker/Dockerfile"
		}
		if t.Context == "" {
			t.Context = "docker"
		}
		for what, rel := range map[string]string{"dockerfile": t.Dockerfile, "context": t.Context} {
			if !filepath.IsLocal(rel) {
				return fmt.Errorf("templates[%d] %q: %s %q must be a path inside the profile", i, t.Name, what, rel)
			}
		}
		for _, s := range t.Secrets {
			if _, _, err := secretSource(s); err != nil {
				return fmt.Errorf("templates[%d] %q: %w", i, t.Name, err)
			}
		}
	}
	for i, h := range p.Hooks {
		if h.Name == "" {
			return fmt.Errorf("hooks[%d]: name is required", i)
		}
		for _, a := range h.Agents {
			if !slices.Contains(AgentNames, a) {
				return fmt.Errorf("hooks[%d] %q: unknown agent %q (want one of %v)", i, h.Name, a, AgentNames)
			}
		}
		for j, c := range h.Copy {
			if err := c.validate(); err != nil {
				return fmt.Errorf("hooks[%d] %q: copy[%d]: %w", i, h.Name, j, err)
			}
		}
	}
	return nil
}

func (c Copy) validate() error {
	if c.From == "" || c.To == "" {
		return errors.New("from and to are required")
	}
	if filepath.IsAbs(c.From) || strings.HasPrefix(c.From, "/") {
		return fmt.Errorf("from %q must be relative to the profile", c.From)
	}
	if filepath.IsAbs(c.To) || strings.HasPrefix(c.To, "/") {
		return fmt.Errorf("to %q must be relative to the home directory", c.To)
	}
	if slices.Contains(strings.Split(filepath.ToSlash(c.To), "/"), "..") {
		return fmt.Errorf("to %q must stay inside the home directory", c.To)
	}
	if c.Mode != "" {
		if _, err := strconv.ParseUint(c.Mode, 8, 32); err != nil {
			return fmt.Errorf("mode %q must be octal such as 0644", c.Mode)
		}
	}
	return nil
}

func (p *Profile) Present() bool { return p.Dir != "" }

func (p *Profile) KitsDir() string {
	if !p.Present() {
		return ""
	}
	return filepath.Join(p.Dir, "kits")
}

// HooksFor returns the hooks that apply to agent, in declaration order.
// A hook without agents applies to every agent.
func (p *Profile) HooksFor(agent string) []Hook {
	var out []Hook
	for _, h := range p.Hooks {
		if len(h.Agents) == 0 || slices.Contains(h.Agents, agent) {
			out = append(out, h)
		}
	}
	return out
}

// Source resolves c.From to a real path and refuses anything that ends up
// outside the profile, including through symlinks, or that is not a regular
// file.
func (p *Profile) Source(c Copy) (string, error) {
	// sbx cp would copy a directory recursively, following whatever symlinks
	// it holds past the check in resolve.
	resolved, err := p.resolve(c.From, false)
	if err != nil {
		return "", fmt.Errorf("from %w", err)
	}
	return resolved, nil
}

// resolve returns the real path of rel, a path relative to the profile, and
// refuses one that ends up outside the profile, including through symlinks.
// A profile can sit where an agent writes, and what is resolved here is read
// on the host. It must be a directory when dir is set and a regular file
// otherwise; only a directory may be the profile itself.
func (p *Profile) resolve(rel string, dir bool) (string, error) {
	if !p.Present() {
		return "", errors.New("no profile")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("%q must be relative to the profile", rel)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(p.Dir, rel))
	if err != nil {
		return "", fmt.Errorf("%q: %w", rel, err)
	}
	if (!dir || resolved != p.Dir) && !strings.HasPrefix(resolved, p.Dir+string(filepath.Separator)) {
		return "", fmt.Errorf("%q resolves outside the profile (%s)", rel, resolved)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("%q: %w", rel, err)
	}
	switch {
	case dir && !info.IsDir():
		return "", fmt.Errorf("%q must be a directory", rel)
	case !dir && !info.Mode().IsRegular():
		return "", fmt.Errorf("%q must be a regular file", rel)
	}
	return resolved, nil
}

// Build is what `docker build` is given for a Template: its paths resolved
// to real ones inside the profile.
type Build struct {
	Dockerfile string
	Context    string
	Secrets    []string
}

// Build resolves t's Dockerfile, build context and file secrets, refusing
// any that leaves the profile.
func (p *Profile) Build(t Template) (Build, error) {
	dockerfile, context := t.Dockerfile, t.Context
	if dockerfile == "" {
		dockerfile = "docker/Dockerfile"
	}
	if context == "" {
		context = "docker"
	}
	var b Build
	var err error
	if b.Dockerfile, err = p.resolve(dockerfile, false); err != nil {
		return Build{}, fmt.Errorf("template %q: dockerfile %w", t.Name, err)
	}
	if b.Context, err = p.resolve(context, true); err != nil {
		return Build{}, fmt.Errorf("template %q: context %w", t.Name, err)
	}
	for _, s := range t.Secrets {
		field, file, err := secretSource(s)
		if err != nil {
			return Build{}, fmt.Errorf("template %q: %w", t.Name, err)
		}
		if file != "" {
			resolved, err := p.resolve(file, false)
			if err != nil {
				return Build{}, fmt.Errorf("template %q: secret %q: src %w", t.Name, s, err)
			}
			fields := strings.Split(s, ",")
			fields[field] = "src=" + resolved
			s = strings.Join(fields, ",")
		}
		b.Secrets = append(b.Secrets, s)
	}
	return b, nil
}

// secretSource finds where a `docker build --secret` value reads from: file
// is the path of a file source and field its index among the comma-separated
// fields, or file is "" for an environment variable. A value naming neither
// is refused: docker would then look for a file or a variable called after
// the id, in whatever directory sbxwrap was run from.
func secretSource(secret string) (field int, file string, err error) {
	env := false
	for i, f := range strings.Split(secret, ",") {
		key, value, _ := strings.Cut(f, "=")
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "src", "source":
			field, file = i, strings.TrimSpace(value)
		case "env":
			env = strings.TrimSpace(value) != ""
		}
	}
	switch {
	case file != "" && !filepath.IsLocal(file):
		return 0, "", fmt.Errorf("secret %q: src must be a path inside the profile", secret)
	case file == "" && !env:
		return 0, "", fmt.Errorf("secret %q must name its source: env=<VAR>, or src=<file in the profile>", secret)
	}
	return field, file, nil
}

// FileMode never fails for a Copy that LoadDir accepted.
func (c Copy) FileMode() fs.FileMode {
	if c.Mode == "" {
		return 0o644
	}
	n, _ := strconv.ParseUint(c.Mode, 8, 32)
	return fs.FileMode(n)
}
