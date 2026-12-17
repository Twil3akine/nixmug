package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"nixmug/internal/userdir"
)

const projectConfig = "nixmug.toml"
const projectLock = "nixmug.lock"
const projectTemplate = "[packages]\n\n[aliases]\n\n[env]\n"

// Only the requests and exact current outputs are shared. A path has its
// own private roots, links, lock for writers and rollback history.
type project struct {
	dir                  string
	configData, lockData []byte
	locked               lockState
	staged               *lockState
}

func projectPaths(dir string) (userPaths, error) {
	paths, err := pathsForUser()
	if err != nil {
		return paths, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return paths, err
	}
	root, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return paths, err
	}
	if dir == "" || root == "/" || !safeInventoryText(root) || userdir.Within(paths.StateDir, root) ||
		userdir.Within(paths.BinDir, root) || strings.Contains(paths.Home, ":") {
		return paths, errors.New("choose a project directory outside NixMug's private files")
	}
	if err := userdir.VerifyDirectory(root, false); err != nil {
		return paths, err
	}
	paths.project = &project{dir: root}
	paths.StateDir = filepath.Join(paths.StateDir, "projects", digestBytes([]byte(root)))
	paths.LockFile = filepath.Join(paths.StateDir, projectLock)
	paths.LockPath = filepath.Join(paths.StateDir, "lock")
	paths.BinDir = filepath.Join(paths.StateDir, "bin")
	// Shell hooks and read-only commands do not call lockUser. Check every
	// existing parent of the private files even when no directory is created.
	for current := paths.BinDir; current != paths.Home; current = filepath.Dir(current) {
		if err := userdir.VerifyDirectory(current, current == paths.StateDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return paths, err
		}
	}
	return paths, nil
}

func (p *project) read(name string) ([]byte, error) {
	path := filepath.Join(p.dir, name)
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || userdir.VerifyFileOwner(st, path) != nil {
		return nil, fmt.Errorf("unsafe project file %s", path)
	}
	limit := int64(16 << 20)
	if name == projectConfig {
		limit = maxConfigSize
	}
	return readTransferFile(p.dir, name, limit)
}

func (p *project) load() (*userConfig, error) {
	var err error
	if p.configData, err = p.read(projectConfig); err != nil {
		return nil, err
	}
	if p.lockData, err = p.read(projectLock); err != nil {
		return nil, err
	}
	if p.lockData != nil {
		if p.configData == nil {
			return nil, errors.New("found nixmug.lock without nixmug.toml. Restore the project file first")
		}
		if err := decodeTransfer(p.lockData, &p.locked); err != nil {
			return nil, fmt.Errorf("invalid project lock: %w", err)
		}
		if err := validateState(p.locked); err != nil {
			return nil, err
		}
		if p.locked.Version != lockVersion || p.locked.Packages == nil {
			return nil, errors.New("unsupported project lock")
		}
		for name, r := range p.locked.Packages {
			if r.Source != "" || r.Migration != nil || r.Previous != nil || !storePathPattern.MatchString(r.Output) ||
				r.Root != name+"-"+r.Revision || len(r.Commands) == 0 {
				return nil, fmt.Errorf("invalid project record for %s", name)
			}
		}
	}
	data := p.configData
	if data == nil {
		data = []byte(projectTemplate)
	} else if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("empty nixmug.toml. Use [packages] for an empty project")
	}
	return parseScopedConfig(data, true)
}

func (p *project) replace(name string, before, after []byte) error {
	read := func() ([]byte, error) { return p.read(name) }
	path := filepath.Join(p.dir, name)
	if after == nil {
		return removeNewFile(path, before)
	}
	if bytes.Equal(before, after) && before != nil {
		data, err := read()
		if err != nil || data == nil || !bytes.Equal(before, data) {
			return fmt.Errorf("%s changed during the operation", name)
		}
		return nil
	}
	return writeCheckedFile(path, before, after, read)
}

func (p *project) save(paths userPaths, state lockState, next *userConfig) error {
	paths.project = nil
	if next == nil || len(next.raw) > maxConfigSize {
		return errors.New("invalid project configuration")
	}
	shared, _, err := portableState(state)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(shared, "", "  ")
	if err != nil || len(data) >= 16<<20 {
		return errors.New("cannot encode project lock")
	}
	data = append(data, '\n')
	if reflect.DeepEqual(p.locked, shared) {
		data = p.lockData
	}
	if err := p.replace(projectConfig, p.configData, next.raw); err != nil {
		return err
	}
	if err := p.replace(projectLock, p.lockData, data); err != nil {
		if !bytes.Equal(p.configData, next.raw) {
			err = errors.Join(err, p.replace(projectConfig, next.raw, p.configData))
		}
		return err
	}
	if err := saveState(paths, state); err != nil {
		if !bytes.Equal(p.lockData, data) {
			err = errors.Join(err, p.replace(projectLock, data, p.lockData))
		}
		if !bytes.Equal(p.configData, next.raw) {
			err = errors.Join(err, p.replace(projectConfig, next.raw, p.configData))
		}
		return err
	}
	p.configData, p.lockData, p.locked = next.raw, data, shared
	*paths.config = *next
	return nil
}
