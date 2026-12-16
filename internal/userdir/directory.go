// Package userdir validates names, paths and ownership in managed user directories.
package userdir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_+-]*$`)

// VerifyDirectory checks directory ownership and permissions without following a final symlink.
func VerifyDirectory(path string, private bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("could not inspect managed directory (%s): %w", path, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("managed path must be a directory, not a symbolic link: %s", path)
	}
	if info.Mode().Perm()&0o022 != 0 || (private && info.Mode().Perm()&0o077 != 0) {
		return fmt.Errorf("managed directory permissions are unsafe: %s", path)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("managed directory is not owned by the current user: %s", path)
	}
	return nil
}

// EnsureChain creates directories under home and rejects symlink components.
func EnsureChain(home, target string, mode os.FileMode) error {
	if !filepath.IsAbs(target) || !Within(home, target) {
		return fmt.Errorf("invalid managed directory path: %s", target)
	}
	rel, err := filepath.Rel(home, target)
	if err != nil {
		return err
	}
	current := home
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "." || part == "" {
			continue
		}
		current = filepath.Join(current, part)
		if err := os.Mkdir(current, mode); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("could not create managed directory (%s): %w", current, err)
		}
		info, err := os.Lstat(current)
		if err != nil {
			return fmt.Errorf("could not inspect managed directory (%s): %w", current, err)
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("managed path must be a directory, not a symbolic link: %s", current)
		}
	}
	return nil
}

// Within checks lexical containment and treats the parent itself as inside.
func Within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// VerifyFileOwner requires the effective user to own the inspected file.
func VerifyFileOwner(info os.FileInfo, path string) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("managed file is not owned by the current user: %s", path)
	}
	return nil
}

// ValidName accepts a single package name suitable for use in managed paths.
func ValidName(name string) bool {
	return namePattern.MatchString(name)
}
