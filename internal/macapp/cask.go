package macapp

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"nixmug/internal/cask"
	"nixmug/internal/console"
	"nixmug/internal/userdir"
)

const maxCaskDMGBytes = int64(2 << 30)

var appCaskIndexFetcher = cask.FetchIndex
var appCaskSystemVersion = SystemVersion
var appCaskParser = cask.Parse
var appCaskDownloader = downloadCaskDMG
var appCaskInspector = inspectCaskDMG
var appCaskConfirmer = confirmCaskInstall
var appCaskPinner = pinVerifiedAppDMG
var appCaskPostInstallVerifier = verifiedInstalledCDHash
var developerIDTeamPattern = regexp.MustCompile(`^[A-Z0-9]{10}$`)

func validAppName(name string) bool {
	return userdir.ValidName(name) || cask.ValidToken(name)
}

// SystemVersion returns the local macOS version after checking its format.
func SystemVersion() (string, error) {
	output, err := exec.Command("/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return "", errors.New("cannot determine the macOS version")
	}
	version := strings.TrimSpace(string(output))
	if _, ok := cask.ParseVersion(version); !ok {
		return "", errors.New("invalid macOS version format")
	}
	return version, nil
}

func confirmCaskInstall(candidate cask.Candidate, rec Record) bool {
	fmt.Printf("Homebrew Cask token: %s\nCask version: %s\nSource URL: %s\nDMG SHA-256: %s (%d bytes)\n.app: %s\nbundle ID: %s\nBundle version/build: %s / %s\nMinimum macOS: %s\narchitecture: %s\nDeveloper ID Team: %s\nInstall location: %s\n", candidate.Token, candidate.Version, candidate.URL, rec.DMGSHA256, rec.DMGSize, rec.BundleName, rec.BundleID, rec.BundleVersion, rec.BundleBuild, rec.MinimumOS, strings.Join(rec.Architectures, ", "), rec.TeamID, rec.InstalledPath)
	fmt.Print("Type yes to install this verified .app under NixMug management: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == "yes"
}

func downloadCaskDMG(candidate cask.Candidate) (string, int64, error) {
	if err := appSourceURLValidator(candidate.URL); err != nil {
		return "", 0, errors.New("Homebrew Cask URL is not a safe HTTPS URL")
	}
	client := appSourceClientFactory()
	req, err := http.NewRequest(http.MethodGet, candidate.URL, nil)
	if err != nil {
		return "", 0, errors.New("could not create the Homebrew Cask DMG request")
	}
	resp, err := client.Do(req)
	if err != nil {
		// Client errors can include a redirect URL with a temporary signed query.
		return "", 0, errors.New("could not download the Homebrew Cask DMG")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("Homebrew Cask DMG returned HTTP %s", resp.Status)
	}
	f, err := os.CreateTemp("", "nixmug-cask-*.dmg")
	if err != nil {
		return "", 0, errors.New("could not create a temporary DMG")
	}
	path := f.Name()
	cleanup := func() { _ = f.Close(); _ = os.Remove(path) }
	if err := f.Chmod(0600); err != nil {
		cleanup()
		return "", 0, errors.New("could not secure the temporary DMG")
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxCaskDMGBytes+1))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || n <= 0 || n > maxCaskDMGBytes {
		_ = os.Remove(path)
		return "", 0, errors.New("could not safely verify the Homebrew Cask DMG size")
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(candidate.SHA256) {
		_ = os.Remove(path)
		return "", 0, errors.New("Homebrew Cask DMG SHA-256 does not match the signed catalog")
	}
	return path, n, nil
}

func inspectCaskDMG(path string, candidate cask.Candidate, dmgSHA256 string, dmgSize int64) (Record, error) {
	return inspectSignedDMG(path, candidate, dmgSHA256, dmgSize, "")
}

func inspectSignedDMG(path string, candidate cask.Candidate, dmgSHA256 string, dmgSize int64, placement string) (Record, error) {
	var result Record
	mount, err := os.MkdirTemp("", "nixmug-cask-mount-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(mount)
	closeMedia, err := openAppMedia(path, mount)
	if err != nil {
		return result, err
	}
	defer closeMedia()
	entries, err := os.ReadDir(mount)
	if err != nil {
		return result, err
	}
	var appPath string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".app") {
			if appPath != "" {
				return result, errors.New("rejected because the DMG contains multiple .app bundles")
			}
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				return result, errors.New("the .app in the DMG is not a regular directory")
			}
			appPath = filepath.Join(mount, entry.Name())
		}
	}
	if appPath == "" || (candidate.BundleName != "" && filepath.Base(appPath) != candidate.BundleName) {
		return result, errors.New("the single .app in the DMG does not match the signed Cask metadata")
	}
	result, err = inspectSignedBundle(appPath, candidate, placement)
	if err != nil {
		return Record{}, err
	}
	result.DMGSHA256, result.DMGSize = dmgSHA256, dmgSize
	if err := closeMedia(); err != nil {
		return Record{}, errors.New("could not safely detach the DMG after verification")
	}
	return result, nil
}

// InspectRecoveryBundle applies the same platform and Developer ID checks
// to an expanded transfer copy as to an app from a distribution archive.
func InspectRecoveryBundle(path string) (Record, error) {
	if _, err := os.Lstat(filepath.Join(path, "Contents/_MASReceipt/receipt")); !os.IsNotExist(err) {
		return Record{}, errors.New("use mug store for App Store software")
	}
	return inspectSignedBundle(path, cask.Candidate{}, "")
}

func inspectSignedBundle(appPath string, candidate cask.Candidate, placement string) (Record, error) {
	var result Record
	if err := rejectEscapingSymlinks(appPath); err != nil {
		return result, errors.New("the bundle contains an unsafe symlink")
	}
	identity, err := diskBundleIdentity(appPath)
	if err != nil {
		return result, fmt.Errorf("could not verify bundle metadata: %w", err)
	}
	if candidate.BundleVersion != "" && identity.Build != candidate.BundleVersion {
		return result, errors.New("bundle build does not match the Cask metadata")
	}
	if candidate.BundleShortVersion != "" && identity.Version != candidate.BundleShortVersion {
		return result, errors.New("bundle version does not match the Cask metadata")
	}
	minimum, ok := cask.ParseVersion(identity.MinimumOS)
	if !ok {
		return result, errors.New("invalid bundle minimum OS version")
	}
	currentVersion, err := appCaskSystemVersion()
	if err != nil {
		return result, err
	}
	current, ok := cask.ParseVersion(currentVersion)
	if !ok || (placement != "external" && !cask.VersionAtLeast(current, minimum)) {
		return result, fmt.Errorf("%w: this macOS version does not meet the bundle minimum OS version", ErrIncompatibleApp)
	}
	if !reverseDNS.MatchString(identity.ID) {
		return result, errors.New("bundle ID is not a safe reverse-DNS name")
	}
	identityOutput, err := runAppTool("codesign", "-dv", "--verbose=4", appPath)
	if err != nil {
		return result, errors.New("could not read the code-signing identity")
	}
	fields, err := parseCodeSignatureFields(identityOutput)
	if err != nil || !developerIDTeamPattern.MatchString(fields["TeamIdentifier"]) || fields["Signature"] == "adhoc" {
		return result, errors.New("missing an Apple Developer ID Team signature")
	}
	binary := filepath.Join(appPath, "Contents", "MacOS", bundleExecutable(appPath))
	archOutput, err := runAppTool("lipo", "-archs", binary)
	if err != nil {
		return result, errors.New("could not read the bundle architectures")
	}
	archs := strings.Fields(archOutput)
	name := candidate.Token
	if name == "" {
		name = directAppManagedName(identity.ID)
	}
	version := candidate.Version
	if version == "" {
		version = identity.Version
	}
	result = Record{Name: name, BundleName: filepath.Base(appPath), SourceURL: candidate.URL, Version: version, BundleVersion: identity.Version, BundleID: identity.ID, BundleBuild: identity.Build, TeamID: fields["TeamIdentifier"], SignatureSubject: parseCodeSignatureSubject(identityOutput), MinimumOS: identity.MinimumOS, Architectures: archs}
	result.Placement = placement
	if err := verifyAppBundle(appPath, result); err != nil {
		return Record{}, fmt.Errorf("Developer ID bundle verification failed: %w", err)
	}
	result.BundleCDHash, err = bundleCDHash(appPath)
	if err != nil {
		return Record{}, err
	}
	result.BundleDigest, err = appBundleDigest(appPath)
	if err != nil {
		return Record{}, err
	}
	return result, nil
}

func bundleExecutable(path string) string {
	output, err := runAppTool("plutil", "-extract", "CFBundleExecutable", "raw", "-o", "-", filepath.Join(path, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(output)
}

func installCaskApp(token string, local ...SavedApp) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "Homebrew Cask app management is available only on Apple Silicon macOS")
		return 1
	}
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		console.Error("cannot inspect the app directories", err)
		return 1
	}
	unlock, err := lockApps(dir)
	if err != nil {
		console.Error("cannot start the app operation", err)
		return 1
	}
	defer unlock()
	if err := refusePendingAppRestore(dir); err != nil {
		console.Error("cannot continue while an app restore is pending", err)
		return 1
	}
	statePath := filepath.Join(dir, "apps.json")
	state, err := readAppState(statePath)
	if err != nil {
		console.Error("cannot verify the app record", err)
		return 1
	}
	if _, ok := state.Apps[token]; ok {
		fmt.Fprintf(os.Stderr, "%s: already has a management record. It was not overwritten. Check `mug app sync %s`\n", token, token)
		return 1
	}
	if err := state.checkSavedApps(token, "", "", local); err != nil {
		console.Error("Cannot install "+token, err)
		return 1
	}
	index, err := appCaskIndexFetcher()
	if err != nil {
		console.Error("could not verify the signed Homebrew Cask catalog", err)
		return 1
	}
	raw, ok := index[token]
	if !ok {
		fmt.Fprintf(os.Stderr, "%s: token not found in the signed Homebrew Cask catalog\n", token)
		return 1
	}
	macOS, err := appCaskSystemVersion()
	if err != nil {
		console.Error("cannot determine the macOS version", err)
		return 1
	}
	candidate, err := appCaskParser(raw, token, macOS)
	if err != nil {
		console.Error("could not select a safe Cask with a single .app", err)
		return 1
	}
	if err := appSourceURLValidator(candidate.URL); err != nil {
		fmt.Fprintln(os.Stderr, "Cask DMG URL is not a safe HTTPS source. Nothing was downloaded")
		return 1
	}
	if err := state.checkSavedApps(token, filepath.Join(dest, candidate.BundleName), "", local); err != nil {
		console.Error("Cannot install "+token, err)
		return 1
	}
	path, size, err := appCaskDownloader(candidate)
	if err != nil {
		console.Error("could not download the signed Cask DMG", err)
		return 1
	}
	defer os.Remove(path)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != size || size <= 0 || size > maxCaskDMGBytes {
		fmt.Fprintln(os.Stderr, "downloaded DMG is not a regular file or failed size verification")
		return 1
	}
	actualHash, _, err := hashFileSHA256SHA512(path)
	if err != nil || actualHash != strings.ToLower(candidate.SHA256) {
		fmt.Fprintln(os.Stderr, "downloaded DMG SHA-256 does not match the signed Cask metadata")
		return 1
	}
	rec, err := appCaskInspector(path, candidate, actualHash, size)
	if err != nil {
		console.Error("could not verify the single .app or its Developer ID signature", err)
		return 1
	}
	rec.InstalledPath = filepath.Join(dest, rec.BundleName)
	if err := state.checkSavedApps(rec.Name, rec.InstalledPath, rec.BundleID, local); err != nil {
		console.Error("Cannot install "+token, err)
		return 1
	}
	for existingName, existing := range state.Apps {
		if existing.BundleID == rec.BundleID || existing.BundleName == rec.BundleName || filepath.Clean(existing.InstalledPath) == filepath.Clean(rec.InstalledPath) {
			fmt.Fprintf(os.Stderr, "%s: conflicts with managed app %s by bundle ID, name, or install location. The existing record is unchanged\n", token, existingName)
			return 1
		}
	}
	if _, err := os.Lstat(rec.InstalledPath); err == nil {
		fmt.Fprintln(os.Stderr, "install location already contains an item. It will not be overwritten")
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		console.Error("could not verify the install location", err)
		return 1
	}
	running, err := appRunningCode(rec.BundleID)
	if err != nil || running.Found {
		if err != nil {
			console.Error("cannot determine whether an app with the same bundle ID is running", err)
		} else {
			fmt.Fprintf(os.Stderr, "An app with the same bundle ID is running (PID %d). Quit it and try again.\n", running.PID)
		}
		return 1
	}
	metadataHash := sha256.Sum256(raw)
	rec.SourceKind = "homebrew-cask"
	rec.SourceCatalog = "homebrew/cask"
	rec.SourceToken = token
	rec.SourceMetadataSHA256 = hex.EncodeToString(metadataHash[:])
	if !appCaskConfirmer(candidate, rec) {
		fmt.Fprintln(os.Stderr, "confirmation was not received. The app record, Nix root, and install location are unchanged")
		return 1
	}
	cachePath := candidateCachePath(dir, path, rec.DMGSHA256)
	_, cacheStatErr := os.Lstat(cachePath)
	cacheExisted := cacheStatErr == nil
	if err := cacheVerifiedCandidate(dir, path, rec.DMGSHA256); err != nil {
		console.Error("cannot cache the verified DMG", err)
		return 1
	}
	cleanupCache := func() {
		if cacheExisted {
			return
		}
		if info, err := os.Lstat(cachePath); err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			if hash, _, err := hashFileSHA256SHA512(cachePath); err == nil && hash == rec.DMGSHA256 {
				_ = os.Remove(cachePath)
			}
		}
	}
	distribution := Distribution{Name: rec.Name, BundleName: rec.BundleName, Version: rec.Version, DMGURL: rec.SourceURL, DMGSize: rec.DMGSize, DMGSHA256: rec.DMGSHA256, BundleID: rec.BundleID, BundleVersion: rec.BundleVersion, BundleBuild: rec.BundleBuild, Architectures: rec.Architectures, MinimumOS: rec.MinimumOS, SignatureTeamID: rec.TeamID}
	pinned, err := appCaskPinner(dir, roots, distribution, cachePath)
	if err != nil {
		cleanupCache()
		console.Error("could not pin the Cask DMG in Nix", err)
		return 1
	}
	pinned.InstalledPath = rec.InstalledPath
	pinned.SourceKind, pinned.SourceCatalog, pinned.SourceToken, pinned.SourceMetadataSHA256 = rec.SourceKind, rec.SourceCatalog, rec.SourceToken, rec.SourceMetadataSHA256
	pinned.BundleCDHash, pinned.BundleDigest = rec.BundleCDHash, rec.BundleDigest
	state.Apps[token] = pinned
	if err := writeAppState(statePath, state); err != nil {
		removeOwnedAppRoot(roots, pinned)
		cleanupCache()
		console.Error("could not save the Cask management record", err)
		return 1
	}
	if err := materializeApp(pinned, roots, dest); err != nil {
		delete(state.Apps, token)
		if rollbackErr := writeAppState(statePath, state); rollbackErr != nil {
			fmt.Fprintf(os.Stderr, "%s: installation failed and rolling back the management record also failed. Inspect the Nix root and record manually: %v\n", token, rollbackErr)
			return 1
		}
		removeOwnedAppRoot(roots, pinned)
		cleanupCache()
		console.Error("could not install the app. The record and GC root were rolled back", err)
		return 1
	}
	if _, err := appCaskPostInstallVerifier(pinned); err != nil {
		rollbackErr := rollbackUnverifiedAppInstall(statePath, roots, pinned, writeAppState)
		if rollbackErr == nil {
			console.Error("post-install verification failed. The unverified app record and GC root were rolled back", err)
		} else {
			console.Error("post-install verification failed. Could not confirm rollback of the app record or GC root", rollbackErr)
		}
		reportUnverifiedPublishedApp(pinned)
		fmt.Fprintf(os.Stderr, "The verified DMG cache was preserved: %s\n", cachePath)
		return 1
	}
	fmt.Printf("Verified %s %s (%s build %s) and installed it at %s\n", token, pinned.Version, pinned.BundleVersion, pinned.BundleBuild, pinned.InstalledPath)
	return 0
}

func appSourceSummary(rec Record) string {
	if rec.SourceKind == "catalog" {
		return fmt.Sprintf("personal catalog entry (%s, DMG SHA-256 %s)", rec.Name, rec.DMGSHA256)
	}
	if rec.SourceKind == "homebrew-cask" && rec.SourceCatalog == "homebrew/cask" && rec.SourceToken != "" {
		return fmt.Sprintf("Homebrew Cask %s (metadata SHA-256 %s; DMG SHA-256 %s)", rec.SourceToken, rec.SourceMetadataSHA256, rec.DMGSHA256)
	}
	if rec.SourceKind == "direct-local" || rec.SourceKind == "direct-https" {
		return fmt.Sprintf("direct archive (%s, SHA-256 %s)", rec.SourceKind, rec.DMGSHA256)
	}
	return ""
}
