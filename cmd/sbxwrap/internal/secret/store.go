package secret

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/atomicfs"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/xdg"
)

// store maps a sandbox name to the Source of each secret registered on it.
type store map[string]map[string]Source

func loadStore() (store, string, error) {
	path, err := xdg.ConfigDir("sbxwrap", "secrets.json")
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return store{}, path, nil
	}
	if err != nil {
		return nil, "", err
	}
	s := store{}
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, "", fmt.Errorf("%s: %w", path, err)
	}
	return s, path, nil
}

// update rewrites the store through fn. The write goes through a temp file
// and rename so a crash cannot leave it truncated.
func update(fn func(store)) error {
	s, path, err := loadStore()
	if err != nil {
		return err
	}
	fn(s)
	data, err := json.Marshal(s, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	return atomicfs.WriteFile(path, append(data, '\n'), 0o600)
}

func saveSource(sandbox, name string, src Source) error {
	return update(func(s store) {
		if s[sandbox] == nil {
			s[sandbox] = map[string]Source{}
		}
		s[sandbox][name] = src
	})
}

func deleteSource(sandbox, name string) error {
	return update(func(s store) {
		delete(s[sandbox], name)
		if len(s[sandbox]) == 0 {
			delete(s, sandbox)
		}
	})
}

func storedSources(sandbox string) (map[string]Source, error) {
	s, _, err := loadStore()
	if err != nil {
		return nil, err
	}
	return s[sandbox], nil
}
