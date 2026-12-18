package macapp

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/userdir"
	"nixmug/internal/versions"
)

var appOfficialFeedFetcher = fetchOfficialAppFeed
var appOfficialDMGFetcher = downloadOfficialAppDMG
var appCandidateInspector = inspectCandidateAppDMG
var appBundleInspector = inspectAppBundleForAdoption
var appPinDistribution = pinVerifiedAppDMG
var appStateWriter = writeAppState
var appStorePathStat = os.Stat
var appTrustedUpdaterSettingsReader = trustedUpdaterSettingsFromPinnedApp

const maxOfficialAppDMGBytes = int64(1 << 30)

func fetchOfficialAppFeed(feedURL string) ([]byte, error) {
	if err := appSourceURLValidator(feedURL); err != nil {
		return nil, errors.New("only public HTTPS feeds are fetched")
	}
	req, err := http.NewRequest(http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := appSourceClientFactory().Do(req)
	if err != nil {
		return nil, errors.New("cannot fetch official feed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("official feed returned HTTP %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxOfficialFeedBytes+1))
	if err != nil || len(data) > maxOfficialFeedBytes {
		return nil, errors.New("cannot safely read official feed")
	}
	return data, nil
}

func downloadOfficialAppDMG(candidate appFeedCandidate, path string) error {
	if appSourceURLValidator(candidate.URL) != nil || candidate.Size <= 0 || candidate.Size > maxOfficialAppDMGBytes || (candidate.SHA512 == "" && candidate.SparkleEd25519 == "") {
		return errors.New("DMG candidate in update feed must include a public HTTPS URL, size, and integrity data")
	}
	req, err := http.NewRequest(http.MethodGet, candidate.URL, nil)
	if err != nil {
		return err
	}
	resp, err := appSourceClientFactory().Do(req)
	if err != nil {
		return errors.New("cannot fetch official DMG candidate")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("official DMG returned HTTP %s", resp.Status)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h256, h512 := sha256.New(), sha512.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h256, h512), io.LimitReader(resp.Body, candidate.Size+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != candidate.Size {
		return errors.New("official DMG candidate size does not match feed")
	}
	if candidate.SHA512 != "" {
		want, err := decodeFeedSHA512(candidate.SHA512)
		if err != nil || hex.EncodeToString(h512.Sum(nil)) != want {
			return errors.New("official DMG candidate SHA-512 does not match feed")
		}
	}
	if candidate.SHA512 == "" && candidate.SparkleEd25519 == "" {
		return errors.New("update DMG has no signature or SHA-512")
	}
	if candidate.SparkleEd25519 != "" {
		key, keyErr := base64.StdEncoding.DecodeString(candidate.SparklePublicKey)
		signature, signatureErr := base64.StdEncoding.DecodeString(candidate.SparkleEd25519)
		message, messageErr := os.ReadFile(path)
		if keyErr != nil || len(key) != ed25519.PublicKeySize || signatureErr != nil || len(signature) != ed25519.SignatureSize || messageErr != nil || !ed25519.Verify(ed25519.PublicKey(key), message, signature) {
			return errors.New("official DMG candidate Sparkle signature does not match")
		}
	}
	return nil
}

func decodeFeedSHA512(encoded string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) != sha512.Size {
		return "", errors.New("invalid SHA-512 format")
	}
	return hex.EncodeToString(data), nil
}

func candidateURLAllowed(raw string) bool {
	return appSourceURLValidator(raw) == nil
}

func inspectCandidateAppDMG(dmgPath string, rec Record) (string, string, error) {
	return inspectCandidateAppDMGWith(dmgPath, rec, nil)
}

func inspectCandidateAppDMGWith(dmgPath string, rec Record, visit func(string, string, string) error) (string, string, error) {
	mount, err := os.MkdirTemp("", "nixmug-adopt-mount-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(mount)
	closeMedia, err := openAppMedia(dmgPath, mount)
	if err != nil {
		return "", "", err
	}
	defer closeMedia()
	entries, err := os.ReadDir(mount)
	if err != nil {
		return "", "", err
	}
	var appPath string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".app") {
			if appPath != "" {
				return "", "", errors.New("DMG contains multiple .app bundles")
			}
			appPath = filepath.Join(mount, entry.Name())
		}
	}
	if appPath == "" || filepath.Base(appPath) != rec.BundleName {
		return "", "", errors.New(".app name in DMG does not match expected name")
	}
	if err := rejectEscapingSymlinks(appPath); err != nil {
		return "", "", err
	}
	cdhash, digest, err := inspectAppBundleForAdoption(appPath, rec)
	if err != nil {
		return "", "", err
	}
	if visit != nil {
		if err := visit(appPath, cdhash, digest); err != nil {
			return "", "", err
		}
	}
	if err := closeMedia(); err != nil {
		return "", "", err
	}
	return cdhash, digest, nil
}

func inspectAppBundleForAdoption(path string, rec Record) (string, string, error) {
	if err := verifyAppBundle(path, rec); err != nil {
		return "", "", err
	}
	cdhash, err := bundleCDHash(path)
	if err != nil {
		return "", "", err
	}
	digest, err := appBundleDigest(path)
	if err != nil {
		return "", "", err
	}
	return cdhash, digest, nil
}

func appBundleDigest(root string) (string, error) {
	return bundleCopyDigest(root, false)
}

// Compute the exact result of a Cask copy that widened owner-only regular
// data files from 0600 to 0644. Neither tree is modified. Never mask execute
// bits, write access, symlink targets, or later changes to the installed copy.
func bundleCopyDigest(root string, caskCopy bool) (string, error) {
	rootInfo, err := os.Lstat(root)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("bundle is not a regular directory")
	}
	if err := rejectEscapingSymlinks(root); err != nil {
		return "", err
	}
	h := sha256.New()
	var paths []string
	err = filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel != "." {
			paths = append(paths, rel)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(paths)
	for _, rel := range paths {
		path := filepath.Join(root, rel)
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		mode := info.Mode()
		if mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
			return "", fmt.Errorf("special permission bits on %s", rel)
		}
		if caskCopy && mode.IsRegular() && mode.Perm() == 0600 {
			mode = 0644
		}
		fmt.Fprintf(h, "%s\x00%#o\x00", filepath.ToSlash(rel), mode.Perm())
		switch {
		case mode.IsDir():
			io.WriteString(h, "dir\x00")
		case mode&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(h, "symlink\x00%s\x00", target)
		case mode.IsRegular():
			fmt.Fprintf(h, "file\x00%d\x00", info.Size())
			f, err := os.Open(path)
			if err != nil {
				return "", err
			}
			_, copyErr := io.Copy(h, f)
			closeErr := f.Close()
			if copyErr != nil {
				return "", copyErr
			}
			if closeErr != nil {
				return "", closeErr
			}
		default:
			return "", fmt.Errorf("unsupported file type inside bundle: %s", rel)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func adoptApp(name string) int {
	return adoptRelease(name, "", nil)
}

// AdoptChanged only records an upgrade from the same recovery generation
// that the batch preview inspected. The normal per-app lock still applies.
func AdoptChanged(old Record) int { return adoptRelease(old.Name, "", &old) }

func adoptRelease(name, source string, expected *Record) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "app management is available only on Apple Silicon macOS")
		return 1
	}
	catalog, err := LoadCatalog()
	if err != nil {
		console.Error("cannot read app definitions", err)
		return 1
	}
	base, ok := catalog[name]
	catalogFeed := ok && base.FeedURL != ""
	if catalogFeed {
		if err := base.validate(); err != nil {
			console.Error("catalog distribution definition is invalid", err)
			return 1
		}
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
		console.Error("adoption stopped because an app restore is incomplete", err)
		return 1
	}
	statePath := filepath.Join(dir, "apps.json")
	state, err := readAppState(statePath)
	if err != nil {
		console.Error("cannot read app records", err)
		return 1
	}
	old, ok := state.Apps[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "%s: no existing Nix record\n", name)
		return 1
	}
	if !catalogFeed {
		base = appDistributionFromRecord(old)
	}
	if err := validateAppRecord(old, roots, dest); err != nil {
		console.Error("cannot verify existing Nix record", err)
		return 1
	}
	oldRoot := filepath.Join(roots, old.Name+"-"+old.DMGSHA256)
	rootTarget, err := os.Readlink(oldRoot)
	if err != nil || rootTarget != old.StorePath {
		fmt.Fprintln(os.Stderr, "current restore root does not match the Nix record. State is unchanged.")
		return 1
	}
	if _, err := appStorePathStat(old.StorePath); err != nil {
		fmt.Fprintln(os.Stderr, "current restore DMG is missing from the Nix store. Adoption aborted.")
		return 1
	}
	if catalogFeed && (old.BundleID != base.BundleID || old.BundleName != base.BundleName || old.TeamID != base.SignatureTeamID || old.SparklePublicKey != base.SparklePublicKey) {
		fmt.Fprintln(os.Stderr, "identifiers in the existing record and catalog distribution definition do not match")
		return 1
	}
	if _, err := os.Lstat(old.InstalledPath); err != nil {
		console.Error("cannot inspect managed on-disk version", err)
		return 1
	}
	running, err := appRunningCode(old.BundleID)
	if err != nil {
		console.Error("cannot inspect running code", err)
		return 1
	}
	if running.Found && (filepath.Clean(running.BundlePath) != filepath.Clean(old.InstalledPath) || running.Identifier != old.BundleID) {
		fmt.Fprintln(os.Stderr, "cannot adopt the update without matching the running app to the app on disk")
		return 1
	}
	diskIdentity, err := diskBundleIdentity(old.InstalledPath)
	if err != nil {
		console.Error("cannot inspect on-disk identity", err)
		return 1
	}
	if diskIdentity.ID != old.BundleID || diskIdentity.Version == "" || diskIdentity.Build == "" {
		fmt.Fprintln(os.Stderr, "cannot inspect on-disk identity")
		return 1
	}
	if expected != nil && (old.DMGSHA256 != expected.DMGSHA256 || old.InstalledPath != expected.InstalledPath || versions.UpdateStatus(old.BundleVersion, old.BundleBuild, diskIdentity.Version, diskIdentity.Build) != "available") {
		fmt.Fprintln(os.Stderr, "skipping changed, older or incomparable release")
		return 1
	}
	dynamic := base
	dynamic.Version, dynamic.BundleVersion, dynamic.BundleBuild, dynamic.MinimumOS = diskIdentity.Version, diskIdentity.Version, diskIdentity.Build, diskIdentity.MinimumOS
	diskRecord := old
	diskRecord.Version, diskRecord.BundleVersion, diskRecord.BundleBuild, diskRecord.MinimumOS = diskIdentity.Version, diskIdentity.Version, diskIdentity.Build, diskIdentity.MinimumOS
	diskRecord.BundleCDHash, diskRecord.BundleDigest = "", ""
	diskHash, diskDigest, err := appBundleInspector(old.InstalledPath, diskRecord)
	if err != nil {
		console.Error("cannot verify on-disk bundle", err)
		return 1
	}
	if diskIdentity.Version == old.BundleVersion && diskIdentity.Build == old.BundleBuild {
		oldCDHash, oldDigest, err := appCandidateInspector(old.StorePath, old)
		matches := diskDigest == oldDigest && (old.BundleDigest == "" || old.BundleDigest == diskDigest)
		if old.InstalledDigest != "" {
			matches = diskDigest == old.InstalledDigest && oldDigest == old.BundleDigest
		}
		if err == nil && old.BundleCDHash != "" && strings.EqualFold(diskHash, old.BundleCDHash) && strings.EqualFold(oldCDHash, old.BundleCDHash) && matches {
			fmt.Printf("%s: on-disk version already matches the Nix restore record. No changes were made.\n", name)
			return 0
		}
		fmt.Fprintln(os.Stderr, "cannot adopt an app with different contents and the same version and build")
		return 1
	}
	settings := base.updater()
	var newRec Record
	var tmpPath string
	if !catalogFeed {
		settings, err = appTrustedUpdaterSettingsReader(old)
		if err != nil && !errors.Is(err, ErrNoUpdateFeed) {
			console.Error("cannot inspect update feed for trusted app", err)
			return 1
		}
	}
	if errors.Is(err, ErrNoUpdateFeed) {
		var cleanup func()
		newRec, tmpPath, cleanup, err = exactRelease(old, diskIdentity, source)
		if err != nil {
			console.Error("cannot verify publisher archive", err)
			return 1
		}
		defer cleanup()
		dynamic = appDistributionFromRecord(newRec)
	} else {
		if source != "" {
			fmt.Fprintln(os.Stderr, "A trusted feed is configured. Omit --from to verify that feed.")
			return 1
		}
		feed, err := appOfficialFeedFetcher(settings.FeedURL)
		if err != nil {
			console.Error("cannot fetch official feed", err)
			return 1
		}
		var candidate appFeedCandidate
		if catalogFeed {
			candidate, err = base.catalogArtifact(diskIdentity.Version, diskIdentity.Build, feed)
		} else {
			candidate, err = settings.artifact(diskIdentity.Version, diskIdentity.Build, feed)
		}
		if err != nil {
			console.Error("trusted feed has no verifiable DMG for the on-disk version", err)
			return 1
		}
		tmp, err := os.CreateTemp("", "nixmug-adopt-*.dmg")
		if err != nil {
			console.Error("cannot prepare temporary DMG", err)
			return 1
		}
		tmpPath = tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		defer os.Remove(tmpPath)
		if err := appOfficialDMGFetcher(candidate, tmpPath); err != nil {
			console.Error("cannot fetch or verify official DMG", err)
			return 1
		}
		info, err := os.Stat(tmpPath)
		if err != nil || info.Size() != candidate.Size {
			fmt.Fprintln(os.Stderr, "cannot verify downloaded DMG size")
			return 1
		}
		hash, sha512hex, err := hashFileSHA256SHA512(tmpPath)
		if err != nil {
			console.Error("cannot calculate downloaded DMG hash", err)
			return 1
		}
		if !catalogFeed {
			dynamic = appDistributionFromRecord(old)
			dynamic.SourceKind = settings.Kind + "-update"
			dynamic.Version, dynamic.BundleVersion, dynamic.BundleBuild, dynamic.MinimumOS = diskIdentity.Version, diskIdentity.Version, diskIdentity.Build, diskIdentity.MinimumOS
		}
		dynamic.DMGURL, dynamic.DMGSize, dynamic.DMGSHA256 = candidate.URL, candidate.Size, hash
		dynamic.DMGSHA512 = sha512hex
		dynamic.SparklePublicKey, dynamic.SparkleEd25519 = candidate.SparklePublicKey, candidate.SparkleEd25519
		if err := verifyDMGIdentity(tmpPath, dynamic); err != nil {
			console.Error("cannot verify candidate DMG signature or hash", err)
			return 1
		}
		newRec = Record{Name: name, BundleName: old.BundleName, SourceURL: candidate.URL, Version: diskIdentity.Version, BundleVersion: diskIdentity.Version, BundleBuild: diskIdentity.Build, BundleID: old.BundleID, TeamID: old.TeamID, SignatureSubject: old.SignatureSubject, AdHoc: old.AdHoc, MinimumOS: diskIdentity.MinimumOS, Architectures: append([]string(nil), old.Architectures...), DMGSHA256: hash, DMGSHA512: sha512hex, SparklePublicKey: candidate.SparklePublicKey, SparkleEd25519: candidate.SparkleEd25519, DMGSize: candidate.Size, InstalledPath: old.InstalledPath, SourceKind: dynamic.SourceKind}
		if !catalogFeed && settings.Kind == "sparkle" {
			requireSigned := settings.RequireSignedFeed
			newRec.SparkleRequireSignedFeed = &requireSigned
		}
		if catalogFeed {
			newRec.SourceKind, newRec.SparklePublicKey = old.SourceKind, base.SparklePublicKey
			if newRec.SourceKind == "direct-local" {
				newRec.SourceKind = "direct-https"
			}
			newRec.SparkleRequireSignedFeed = old.SparkleRequireSignedFeed
		}
	}
	newRec.Placement = old.Placement
	newRec.extraFields = old.extraFields
	newRec.BundleCDHash = diskHash
	candidateCDHash, candidateDigest, err := appCandidateInspector(tmpPath, newRec)
	if err != nil {
		console.Error("cannot verify bundle in DMG", err)
		return 1
	}
	if !strings.EqualFold(diskHash, candidateCDHash) || diskDigest != candidateDigest {
		fmt.Fprintln(os.Stderr, "bundle in DMG does not exactly match the on-disk version")
		return 1
	}
	newRec.BundleDigest = candidateDigest
	currentHash, currentDigest, err := appBundleInspector(old.InstalledPath, newRec)
	if err != nil || !strings.EqualFold(currentHash, diskHash) || currentDigest != diskDigest {
		fmt.Fprintln(os.Stderr, "on-disk version changed during verification. Nix record and restore root are unchanged.")
		return 1
	}
	var pinned Record
	retained := old.archive(dynamic.DMGSHA256)
	reusing := retained != nil
	if reusing {
		pinned, err = appRestorePin(dir, roots, *retained)
	} else {
		pinned, err = appPinDistribution(dir, roots, dynamic, tmpPath)
	}
	if err != nil {
		console.Error("cannot pin official DMG", err)
		return 1
	}
	committed := false
	defer func() {
		if !committed && (!reusing || pinned.StorePath != retained.StorePath) {
			removeOwnedAppRoot(roots, pinned)
		}
	}()
	if reusing {
		if err := appRestoreDMGVerifier(pinned.StorePath, dynamic); err != nil {
			console.Error("cannot reverify the previous restore DMG", err)
			return 1
		}
		pinned = pinnedAppRecord(dynamic, pinned.StorePath)
	}
	if !pinnedMatchesDistribution(pinned, dynamic) {
		fmt.Fprintln(os.Stderr, "pinned Nix result does not match verified distribution data. Previous Nix record is unchanged.")
		return 1
	}
	postPinHash, postPinDigest, postPinErr := appBundleInspector(old.InstalledPath, newRec)
	if postPinErr != nil || !strings.EqualFold(postPinHash, diskHash) || postPinDigest != diskDigest {
		fmt.Fprintln(os.Stderr, "on-disk version changed while pinning in Nix. Previous record and restore root are unchanged.")
		return 1
	}
	pinned.InstalledPath, pinned.Placement, pinned.BundleCDHash = old.InstalledPath, old.Placement, diskHash
	pinned.BundleDigest = candidateDigest
	pinned.SignatureSubject = newRec.SignatureSubject
	// The new archive has its own validation rules. Keep the original
	// registration without attributing new bytes to stale Cask metadata.
	pinned.SourceKind, pinned.SourceToken = newRec.SourceKind, old.SourceToken
	if old.SourceKind == "catalog" || old.SourceCatalog == "personal" {
		pinned.SourceCatalog = "personal"
	}
	pinned.SparkleRequireSignedFeed = newRec.SparkleRequireSignedFeed
	pinned.extraFields = old.extraFields
	pinned.Previous = old.historyExcept(pinned.DMGSHA256)
	if err := validateAppRecord(pinned, roots, dest); err != nil {
		console.Error("Kept the previous app history", err)
		return 1
	}
	state.Apps[name] = pinned
	if err := appStateWriter(statePath, state); err != nil {
		state.Apps[name] = old
		console.Error("could not save adopted version. Previous Nix record and restore root are unchanged.", err)
		return 1
	}
	committed = true
	if err := releaseAppRoots(roots, &old, &pinned); err != nil {
		console.Error("Saved the new restore version but could not release all expired archives", err)
		return 1
	}
	if running.Found {
		fmt.Printf("adopted %s %s as the restore version. Running process (PID %d) continues with its current code, launches from now on use the on-disk version.\n", name, diskIdentity.Version, running.PID)
	} else {
		fmt.Printf("verified and adopted %s %s as the restore version\n", name, diskIdentity.Version)
	}
	return 0
}

func pinnedMatchesDistribution(rec Record, d Distribution) bool {
	return rec.Name == d.Name && rec.BundleName == d.BundleName && rec.SourceURL == d.DMGURL && rec.Version == d.Version && rec.BundleVersion == d.BundleVersion && rec.BundleID == d.BundleID && rec.BundleBuild == d.BundleBuild && rec.TeamID == d.SignatureTeamID && rec.AdHoc == d.AdHocSignature && rec.MinimumOS == d.MinimumOS && strings.Join(rec.Architectures, "\x00") == strings.Join(d.Architectures, "\x00") && rec.DMGSHA256 == d.DMGSHA256 && rec.DMGSHA512 == d.DMGSHA512 && rec.SparklePublicKey == d.SparklePublicKey && rec.SparkleEd25519 == d.SparkleEd25519 && rec.DMGSize == d.DMGSize && filepath.IsAbs(rec.StorePath) && strings.HasPrefix(filepath.Clean(rec.StorePath), "/nix/store/")
}

type diskIdentity struct{ ID, Version, Build, MinimumOS string }

func diskBundleIdentity(path string) (diskIdentity, error) {
	if err := rejectEscapingSymlinks(path); err != nil {
		return diskIdentity{}, err
	}
	return readBundleIdentity(path)
}

func readBundleIdentity(path string) (diskIdentity, error) {
	data, err := runAppTool("plutil", "-convert", "json", "-o", "-", filepath.Join(path, "Contents", "Info.plist"))
	if err != nil {
		return diskIdentity{}, err
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		return diskIdentity{}, err
	}
	str := func(key string) string { value, _ := p[key].(string); return value }
	out := diskIdentity{ID: str("CFBundleIdentifier"), Version: str("CFBundleShortVersionString"), Build: str("CFBundleVersion"), MinimumOS: str("LSMinimumSystemVersion")}
	if out.ID == "" || out.Version == "" || out.Build == "" || out.MinimumOS == "" {
		return diskIdentity{}, errors.New("bundle identity is incomplete")
	}
	return out, nil
}

func hashFileSHA256SHA512(path string) (string, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	h, h512 := sha256.New(), sha512.New()
	if _, err := io.Copy(io.MultiWriter(h, h512), f); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(h.Sum(nil)), hex.EncodeToString(h512.Sum(nil)), nil
}

func candidateCachePath(dir, source, sha string) string {
	return filepath.Join(dir, "downloads", sha+mediaExtension(source))
}

func cacheVerifiedCandidate(dir, source, sha string) error {
	downloads := filepath.Join(dir, "downloads")
	if err := userdir.EnsureChain(os.Getenv("HOME"), downloads, 0700); err != nil {
		return err
	}
	if err := userdir.VerifyDirectory(downloads, true); err != nil {
		return err
	}
	target := candidateCachePath(dir, source, sha)
	if _, err := os.Lstat(target); err == nil {
		info, statErr := os.Lstat(target)
		if statErr != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("existing DMG cache is not a regular file")
		}
		actual, _, hashErr := hashFileSHA256SHA512(target)
		if hashErr != nil || actual != sha {
			return errors.New("existing DMG cache SHA-256 does not match")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(downloads, ".adopt-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		f.Close()
		return err
	}
	_, copyErr := io.Copy(f, in)
	in.Close()
	if copyErr != nil {
		f.Close()
		return copyErr
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	actual, _, err := hashFileSHA256SHA512(tmp)
	if err != nil || actual != sha {
		return errors.New("DMG SHA-256 changed after staging")
	}
	if err := os.Link(tmp, target); err != nil {
		return err
	}
	return nil
}
