package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Version struct {
	Name, ID string
	Time     time.Time
}

// History is newest first within each group. An unrecognised manifest
// prevents pruning because it might still reference shared content.
func (s Store) History() ([]Version, error) {
	var result []Version
	base := filepath.Join(s.Dir, "generations")
	groups, err := os.ReadDir(base)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, group := range groups {
		if !group.IsDir() {
			return nil, errors.New("unexpected backup group")
		}
		versions, err := s.groupHistory(group.Name())
		if err != nil {
			return nil, err
		}
		result = append(result, versions...)
	}
	return result, nil
}

func (s Store) groupHistory(name string) ([]Version, error) {
	entries, err := os.ReadDir(filepath.Join(s.Dir, "generations", name))
	if err != nil {
		return nil, err
	}
	var result []Version
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		st, e := entry.Info()
		if !ok || !ValidID(id) || e != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("unexpected backup entry in %q", name)
		}
		result = append(result, Version{name, id, st.ModTime()})
	}
	sort.SliceStable(result, func(i, j int) bool {
		return result[i].Time.After(result[j].Time)
	})
	return result, nil
}

// Stamp the unpublished manifest so even rapid saves or a clock adjustment
// leave a strict ordering. Never change a timestamp through a stored link.
func (s Store) orderManifest(name, temp string) error {
	versions, err := s.groupHistory(name)
	if err != nil || len(versions) == 0 {
		return err
	}
	latest := versions[0].Time
	st, err := os.Stat(temp)
	if err != nil || st.ModTime().After(latest) {
		return err
	}
	next := latest.Add(time.Second)
	if err := os.Chtimes(temp, next, next); err != nil {
		return err
	}
	if st, err = os.Stat(temp); err != nil || !st.ModTime().After(latest) {
		return errors.New("could not record the latest backup")
	}
	return nil
}

func (s Store) Prune(keep int, active map[string]string, apply bool) ([]Version, error) {
	if keep < 1 {
		return nil, errors.New("retain at least one generation")
	}
	versions, err := s.History()
	if err != nil {
		return nil, err
	}
	var remove []Version
	seen := map[string]int{}
	kept := map[string]bool{}
	protected := map[string]bool{}
	obsolete := map[string]Item{}
	for _, version := range versions {
		g, err := s.Load(version.Name, version.ID)
		if err != nil {
			return nil, err
		}
		seen[g.Name]++
		activeVersion := active[g.Name] == version.ID
		if activeVersion {
			protected[g.Name] = true
		}
		retain := activeVersion || seen[g.Name] <= keep
		if retain {
			if err := s.Verify(g); err != nil {
				return nil, err
			}
		} else {
			remove = append(remove, version)
		}
		for _, it := range g.Items {
			if it.Kind == "link" {
				continue
			}
			if retain {
				kept[s.object(it)] = true
			} else {
				obsolete[s.object(it)] = it
			}
		}
	}
	for name := range active {
		if !protected[name] {
			return nil, fmt.Errorf("configured backup missing: %s", name)
		}
	}
	// Validate the whole deletion plan before unlinking even the first manifest.
	// Preview and apply must agree on corrupt or missing objects.
	for obj, it := range obsolete {
		if kept[obj] {
			delete(obsolete, obj)
			continue
		}
		if it.nixBundle() {
			if err := s.verifyNixRoot(it); err != nil {
				return nil, err
			}
		} else {
			if !s.ownedPath(obj) {
				return nil, fmt.Errorf("missing or redirected backup object: %s", it.Path)
			}
			if err := it.Match(obj); err != nil {
				return nil, err
			}
		}
	}
	if !apply {
		return remove, nil
	}
	// Only delete objects proven to belong exclusively to removed generations.
	// Never sweep unknown files, manual backups or unrelated Nix GC roots.
	for _, v := range remove {
		if err := os.Remove(s.manifest(v.Name, v.ID)); err != nil {
			return nil, err
		}
	}
	for obj, it := range obsolete {
		if it.nixBundle() {
			if err := s.checkNixLink(it); err != nil {
				return remove, err
			}
			if err := os.Remove(obj); err != nil {
				return remove, err
			}
			continue
		}
		if !s.ownedPath(obj) {
			return remove, errors.New("unexpected object path during prune")
		}
		if err := os.RemoveAll(obj); err != nil {
			return remove, err
		}
		_ = os.Remove(filepath.Dir(obj))
	}
	return remove, nil
}
