package macapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"nixmug/internal/userdir"
)

func runAppTool(name string, args ...string) (string, error) { return appToolRunner(name, args...) }

func materializeApp(rec Record, roots, dest string) (resultErr error) {
	return materializeAppAt(rec, roots, dest, filepath.Join(dest, rec.BundleName))
}

func materializeAppAt(rec Record, roots, dest, target string) (resultErr error) {
	if rec.Placement == "external" {
		return errors.New("imported apps are restore media only")
	}
	if appOS != "darwin" || appArch != "arm64" {
		return errors.New("macOS with cgo is required to preserve quarantine attributes")
	}
	if !pathWithin(dest, target) || filepath.Base(target) != rec.BundleName {
		return errors.New("app install path is not the expected .app inside the managed directory")
	}
	src := rec.StorePath
	if !filepath.IsAbs(src) {
		return errors.New("DMG store path is invalid")
	}
	home := os.Getenv("HOME")
	if err := userdir.EnsureChain(home, dest, 0700); err != nil {
		return err
	}
	if err := userdir.VerifyDirectory(dest, false); err != nil {
		return err
	}
	mount, err := os.MkdirTemp("", "nixmug-app-mount-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(mount)
	if _, err := runAppTool("hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount, src); err != nil {
		return err
	}
	mounted := true
	defer func() {
		if mounted {
			if _, err := runAppTool("hdiutil", "detach", mount); err != nil && resultErr == nil {
				resultErr = fmt.Errorf("cannot detach DMG: %w", err)
			}
		}
	}()
	entries, err := os.ReadDir(mount)
	if err != nil {
		return err
	}
	var appSource string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".app") {
			if appSource != "" {
				return errors.New("cannot choose among multiple .app bundles in this DMG")
			}
			appSource = filepath.Join(mount, entry.Name())
		}
	}
	if appSource == "" {
		return errors.New("no .app bundle at the DMG root")
	}
	if filepath.Base(appSource) != rec.BundleName {
		return fmt.Errorf("distributed .app name does not match definition: expected=%s actual=%s", rec.BundleName, filepath.Base(appSource))
	}
	if err := verifyAppBundle(appSource, rec); err != nil {
		return err
	}
	if err := rejectEscapingSymlinks(appSource); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(dest, ".nixmug-app-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	tempApp := filepath.Join(staging, rec.BundleName)
	if _, err := runAppTool("ditto", appSource, tempApp); err != nil {
		return err
	}
	if err := appQuarantine(tempApp, rec.SourceURL); err != nil {
		return fmt.Errorf("cannot install the app because quarantine could not be set: %w", err)
	}
	if rec.BundleCDHash != "" || rec.BundleDigest != "" {
		if err := verifyAppBundle(tempApp, rec); err != nil {
			return fmt.Errorf("pre-publish copy verification failed: %w", err)
		}
	}
	if _, err := runAppTool("hdiutil", "detach", mount); err != nil {
		return fmt.Errorf("cannot install the app because the DMG could not be detached: %w", err)
	}
	mounted = false
	if err := appAppPublisher(tempApp, target); err != nil {
		return fmt.Errorf("cannot publish app without replacing an existing item: %w", err)
	}
	return nil
}
func rejectEscapingSymlinks(root string) error {
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return errors.New(".app itself is not a regular directory")
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	return filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return nil
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("symlink points outside the app: %s", path)
		}
		return nil
	})
}

// Rosetta is a runtime concern. An existing signed Intel app can have
// recovery media even on a Mac that cannot currently launch it.
func intelRecovery(rec Record) bool {
	return appArch == "arm64" && rec.Placement == "external" && !rec.AdHoc &&
		(rec.SourceKind == "" || rec.SourceKind == "direct-local" || rec.SourceKind == "direct-https") &&
		rec.SourceCatalog == "" && rec.SourceToken == "" && rec.SourceMetadataSHA256 == "" &&
		developerIDTeamPattern.MatchString(rec.TeamID) && slices.Equal(rec.Architectures, []string{"x86_64"})
}

func verifyAppBundle(appPath string, rec Record) error {
	infoPath := filepath.Join(appPath, "Contents", "Info.plist")
	jsonText, err := runAppTool("plutil", "-convert", "json", "-o", "-", infoPath)
	if err != nil {
		return fmt.Errorf("cannot inspect Info.plist: %w", err)
	}
	var info map[string]any
	if err := json.Unmarshal([]byte(jsonText), &info); err != nil {
		return fmt.Errorf("Info.plist JSON is invalid: %w", err)
	}
	str := func(key string) string { value, _ := info[key].(string); return value }
	if str("CFBundlePackageType") != "APPL" || str("CFBundleIdentifier") != rec.BundleID || str("CFBundleShortVersionString") != rec.BundleVersion || str("CFBundleVersion") != rec.BundleBuild || str("LSMinimumSystemVersion") != rec.MinimumOS {
		return fmt.Errorf("bundle identity mismatch: expected id=%s version=%s build=%s", rec.BundleID, rec.Version, rec.BundleBuild)
	}
	binaryName := str("CFBundleExecutable")
	if binaryName == "" {
		return errors.New("cannot determine CFBundleExecutable")
	}
	archs, err := runAppTool("lipo", "-archs", filepath.Join(appPath, "Contents", "MacOS", binaryName))
	if err != nil {
		return fmt.Errorf("cannot inspect architectures: %w", err)
	}
	actualArchs := strings.Fields(archs)
	expectedArchs := append([]string(nil), rec.Architectures...)
	if hasDuplicates(actualArchs) || hasDuplicates(expectedArchs) {
		return errors.New("duplicate architecture entry")
	}
	sort.Strings(actualArchs)
	sort.Strings(expectedArchs)
	if strings.Join(actualArchs, " ") != strings.Join(expectedArchs, " ") {
		return fmt.Errorf("architecture mismatch: expected=%v actual=%v", expectedArchs, actualArchs)
	}
	if !slices.Contains(actualArchs, appArch) && !intelRecovery(rec) {
		return fmt.Errorf("required architecture %s is missing", appArch)
	}
	if _, err := runAppTool("codesign", "--verify", "--deep", "--strict", appPath); err != nil {
		return fmt.Errorf("cannot verify code signature: %w", err)
	}
	identity, err := runAppTool("codesign", "-dv", "--verbose=4", appPath)
	if err != nil {
		return fmt.Errorf("cannot read signature information: %w", err)
	}
	fields, err := parseCodeSignatureFields(identity)
	if err != nil {
		return err
	}
	if fields["Identifier"] != rec.BundleID {
		return errors.New("codesign bundle identifier does not match definition")
	}
	if rec.TeamID != "" {
		if rec.AdHoc {
			return errors.New("signature definition specifies both a Team ID and ad-hoc signing")
		}
		if fields["TeamIdentifier"] != rec.TeamID || fields["Signature"] == "adhoc" {
			return errors.New("signature Team ID does not match definition")
		}
		requirement := fmt.Sprintf(`anchor apple generic and identifier %q and certificate leaf[subject.OU] = %q and certificate leaf[field.1.2.840.113635.100.6.1.13] exists`, rec.BundleID, rec.TeamID)
		// Scope the Developer ID requirement to the outer app; deep verification
		// above validates nested code without imposing this same signer identity.
		if _, err := runAppTool("codesign", "--verify", "--strict", "-R="+requirement, appPath); err != nil {
			return fmt.Errorf("does not meet Developer ID signing requirement: %w", err)
		}
	} else if rec.AdHoc {
		if fields["Signature"] != "adhoc" || fields["TeamIdentifier"] != "not set" {
			return errors.New("definition requires ad-hoc signing, but the app does not match")
		}
	} else {
		return errors.New("signature definition has neither a Team ID nor an ad-hoc setting")
	}
	if rec.BundleCDHash != "" {
		actual, err := bundleCDHash(appPath)
		if err != nil {
			return fmt.Errorf("cannot inspect CDHash: %w", err)
		}
		if !strings.EqualFold(actual, rec.BundleCDHash) {
			return errors.New("signed bundle CDHash does not match Nix record")
		}
	}
	if rec.BundleDigest != "" {
		actual, err := appBundleDigest(appPath)
		if err != nil || actual != rec.BundleDigest {
			return errors.New("bundle content digest does not match Nix record")
		}
	}
	if rec.SparklePublicKey != "" {
		requireSignedFeed, _ := info["SURequireSignedFeed"].(bool)
		if str("SUPublicEDKey") != rec.SparklePublicKey || (rec.SparkleRequireSignedFeed == nil && !requireSignedFeed) || (rec.SparkleRequireSignedFeed != nil && requireSignedFeed != *rec.SparkleRequireSignedFeed) {
			return errors.New("in-app Sparkle public key or signed update feed does not match definition")
		}
	}
	return nil
}

func verifiedInstalledCDHash(rec Record) (string, error) {
	if err := verifyAppBundle(rec.InstalledPath, rec); err != nil {
		return "", err
	}
	return bundleCDHash(rec.InstalledPath)
}

func parseCodeSignatureFields(output string) (map[string]string, error) {
	wanted := map[string]bool{"Identifier": true, "TeamIdentifier": true, "Signature": true}
	values := make(map[string]string, len(wanted))
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		key, value, ok := strings.Cut(line, "=")
		if !ok || !wanted[key] {
			continue
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("duplicate %s in codesign output", key)
		}
		values[key] = value
	}
	for _, key := range []string{"Identifier", "TeamIdentifier"} {
		if values[key] == "" {
			return nil, fmt.Errorf("codesign output does not contain a unique %s", key)
		}
	}
	return values, nil
}

func parseCodeSignatureSubject(output string) string {
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if subject, ok := strings.CutPrefix(line, "Authority="); ok && strings.TrimSpace(subject) != "" {
			return strings.TrimSpace(subject)
		}
	}
	return ""
}

func hasDuplicates(values []string) bool {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			return true
		}
		seen[value] = true
	}
	return false
}
