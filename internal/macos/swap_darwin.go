//go:build darwin && cgo

package macos

/*
#include <stdlib.h>
int nqSwapAppBundles(const char *, const char *);
*/
import "C"

import (
	"fmt"
	"syscall"
	"unsafe"
)

// SwapBundles atomically exchanges two bundle paths on the same volume.
func SwapBundles(source, target string) error {
	cs, ct := C.CString(source), C.CString(target)
	defer C.free(unsafe.Pointer(cs))
	defer C.free(unsafe.Pointer(ct))
	if status := int(C.nqSwapAppBundles(cs, ct)); status != 0 {
		return fmt.Errorf("atomic app swap: %w", syscall.Errno(status))
	}
	return nil
}
