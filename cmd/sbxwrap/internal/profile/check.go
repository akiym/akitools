package profile

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/assets"
)

// Check returns every problem found in p that needs the filesystem to see,
// or nil. validate inspects one kit by name (in production `sbx kit validate`
// on the materialised kit). Kits named in coreKits are built in: the launcher appends
// the profile's kits after them, so listing one in an agent's kits would pass
// it to sbx twice.
func Check(p *Profile, coreKits []string, validate func(kit string) error) []error {
	if !p.Present() {
		return nil
	}
	var errs []error

	// First agent to reference a kit, for the error message.
	referrer := map[string]string{}
	agents := make([]string, 0, len(p.Agents))
	for name := range p.Agents {
		agents = append(agents, name)
	}
	sort.Strings(agents)
	for _, name := range agents {
		for _, k := range p.Agents[name].Kits {
			if _, ok := referrer[k]; !ok {
				referrer[k] = name
			}
		}
	}
	kits := make([]string, 0, len(referrer))
	for k := range referrer {
		kits = append(kits, k)
	}
	sort.Strings(kits)

	if entries, err := os.ReadDir(p.KitsDir()); err == nil {
		for _, e := range entries {
			if e.IsDir() && slices.Contains(coreKits, e.Name()) {
				errs = append(errs, fmt.Errorf("kit %q collides with the embedded kit of the same name", e.Name()))
			}
		}
	}

	for _, k := range kits {
		if slices.Contains(coreKits, k) {
			errs = append(errs, fmt.Errorf("agents.%s: kit %q is built in; remove it from kits", referrer[k], k))
			continue
		}
		dir := filepath.Join(p.KitsDir(), k)
		spec := filepath.Join(dir, "spec.yaml")
		if _, err := os.Stat(spec); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Errorf("agents.%s: kit %q not found (want %s)", referrer[k], k, spec))
			} else {
				errs = append(errs, fmt.Errorf("kit %q: %w", k, err))
			}
			continue
		}
		if err := checkPlaceholder(k, dir, spec); err != nil {
			errs = append(errs, err)
		}
		if err := validate(k); err != nil {
			errs = append(errs, fmt.Errorf("kit %q: %w", k, err))
		}
	}

	for _, t := range p.Templates {
		if _, err := p.Build(t); err != nil {
			errs = append(errs, err)
		}
	}

	for _, h := range p.Hooks {
		for _, c := range h.Copy {
			if _, err := p.Source(c); err != nil {
				errs = append(errs, fmt.Errorf("hook %q: %w", h.Name, err))
			}
		}
	}
	return errs
}

func checkPlaceholder(kit, dir, spec string) error {
	hasFiles := false
	_ = filepath.WalkDir(filepath.Join(dir, "files", "home"), func(_ string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			hasFiles = true
		}
		return nil
	})
	if !hasFiles {
		return nil
	}
	data, err := os.ReadFile(spec)
	if err != nil {
		return fmt.Errorf("kit %q: %w", kit, err)
	}
	if n := bytes.Count(data, []byte(assets.FilesPlaceholder)); n != 1 {
		return fmt.Errorf("kit %q ships files/home, so its spec.yaml needs exactly one %q line, found %d", kit, bytes.TrimSpace([]byte(assets.FilesPlaceholder)), n)
	}
	return nil
}
