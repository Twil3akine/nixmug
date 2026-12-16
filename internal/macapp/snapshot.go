package macapp

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// SnapshotDigest identifies a local recovery copy, never publisher provenance.
// In particular, a valid ad-hoc signature is not a reason to install new code.
func SnapshotDigest(path string) (string, error) {
	if !strings.HasSuffix(filepath.Base(path), ".app") {
		return "", errors.New("expected a local application bundle")
	}
	digest, err := appBundleDigest(path)
	if err != nil {
		return "", err
	}
	if _, err := runAppTool("codesign", "--verify", "--deep", path); err != nil {
		return "", fmt.Errorf("cannot verify local application contents: %w", err)
	}
	hash, err := bundleCDHash(path)
	if err != nil {
		return "", err
	}
	return digest + "-" + strings.ToLower(hash), nil
}
