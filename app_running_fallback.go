//go:build !darwin || !cgo

package main

import "errors"

type runningCode struct {
	Found          bool
	PID            int
	BundlePath     string
	ExecutablePath string
	Identifier     string
	CDHash         string
}

func runningAppCode(string) (runningCode, error) {
	return runningCode{}, errors.New("running app code lookup requires macOS with cgo")
}
