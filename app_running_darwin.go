//go:build darwin && cgo

package main

/*
#include <stdlib.h>
#include <stdint.h>
#cgo LDFLAGS: -framework AppKit -framework Foundation -framework Security
int nqRunningAppCode(const char *bundleID, char *buffer, size_t capacity);
*/
import "C"

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"
)

type runningCode struct {
	Found          bool
	PID            int
	BundlePath     string
	ExecutablePath string
	Identifier     string
	CDHash         string
}

func runningAppCode(bundleID string) (runningCode, error) {
	if bundleID == "" {
		return runningCode{}, errors.New("bundle ID is empty")
	}
	id := C.CString(bundleID)
	defer C.free(unsafe.Pointer(id))
	buf := make([]C.char, 8192)
	status := int(C.nqRunningAppCode(id, &buf[0], C.size_t(len(buf))))
	if status == 1 {
		return runningCode{}, nil
	}
	if status != 0 {
		return runningCode{}, fmt.Errorf("running code lookup status %d", status)
	}
	fields := strings.Split(C.GoString(&buf[0]), "\n")
	if len(fields) != 5 {
		return runningCode{}, errors.New("malformed running code result")
	}
	var pid int
	if _, err := fmt.Sscanf(fields[0], "%d", &pid); err != nil || pid <= 0 {
		return runningCode{}, errors.New("invalid running process ID")
	}
	return runningCode{Found: true, PID: pid, BundlePath: fields[1], ExecutablePath: fields[2], Identifier: fields[3], CDHash: fields[4]}, nil
}
