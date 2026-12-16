package macapp

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Open the same bytes for initial inspection, pin verification and restore.
// A private, empty directory is essential: a ZIP must never write through a
// symlink. All links are created after the very last regular file.
func openAppMedia(src, dir string) (func() error, error) {
	if isZipMedia(src) {
		if err := extractAppZIP(src, dir); err != nil {
			return nil, err
		}
		return func() error { return nil }, nil
	}
	if _, err := runAppTool("hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", dir, src); err != nil {
		return nil, err
	}
	attached := true
	return func() error {
		if !attached {
			return nil
		}
		_, err := runAppTool("hdiutil", "detach", dir)
		attached = err != nil
		return err
	}, nil
}

func isZipMedia(src string) bool {
	f, err := os.Open(src)
	if err != nil {
		return false
	}
	defer f.Close()
	var sig [4]byte
	_, err = io.ReadFull(f, sig[:])
	return err == nil && string(sig[:]) == "PK\x03\x04"
}

func mediaExtension(src string) string {
	if strings.EqualFold(filepath.Ext(src), ".zip") {
		return ".zip"
	}
	return ".dmg"
}

func extractAppZIP(src, dir string) error {
	z, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) > 150000 {
		return errors.New("too many ZIP entries")
	}
	type mediaLink struct {
		path, target string
		perm         os.FileMode
	}
	var links []mediaLink
	remaining := int64(8 << 30)
	for _, entry := range z.File {
		name := strings.TrimSuffix(entry.Name, "/")
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00\r\n") || entry.Flags&1 != 0 {
			return errors.New("unsafe or encrypted ZIP entry")
		}
		// AppleDouble metadata is not a file in the delivered bundle.
		// The signed resource seal is checked on the resulting tree.
		if strings.HasPrefix(name, "__MACOSX/") || strings.HasPrefix(filepath.Base(name), "._") {
			continue
		}
		mode := entry.Mode()
		dest := filepath.Join(dir, name)
		if mode.IsDir() {
			if err := os.MkdirAll(dest, 0755); err != nil {
				return err
			}
			continue
		}
		if !mode.IsRegular() && mode.Type() != os.ModeSymlink || entry.UncompressedSize64 > uint64(remaining) {
			return errors.New("unsupported ZIP entry type or expansion size")
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			return err
		}
		remaining -= int64(entry.UncompressedSize64)
		if mode.Type() == os.ModeSymlink {
			in, err := entry.Open()
			if err != nil {
				return err
			}
			data, err := io.ReadAll(io.LimitReader(in, 4097))
			in.Close()
			target := string(data)
			if err != nil || target == "" || len(data) > 4096 || filepath.IsAbs(target) || !filepath.IsLocal(filepath.Join(filepath.Dir(name), target)) {
				return errors.New("unsafe ZIP link")
			}
			links = append(links, mediaLink{dest, target, mode.Perm()})
			continue
		}
		if err := writeZipFile(entry, dest); err != nil {
			return fmt.Errorf("extract ZIP: %w", err)
		}
	}
	// A restrictive process umask must not change a digest on replay.
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && path != dir && d.IsDir() {
			return os.Chmod(path, 0755)
		}
		return err
	}); err != nil {
		return err
	}
	for _, link := range links {
		if err := os.Symlink(link.target, link.path); err != nil {
			return err
		}
		// macOS applies umask to symlink modes too. Preserve the archived
		// link's mode without following it into the signed bundle.
		if runtime.GOOS == "darwin" {
			info, err := os.Lstat(link.path)
			if err != nil {
				return err
			}
			if info.Mode().Perm() != link.perm {
				if err := exec.Command("/bin/chmod", "-h", fmt.Sprintf("%04o", link.perm), link.path).Run(); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func writeZipFile(entry *zip.File, dest string) error {
	in, err := entry.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.OpenFile(dest, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(in, int64(entry.UncompressedSize64)+1))
	if err == nil && uint64(n) != entry.UncompressedSize64 {
		err = errors.New("ZIP size mismatch")
	}
	if err == nil {
		err = f.Chmod(entry.Mode().Perm()&0755 | 0400)
	}
	return errors.Join(err, f.Close())
}
