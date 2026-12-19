package macapp

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"nixmug/internal/cask"
	"nixmug/internal/console"
)

const maxDirectDMGBytes = int64(2 << 30)

var appDirectInspector = inspectSignedDMG
var appDirectHTTPClientFactory = newAppSourceHTTPClient
var appDirectConfirmer = confirmDirectAppInstall
var appDirectPinner = pinVerifiedAppDMG
var appDirectStateWriter = writeAppState
var appDirectMaterializer = materializeApp
var appDirectInstalledVerifier = verifiedInstalledCDHash

func isDirectAppSource(value string) bool {
	return strings.HasPrefix(value, "https://") || strings.HasSuffix(strings.ToLower(value), ".dmg") || strings.HasSuffix(strings.ToLower(value), ".zip")
}

// DirectAppName is the registration name derived from an archive's bundle ID.
func DirectAppName(bundleID string) string {
	name := "direct-" + strings.ReplaceAll(strings.ToLower(bundleID), ".", "-")
	if !validAppName(name) {
		return "direct-app"
	}
	return name
}

func localDMGQuarantineOrigin(path string) (string, error) {
	if path == "" {
		return "", errors.New("local DMG path is empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", errors.New("cannot resolve local DMG path")
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("only regular DMG or ZIP files are allowed")
	}
	return (&url.URL{Scheme: "file", Path: abs}).String(), nil
}

// CheckArchiveSource checks the path or URL for a local-only preview.
// The apply step must still verify the archive and the installed app.
func CheckArchiveSource(source string) error {
	if strings.HasPrefix(source, "https://") {
		return validateAppSourceURL(source)
	}
	if !isDirectAppSource(source) {
		return errors.New("expected a DMG or ZIP file")
	}
	_, err := localDMGQuarantineOrigin(source)
	return err
}

func validateLocalDMGOrigin(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Scheme != "file" || u.Host != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !filepath.IsAbs(u.Path) || filepath.Clean(u.Path) != u.Path {
		return errors.New("local DMG origin is invalid")
	}
	return nil
}

// prepareDirectAppSource snapshots the requested bytes and verifies their DMG
// and signed app identity. It does not alter app records, GC roots, or install
// destinations, so callers such as a future review flow can reuse it safely.
func prepareDirectAppSource(source, placement string) (Record, string, func(), error) {
	return prepareCheckedSource(source, placement, "")
}

func prepareCheckedSource(source, placement, expectedHash string) (Record, string, func(), error) {
	var rec Record
	tempDir, err := os.MkdirTemp("", "nixmug-direct-dmg-")
	if err != nil {
		return rec, "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(tempDir) }
	if err := os.Chmod(tempDir, 0700); err != nil {
		cleanup()
		return rec, "", nil, err
	}
	stage := filepath.Join(tempDir, "source"+mediaExtension(source))
	var origin, kind string
	if strings.HasPrefix(source, "https://") {
		if err := appSourceURLValidator(source); err != nil {
			cleanup()
			return rec, "", nil, errors.New("direct HTTPS URL is not allowed")
		}
		origin, kind = source, "direct-https"
		if err := fetchDirectMedia(stage, source); err != nil {
			cleanup()
			return rec, "", nil, err
		}
	} else {
		origin, err = localDMGQuarantineOrigin(source)
		if err != nil {
			cleanup()
			return rec, "", nil, err
		}
		kind = "direct-local"
		if err := snapshotLocalDMG(stage, source); err != nil {
			cleanup()
			return rec, "", nil, err
		}
	}
	info, err := os.Lstat(stage)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() <= 0 || info.Size() > maxDirectDMGBytes {
		cleanup()
		return rec, "", nil, errors.New("cannot verify regular DMG file or size")
	}
	h := sha256.New()
	f, err := os.Open(stage)
	if err != nil {
		cleanup()
		return rec, "", nil, err
	}
	_, hashErr := io.Copy(h, f)
	closeErr := f.Close()
	if hashErr != nil || closeErr != nil {
		cleanup()
		return rec, "", nil, errors.New("cannot compute DMG SHA-256")
	}
	sha := hex.EncodeToString(h.Sum(nil))
	if expectedHash != "" && expectedHash != sha {
		cleanup()
		return rec, "", nil, errors.New("recovery archive checksum mismatch")
	}
	candidate := cask.Candidate{URL: origin}
	inspected, err := appDirectInspector(stage, candidate, sha, info.Size(), placement)
	if err != nil {
		cleanup()
		return rec, "", nil, err
	}
	if !validAppName(inspected.Name) || !reverseDNS.MatchString(inspected.BundleID) || inspected.TeamID == "" || inspected.SignatureSubject == "" || inspected.AdHoc || inspected.BundleCDHash == "" || inspected.BundleDigest == "" {
		cleanup()
		return rec, "", nil, errors.New("cannot verify the app's Developer ID signature")
	}
	inspected.SourceURL, inspected.SourceKind = origin, kind
	return inspected, stage, cleanup, nil
}

func snapshotLocalDMG(destination, source string) error {
	return snapshotLocalMedia(destination, source)
}

func snapshotLocalMedia(destination, source string) error {
	abs, err := filepath.Abs(source)
	if err != nil {
		return errors.New("cannot resolve local file path")
	}
	before, err := os.Lstat(abs)
	if err != nil || !before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0 || before.Size() <= 0 || before.Size() > maxDirectDMGBytes {
		return errors.New("only regular files are allowed")
	}
	fd, err := syscall.Open(abs, syscall.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return errors.New("cannot safely open local file")
	}
	sourceFile := os.NewFile(uintptr(fd), abs)
	defer sourceFile.Close()
	opened, err := sourceFile.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return errors.New("local file changed during verification")
	}
	target, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(target, io.LimitReader(sourceFile, maxDirectDMGBytes+1))
	closeErr := target.Close()
	afterOpen, statErr := sourceFile.Stat()
	afterPath, pathErr := os.Lstat(abs)
	if copyErr != nil || closeErr != nil || statErr != nil || pathErr != nil || n != opened.Size() || n > maxDirectDMGBytes || afterOpen.Size() != opened.Size() || !afterOpen.ModTime().Equal(opened.ModTime()) || !os.SameFile(opened, afterOpen) || !os.SameFile(opened, afterPath) || afterPath.Size() != opened.Size() || !afterPath.ModTime().Equal(opened.ModTime()) {
		return errors.New("file changed while being snapshotted")
	}
	return nil
}

func fetchDirectMedia(destination, source string) error {
	req, err := http.NewRequest(http.MethodGet, source, nil)
	if err != nil {
		return errors.New("cannot create HTTPS download request")
	}
	resp, err := appDirectHTTPClientFactory().Do(req)
	if err != nil {
		return errors.New("cannot fetch HTTPS media")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTPS download source returned HTTP %s", resp.Status)
	}
	f, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxDirectDMGBytes+1))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || n <= 0 || n > maxDirectDMGBytes {
		return errors.New("received HTTPS download size is out of range")
	}
	return nil
}

func confirmDirectAppInstall(rec Record) bool {
	originType := "Direct HTTPS (outside your personal catalog)"
	if rec.SourceKind == "direct-local" {
		originType = "Local archive (outside your personal catalog)"
	}
	fmt.Printf("Managed name: %s\nApp name: %s\nBundle ID: %s\nVersion/build: %s / %s\nSigning identity: %s (Team %s)\nSource: %s — %s\nArchive SHA-256: %s (%d bytes)\nNix storage: pin the SHA-256-verified archive and create a GC root\nInstall path: %s\n", rec.Name, rec.BundleName, rec.BundleID, rec.BundleVersion, rec.BundleBuild, rec.SignatureSubject, rec.TeamID, originType, rec.SourceURL, rec.DMGSHA256, rec.DMGSize, rec.InstalledPath)
	fmt.Print("Type yes to pin this verified app in Nix and install a new copy: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == "yes"
}

func installDirectApp(source string, local ...SavedApp) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "app management is available only on Apple Silicon macOS")
		return 1
	}
	rec, stage, cleanup, err := prepareDirectAppSource(source, "")
	if err != nil {
		console.Error("cannot verify specified DMG", err)
		return 1
	}
	defer cleanup()
	return installPreparedApp(rec, stage, appDirectConfirmer, local...)
}

// RestoreArchive checks the exact bytes before mounting or extracting them.
// The caller reviews the inspected identity and decides whether to publish.
func RestoreArchive(path, name, hash string, review func(Record) (bool, error)) error {
	if !filepath.IsAbs(path) || !validAppName(name) || !sha256Hex.MatchString(hash) {
		return errors.New("invalid recovery archive")
	}
	rec, stage, cleanup, err := prepareCheckedSource(path, "", hash)
	if err != nil {
		return err
	}
	defer cleanup()
	rec.Name = name
	apply, err := review(rec)
	if err != nil || !apply {
		return err
	}
	if installPreparedApp(rec, stage, nil) != 0 {
		return errors.New("could not install the verified archive")
	}
	return nil
}

func installPreparedApp(rec Record, stage string, confirm func(Record) bool, local ...SavedApp) int {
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
	rec.InstalledPath = filepath.Join(dest, rec.BundleName)
	if err := state.checkSavedApps(rec.Name, rec.InstalledPath, rec.BundleID, local); err != nil {
		console.Error("Cannot install "+rec.Name, err)
		return 1
	}
	for existingName, existing := range state.Apps {
		if existingName == rec.Name || existing.BundleID == rec.BundleID || existing.BundleName == rec.BundleName || filepath.Clean(existing.InstalledPath) == filepath.Clean(rec.InstalledPath) {
			fmt.Fprintf(os.Stderr, "%s: name, bundle ID, or install path conflicts with managed app %s. The existing Nix record was preserved.\n", rec.Name, existingName)
			return 1
		}
	}
	if _, err := os.Lstat(filepath.Join(dest, rec.BundleName)); err == nil {
		fmt.Fprintln(os.Stderr, "Install path already exists. Refusing to overwrite it.")
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		console.Error("cannot inspect the install location", err)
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
	if confirm != nil && !confirm(rec) {
		fmt.Fprintln(os.Stderr, "No changes were made to the Nix record, GC root, or install path because consent was not given.")
		return 1
	}
	cachePath := candidateCachePath(dir, stage, rec.DMGSHA256)
	_, cacheStatErr := os.Lstat(cachePath)
	cacheExisted := cacheStatErr == nil
	if err := cacheVerifiedCandidate(dir, stage, rec.DMGSHA256); err != nil {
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
	d := Distribution{Name: rec.Name, BundleName: rec.BundleName, Version: rec.Version, DMGURL: rec.SourceURL, DMGSize: rec.DMGSize, DMGSHA256: rec.DMGSHA256, BundleID: rec.BundleID, BundleVersion: rec.BundleVersion, BundleBuild: rec.BundleBuild, Architectures: rec.Architectures, MinimumOS: rec.MinimumOS, SignatureTeamID: rec.TeamID, SourceKind: rec.SourceKind}
	pinned, err := appDirectPinner(dir, roots, d, cachePath)
	if err != nil {
		cleanupCache()
		console.Error("cannot pin specified DMG in Nix", err)
		return 1
	}
	pinned.InstalledPath = rec.InstalledPath
	pinned.SourceKind = rec.SourceKind
	pinned.SignatureSubject = rec.SignatureSubject
	pinned.BundleCDHash, pinned.BundleDigest = rec.BundleCDHash, rec.BundleDigest
	state.Apps[pinned.Name] = pinned
	if err := appDirectStateWriter(statePath, state); err != nil {
		removeOwnedAppRoot(roots, pinned)
		cleanupCache()
		console.Error("cannot save Nix record", err)
		return 1
	}
	if err := appDirectMaterializer(pinned, roots, dest); err != nil {
		delete(state.Apps, pinned.Name)
		if rollbackErr := appDirectStateWriter(statePath, state); rollbackErr != nil {
			fmt.Fprintf(os.Stderr, "%s: installation failed and the Nix record rollback also failed. Check the Nix root and Nix record: %v\n", pinned.Name, rollbackErr)
			return 1
		}
		removeOwnedAppRoot(roots, pinned)
		cleanupCache()
		console.Error("app installation failed. The Nix record and GC root were rolled back", err)
		return 1
	}
	if _, err := appDirectInstalledVerifier(pinned); err != nil {
		rollbackErr := rollbackUnverifiedAppInstall(statePath, roots, pinned, appDirectStateWriter)
		if rollbackErr == nil {
			console.Error("post-install verification failed. The unverified app record and GC root were rolled back", err)
		} else {
			console.Error("post-install verification failed. Could not confirm rollback of the app record or GC root", rollbackErr)
		}
		reportUnverifiedPublishedApp(pinned)
		fmt.Fprintf(os.Stderr, "The verified DMG cache was preserved: %s\n", cachePath)
		return 1
	}
	fmt.Printf("Verified %s %s (build %s) and installed it at %s\n", pinned.Name, pinned.BundleVersion, pinned.BundleBuild, pinned.InstalledPath)
	return 0
}
