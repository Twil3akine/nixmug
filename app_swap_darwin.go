//go:build darwin && cgo

package main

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

func swapAppBundles(source, target string) error {
	cs, ct := C.CString(source), C.CString(target)
	defer C.free(unsafe.Pointer(cs))
	defer C.free(unsafe.Pointer(ct))
	if status := int(C.nqSwapAppBundles(cs, ct)); status != 0 {
		return fmt.Errorf("atomic app swap: %w", syscall.Errno(status))
	}
	return nil
}
