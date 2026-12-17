//go:build darwin && cgo

package macos

/*
#include <stdlib.h>
#cgo LDFLAGS: -framework Foundation -framework CoreServices
int nqSetQuarantine(const char *path, const char *sourceURL);
int nqPublishNoReplace(const char *source, const char *target);
int nqTrashBundle(const char *path);
*/
import "C"

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

// Quarantine records the download origin using Foundation's quarantine
// resource API and verifies that macOS attached a non-empty quarantine value.
func Quarantine(path, sourceURL string) error {
	if path == "" || sourceURL == "" {
		return errors.New("quarantine app: path and source URL are required")
	}
	// Preserve existing quarantine metadata verbatim; never overwrite it.
	if value, err := readQuarantine(path); err == nil && value != "" {
		return nil
	}
	cp, cs := C.CString(path), C.CString(sourceURL)
	defer C.free(unsafe.Pointer(cp))
	defer C.free(unsafe.Pointer(cs))
	if rc := C.nqSetQuarantine(cp, cs); rc != 0 {
		return fmt.Errorf("quarantine app: Foundation could not set quarantine properties (status %d)", int(rc))
	}
	value, err := readQuarantine(path)
	if err != nil {
		return fmt.Errorf("quarantine app: verify quarantine attribute: %w", err)
	}
	if value == "" {
		return errors.New("quarantine app: macOS did not attach a quarantine attribute")
	}
	return nil
}

func readQuarantine(path string) (string, error) {
	b, err := exec.Command("/usr/bin/xattr", "-p", "com.apple.quarantine", path).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// HasExclusiveRename reports whether this build includes renamex_np.
const HasExclusiveRename = true

// TrashBundle uses the system Trash. Never fall back to permanent deletion.
func TrashBundle(path string) error {
	if !strings.HasSuffix(path, ".app") || strings.IndexByte(path, 0) >= 0 {
		return errors.New("expected an app bundle")
	}
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	if rc := C.nqTrashBundle(p); rc != 0 {
		return fmt.Errorf("macOS could not move %s to Trash (error %d)", path, int(rc))
	}
	return nil
}

// PublishNoReplace atomically publishes a bundle only when the destination
// path does not exist. Existing empty directories are preserved too.
func PublishNoReplace(source, target string) error {
	cs, ct := C.CString(source), C.CString(target)
	defer C.free(unsafe.Pointer(cs))
	defer C.free(unsafe.Pointer(ct))
	if rc := C.nqPublishNoReplace(cs, ct); rc != 0 {
		return fmt.Errorf("publish app without replacement: %w", syscall.Errno(rc))
	}
	return nil
}
