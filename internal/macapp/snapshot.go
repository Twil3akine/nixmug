package macapp

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// BundleContentDigest compares local contents with a copy reproduced from
// Nix. It makes no claim about the publisher signature.
func BundleContentDigest(path string) (string, error) { return appBundleDigest(path) }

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

// CheckSnapshotSigner limits automatic refresh to matching Developer ID
// releases. Unsigned and ad-hoc apps require a separate, explicit snapshot.
func CheckSnapshotSigner(old, current, id string) error {
	if !reverseDNS.MatchString(id) {
		return errors.New("invalid bundle identifier")
	}
	info, err := runAppTool("codesign", "-dv", "--verbose=4", old)
	if err != nil {
		return err
	}
	fields, err := parseCodeSignatureFields(info)
	team := fields["TeamIdentifier"]
	if err != nil || !developerIDTeamPattern.MatchString(team) {
		return errors.New("an explicit local snapshot is required")
	}
	requirement := fmt.Sprintf(`anchor apple generic and identifier %q and certificate leaf[subject.OU] = %q and certificate leaf[field.1.2.840.113635.100.6.1.13] exists`, id, team)
	for _, path := range []string{old, current} {
		if _, err := runAppTool("codesign", "--verify", "-R="+requirement, path); err != nil {
			return errors.New("the local copies have different or unverified signers")
		}
	}
	return nil
}
