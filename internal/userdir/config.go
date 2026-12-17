package userdir

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// MaxConfigSize bounds both personal configuration files.
const MaxConfigSize = 1 << 20

// ReadConfig returns nil for an absent user file. Never follow a link in the
// configuration directory or accept files writable by other users.
func ReadConfig(home, name string) ([]byte, error) {
	if !filepath.IsAbs(home) || filepath.Base(name) != name {
		return nil, errors.New("invalid configuration path")
	}
	dir := filepath.Join(home, ".config", "nixmug")
	path := filepath.Join(dir, name)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	for _, parent := range []string{filepath.Dir(dir), dir} {
		if err := VerifyDirectory(parent, false); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return nil, fmt.Errorf("%s must be a regular file writable only by its owner", name)
	}
	if err := VerifyFileOwner(info, path); err != nil {
		return nil, err
	}

	data, err := io.ReadAll(io.LimitReader(f, MaxConfigSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxConfigSize {
		return nil, fmt.Errorf("%s exceeds 1 MiB", name)
	}
	return data, nil
}
