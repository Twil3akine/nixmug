package backup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"nixmug/internal/macapp"
	"nixmug/internal/nix"
	"nixmug/internal/userdir"
)

var nixOutputPath = regexp.MustCompile(`^/nix/store/[0-9a-z]{32}-[a-zA-Z0-9+._?=-]+$`)

func (it Item) nixBundle() bool { return it.Kind == "bundle" && it.Target != "" }

func InspectNixBundle(src, rel, output string) (Input, error) {
	if !nixOutputPath.MatchString(output) {
		return Input{}, errors.New("expected an exact Nix store output")
	}
	hash, err := macapp.BundleContentDigest(src)
	if err != nil {
		return Input{}, err
	}
	in := Input{Item: Item{Kind: "bundle", Path: rel, Hash: hash, Target: output}, Source: src}
	if err := in.validate(); err != nil {
		return Input{}, err
	}
	return in, nil
}

func (it Item) nixAppPath() (string, error) {
	if !it.nixBundle() || it.validate() != nil {
		return "", errors.New("invalid Nix app record")
	}
	src := filepath.Join(it.Target, "Applications", filepath.Base(it.Path))
	if real, err := filepath.EvalSymlinks(src); err != nil || real != src {
		return "", errors.New("cannot verify the original Nix application")
	}
	return src, nil
}

// VerifyNixCopy rebuilds a disposable copy for a preview or a deep check.
func (it Item) VerifyNixCopy() error {
	temp, err := os.MkdirTemp("", "nixmug-check-output-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	return it.copyNixBundle(filepath.Join(temp, filepath.Base(it.Path)))
}

func queryStore(option, output string) ([]string, error) {
	bin, err := nix.LocateStore()
	if err != nil {
		return nil, err
	}
	b, err := exec.Command(bin, "--query", option, output).Output()
	if err != nil {
		return nil, fmt.Errorf("cannot query Nix %s: %w", option, err)
	}
	return strings.Split(string(b), "\n"), nil
}

// Only flatten direct files in the pinned closure. A profile link could
// currently point to the right bytes but change after the next switch.
func externalNixFile(link string, closure []string) (string, error) {
	path := filepath.Clean(link)
	rest, ok := strings.CutPrefix(path, "/nix/store/")
	root, _, hasFile := strings.Cut(rest, "/")
	if !ok || !hasFile || strings.Contains(link, "/../") || !slices.Contains(closure, "/nix/store/"+root) {
		return "", errors.New("app links outside the pinned Nix closure")
	}
	if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
		return "", errors.New("expected a direct file in the Nix closure")
	}
	return path, nil
}

// Reproduce a writable Home Manager copy. Preserve internal relative links.
// External files may come only from another immutable Nix store output.
func (it Item) copyNixBundle(dst string) error {
	src, err := it.nixAppPath()
	if err != nil {
		return err
	}
	var closure []string
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if err := os.Mkdir(target, 0700); err != nil {
				return err
			}
			return os.Chmod(target, 0755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if !filepath.IsAbs(link) {
				real, err := filepath.EvalSymlinks(path)
				if err != nil || filepath.Clean(link) != link || !userdir.Within(src, filepath.Join(filepath.Dir(path), link)) || !userdir.Within(src, real) {
					return errors.New("relative link leaves the Nix app")
				}
				if err := os.Symlink(link, target); err != nil {
					return err
				}
				// Darwin includes the caller's umask in symlink permissions.
				// Reproduce the link itself, never chmod its target.
				info, err := d.Info()
				if err != nil {
					return err
				}
				if actual, err := os.Lstat(target); err == nil && actual.Mode().Perm() == info.Mode().Perm() {
					return nil
				}
				return exec.Command("/bin/chmod", "-h", fmt.Sprintf("%o", info.Mode().Perm()), target).Run()
			}
			if closure == nil {
				closure, err = queryStore("--requisites", it.Target)
				if err != nil {
					return err
				}
			}
			path, err = externalNixFile(link, closure)
			if err != nil {
				return err
			}
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("Nix app contains an unsupported link or special file")
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		return errors.Join(err, out.Chmod(info.Mode().Perm()|0200), out.Close())
	})
	if err != nil {
		return err
	}
	return it.Match(dst)
}

func (s Store) checkNixLink(it Item) error {
	link := s.object(it)
	target, err := os.Readlink(link)
	if err != nil || target != it.Target || !s.ownedPath(filepath.Dir(link)) {
		return fmt.Errorf("missing or changed Nix recovery root for %s", it.Path)
	}
	return nil
}

func (s Store) verifyNixRoot(it Item) error {
	if err := s.checkNixLink(it); err != nil {
		return err
	}
	roots, err := queryStore("--roots", it.Target)
	if err != nil {
		return err
	}
	if !slices.Contains(roots, s.object(it)+" -> "+it.Target) {
		return fmt.Errorf("Nix has no registered recovery root for %s", it.Path)
	}
	return nil
}

func (s Store) pinNixBundle(it Item) error {
	if err := it.VerifyNixCopy(); err != nil {
		return err
	}
	link := s.object(it)
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		if err := s.checkNixLink(it); err != nil {
			return err
		}
	}
	if err := nix.Command("build", "--offline", "--out-link", link, it.Target).Run(); err != nil {
		return fmt.Errorf("cannot pin app output: %w", err)
	}
	return s.verifyNixRoot(it)
}
