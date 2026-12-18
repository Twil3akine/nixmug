// Package backup keeps private, content-addressed recovery files outside the
// public Nix store. Callers serialize changes with the NixMug user lock.
package backup

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"nixmug/internal/macapp"
	"nixmug/internal/macos"
	"nixmug/internal/userdir"
)

type Store struct{ Home, Dir string }

type Item struct {
	Path   string      `json:"path"`
	Kind   string      `json:"kind"`
	Hash   string      `json:"hash,omitempty"`
	Target string      `json:"target,omitempty"`
	Mode   os.FileMode `json:"mode,omitempty"`
}

type Input struct {
	Item
	Source string
}

type Generation struct {
	Name  string `json:"name"`
	Items []Item `json:"items"`
}

var hashPattern = regexp.MustCompile("^[a-f0-9]{64}$")
var bundlePattern = regexp.MustCompile("^[a-f0-9]{64}-[a-f0-9]{40}$")

func ValidID(id string) bool { return hashPattern.MatchString(id) }

func (it Item) validate() error {
	if !fs.ValidPath(it.Path) || it.Path == "." || strings.ContainsAny(it.Path, "\r\n\x00") {
		return errors.New("invalid recovery path")
	}
	switch it.Kind {
	case "link":
		if it.Hash == "" && filepath.IsAbs(it.Target) && filepath.Clean(it.Target) == it.Target && strings.HasPrefix(it.Target, "/Applications/") && strings.Contains(it.Target, ".app/Contents/") && !strings.ContainsAny(it.Target, "\x00\r\n") {
			return nil
		}
	case "file":
		if ValidID(it.Hash) && it.Mode&^0755 == 0 && it.Target == "" {
			return nil
		}
	case "bundle":
		if it.nixBundle() && ValidID(it.Hash) && nixOutputPath.MatchString(it.Target) && strings.HasSuffix(it.Path, ".app") {
			return nil
		}
		if bundlePattern.MatchString(it.Hash) && strings.HasSuffix(it.Path, ".app") && it.Target == "" {
			return nil
		}
	}
	return fmt.Errorf("invalid recovery object for %q", it.Path)
}

func regular(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 64<<20 {
		f.Close()
		return nil, fmt.Errorf("expected a regular recovery file up to 64 MiB: %s", path)
	}
	return f, nil
}

func fileDigest(path string) (string, error) {
	f, err := regular(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func Inspect(src, rel, kind string) (Input, error) {
	item := Item{Path: rel, Kind: kind}
	var err error
	switch kind {
	case "file":
		st, e := os.Lstat(src)
		if e != nil {
			return Input{}, e
		}
		item.Mode = st.Mode().Perm() & 0755
		item.Hash, err = fileDigest(src)
	case "bundle":
		item.Hash, err = macapp.SnapshotDigest(src)
	case "link":
		item.Target = src
	}
	if err != nil {
		return Input{}, err
	}
	return Input{item, src}, item.validate()
}

// Match never follows the top-level link of a file or bundle.
func (it Item) Match(path string) error {
	if err := it.validate(); err != nil {
		return err
	}
	if it.Kind == "link" {
		target, err := os.Readlink(path)
		if err != nil {
			return err
		}
		if target != it.Target {
			// Some launchers install a link containing Contents/MacOS/../.
			// Keep it only if both paths resolve to the same bundle file.
			resolved, e := filepath.EvalSymlinks(path)
			want, w := filepath.EvalSymlinks(it.Target)
			if e != nil || w != nil || !filepath.IsAbs(target) || filepath.Clean(target) != it.Target || resolved != want {
				return fmt.Errorf("link differs: %s", path)
			}
		}
		return nil
	}
	if it.nixBundle() {
		digest, err := macapp.BundleContentDigest(path)
		if err != nil {
			return err
		}
		if digest != it.Hash {
			return fmt.Errorf("Nix output does not reproduce %s", it.Path)
		}
		return nil
	}
	input, err := Inspect(path, it.Path, it.Kind)
	if err != nil {
		return err
	}
	if input.Hash != it.Hash {
		return fmt.Errorf("contents differ: %s", path)
	}
	return nil
}

func (s Store) object(it Item) string {
	name := "data"
	if it.Kind == "bundle" {
		name = filepath.Base(it.Path)
	}
	if it.nixBundle() {
		name = "nix-" + filepath.Base(it.Target)
	}
	return filepath.Join(s.Dir, "objects", it.Hash, name)
}

func (s Store) ensure(name string) error {
	if !userdir.ValidName(name) {
		return errors.New("invalid backup name")
	}
	for _, sub := range []string{"", "objects", "generations", filepath.Join("generations", name)} {
		dir := filepath.Join(s.Dir, sub)
		if err := userdir.EnsureChain(s.Home, dir, 0700); err != nil {
			return err
		}
		if err := userdir.VerifyDirectory(dir, true); err != nil {
			return err
		}
	}
	return nil
}

func copyItem(it Item, src, dst string) error {
	switch it.Kind {
	case "link":
		return os.Symlink(it.Target, dst)
	case "bundle":
		if it.nixBundle() {
			return it.copyNixBundle(dst)
		}
		// Clones are local to a volume. Use an ordinary copy when the
		// destination is another disk, including an external transfer.
		flags := "-pR"
		var source, dest syscall.Stat_t
		if syscall.Stat(src, &source) == nil && syscall.Stat(filepath.Dir(dst), &dest) == nil && source.Dev == dest.Dev {
			flags = "-cpR"
		}
		if err := exec.Command("/bin/cp", flags, src, dst).Run(); err != nil {
			return fmt.Errorf("copy application: %w", err)
		}
	case "file":
		f, err := regular(src)
		if err != nil {
			return err
		}
		defer f.Close()
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, f)
		if err == nil {
			err = out.Chmod(it.Mode)
		}
		if err = errors.Join(err, out.Close()); err != nil {
			return err
		}
	default:
		return errors.New("invalid recovery item")
	}
	return it.Match(dst)
}

func (s Store) saveObject(in Input) error {
	if in.Kind == "link" {
		return nil
	}
	if err := in.Match(in.Source); err != nil {
		return err
	}
	obj := s.object(in.Item)
	if err := userdir.EnsureChain(s.Home, filepath.Dir(obj), 0700); err != nil {
		return err
	}
	if in.nixBundle() {
		return s.pinNixBundle(in.Item)
	}
	if _, err := os.Lstat(obj); err == nil {
		return in.Match(obj)
	} else if !os.IsNotExist(err) {
		return err
	}
	temp, err := os.MkdirTemp(s.Dir, ".save-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	name := filepath.Join(temp, filepath.Base(obj))
	if err := copyItem(in.Item, in.Source, name); err != nil {
		return err
	}
	return macos.PublishNoReplace(name, obj)
}

func (s Store) Save(name string, inputs []Input) (string, error) {
	if len(inputs) == 0 {
		return "", errors.New("nothing to save")
	}
	if err := s.ensure(name); err != nil {
		return "", err
	}
	g := Generation{Name: name}
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].Path < inputs[j].Path })
	for i, in := range inputs {
		if err := in.validate(); err != nil {
			return "", err
		}
		if i > 0 && in.Path == inputs[i-1].Path {
			return "", errors.New("duplicate recovery path")
		}
		if err := s.saveObject(in); err != nil {
			return "", err
		}
		g.Items = append(g.Items, in.Item)
	}
	data, id, err := g.Encode()
	if err != nil {
		return "", err
	}
	path := s.manifest(name, id)
	reuse := false
	if _, err := os.Lstat(path); err == nil {
		if _, err := s.Load(name, id); err != nil {
			return "", err
		}
		reuse = true
	} else if !os.IsNotExist(err) {
		return "", err
	}
	tmp, err := os.CreateTemp(s.Dir, ".manifest-")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return "", err
	}
	if err := s.orderManifest(name, tmp.Name()); err != nil {
		return "", err
	}
	// Re-publish only a verified identical manifest. Objects and IDs stay
	// unchanged, while History sees this save as the newest one.
	if reuse {
		err = os.Rename(tmp.Name(), path)
	} else {
		err = macos.PublishNoReplace(tmp.Name(), path)
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// Encode returns the exact manifest and ID used by Save, including in previews.
func (g Generation) Encode() ([]byte, string, error) {
	data, err := json.MarshalIndent(g, "", "  ")
	if err != nil || len(data) > 4<<20 {
		return nil, "", errors.New("invalid recovery manifest size")
	}
	return data, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func (s Store) manifest(name, id string) string {
	return filepath.Join(s.Dir, "generations", name, id+".json")
}

func (s Store) Load(name, id string) (Generation, error) {
	var g Generation
	if !ValidID(id) || !userdir.ValidName(name) {
		return g, errors.New("invalid backup identifier")
	}
	path := s.manifest(name, id)
	if !s.ownedPath(filepath.Dir(path)) {
		return g, errors.New("missing or redirected backup directory")
	}
	f, err := regular(path)
	if err != nil {
		return g, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4<<20+1))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != id || json.Unmarshal(data, &g) != nil || g.Name != name || len(g.Items) == 0 {
		return g, errors.New("invalid backup manifest")
	}
	for _, it := range g.Items {
		if err := it.validate(); err != nil {
			return g, err
		}
	}
	return g, nil
}

func (s Store) Verify(g Generation) error {
	for _, it := range g.Items {
		if err := it.validate(); err != nil {
			return err
		}
		if it.Kind == "link" {
			continue
		}
		if it.nixBundle() {
			if err := s.verifyNixRoot(it); err != nil {
				return err
			}
			if err := it.VerifyNixCopy(); err != nil {
				return err
			}
			continue
		}
		obj := s.object(it)
		if !s.ownedPath(obj) {
			return fmt.Errorf("missing or redirected backup object: %s", it.Path)
		}
		if err := it.Match(obj); err != nil {
			return err
		}
	}
	return nil
}

// Restore publishes a complete independent tree at a new destination.
func (s Store) Restore(g Generation, dest string) error {
	if !filepath.IsAbs(dest) || filepath.Clean(dest) != dest || dest == "/" {
		return errors.New("use an absolute, new directory for restore")
	}
	if err := s.Verify(g); err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return errors.New("restore destination must not exist")
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".nixmug-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, it := range g.Items {
		target := filepath.Join(tmp, it.Path)
		if err := userdir.EnsureChain(tmp, filepath.Dir(target), 0700); err != nil {
			return err
		}
		if err := copyItem(it, s.object(it), target); err != nil {
			return err
		}
	}
	return macos.PublishNoReplace(tmp, dest)
}

// Compare relative to the canonical home. On macOS /var is itself a
// symbolic link, but no component below the user's home may redirect.
func (s Store) ownedPath(path string) bool {
	home, err := filepath.EvalSymlinks(s.Home)
	if err != nil || !userdir.Within(s.Dir, path) {
		return false
	}
	rel, err := filepath.Rel(s.Home, path)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	real, err := filepath.EvalSymlinks(path)
	return err == nil && real == filepath.Join(home, rel)
}

// BundlePath allows inventory to check the version in a configured backup.
// This cheap check does not replace full verification before restore.
func (s Store) BundlePath(it Item) (string, error) {
	if it.nixBundle() && it.validate() == nil {
		if err := s.checkNixLink(it); err != nil {
			return "", err
		}
		return it.nixAppPath()
	}
	if it.Kind != "bundle" || it.validate() != nil || !s.ownedPath(s.object(it)) {
		return "", errors.New("unavailable local bundle")
	}
	return s.object(it), nil
}

// StoredSize counts regular bytes without following links or materializing
// a Nix bundle. The resulting estimate can differ from allocated disk space.
func (s Store) StoredSize(it Item) (int64, error) {
	if err := it.validate(); err != nil {
		return 0, err
	}
	if it.Kind == "link" {
		return 0, nil
	}
	path := s.object(it)
	if it.Kind == "bundle" {
		var err error
		path, err = s.BundlePath(it)
		if err != nil {
			return 0, err
		}
	} else if !s.ownedPath(path) {
		return 0, errors.New("missing backup data")
	}
	return MaterializedSize(path)
}

// MaterializedSize counts regular bytes in an already expanded copy.
func MaterializedSize(path string) (int64, error) {
	var size int64
	err := filepath.WalkDir(path, func(_ string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		st, err := d.Info()
		if err == nil {
			size += st.Size()
		}
		return err
	})
	return size, err
}

// CopyMaterialized copies a verified, already expanded item from an export.
// A Nix bundle in that directory is independent of the source Mac's store.
func (it Item) CopyMaterialized(src, dst string) error {
	if err := it.validate(); err != nil {
		return err
	}
	if it.Kind == "link" {
		if target, err := os.Readlink(src); err != nil || target != it.Target {
			return errors.New("unexpected link in transfer")
		}
	}
	if it.Kind == "bundle" {
		if st, err := os.Lstat(src); err != nil || !st.IsDir() {
			return errors.New("expected a real app directory in transfer")
		}
		if err := exec.Command("/bin/cp", "-pR", src, dst).Run(); err != nil {
			return err
		}
		return it.Match(dst)
	}
	return copyItem(it, src, dst)
}
