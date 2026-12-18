package macapp

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"nixmug/internal/cask"
	"nixmug/internal/console"
)

var appImportConfirmer = confirmAppImport
var appImportSourcePreparer = prepareImportSource
var appImportPinnedStore = pinVerifiedAppDMG
var appImportStateWriter = writeAppState

func confirmAppImport(path string, rec Record) bool {
	team := rec.TeamID
	if rec.AdHoc {
		team = "none (ad hoc signature, pinned catalog hash)"
	}
	fmt.Printf("Existing .app: %s\nBundle ID: %s\nVersion/build: %s / %s\nSigning team: %s\nArchive source: %s\nArchive SHA-256: %s\nThe archive will be managed in the Nix store for restoration. The existing .app and its settings will not be changed.\n", path, rec.BundleID, rec.BundleVersion, rec.BundleBuild, team, rec.SourceURL, rec.DMGSHA256)
	if intelRecovery(rec) {
		fmt.Println("Intel-only app (x86_64). Launching it on Apple Silicon requires Rosetta. NixMug will not install Rosetta.")
	}
	if source := appSourceSummary(rec); source != "" {
		fmt.Printf("Distribution identity: %s\n", source)
	}
	fmt.Print("Type yes to manage this archive for restoration: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == "yes"
}

type preparedImportSource struct {
	record  Record
	dmg     string
	cleanup func()
}

func resolveImportSource(path string) (string, error) {
	base := filepath.Base(path)
	catalog, err := LoadCatalog()
	if err != nil {
		return "", err
	}
	var matches []string
	for name, d := range catalog {
		if d.BundleName == base {
			matches = append(matches, "catalog:"+name)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return "", errors.New("multiple catalog distribution definitions use this .app name. Specify --from catalog:NAME")
	}
	index, err := appCaskIndexFetcher()
	if err != nil {
		return "", errors.New("cannot identify a unique official distribution. Specify --from cask:TOKEN or a DMG path/URL")
	}
	macOS, err := appCaskSystemVersion()
	if err != nil {
		return "", err
	}
	var tokens []string
	for token, raw := range index {
		candidate, parseErr := appCaskParser(raw, token, macOS)
		if parseErr == nil && candidate.BundleName == base {
			tokens = append(tokens, token)
		}
	}
	sort.Strings(tokens)
	if len(tokens) == 1 {
		return "cask:" + tokens[0], nil
	}
	if len(tokens) > 1 {
		return "", errors.New("multiple signed Cask candidates use this .app name. Specify --from cask:TOKEN")
	}
	return "", errors.New("cannot identify a unique official source. Specify --from cask:TOKEN, catalog:NAME, or a DMG path/URL")
}

func prepareImportSource(spec, installedPath string) (preparedImportSource, error) {
	if strings.HasPrefix(spec, "catalog:") {
		name := strings.TrimPrefix(spec, "catalog:")
		catalog, err := LoadCatalog()
		if err != nil {
			return preparedImportSource{}, err
		}
		d, ok := catalog[name]
		if !ok {
			return preparedImportSource{}, errors.New("no distribution definition exists in your personal catalog")
		}
		var installed *diskIdentity
		if d.FeedURL != "" {
			identity, err := diskBundleIdentity(installedPath)
			if err != nil {
				return preparedImportSource{}, err
			}
			installed = &identity
		}
		return prepareCatalogSource(d, installed)
	}
	if strings.HasPrefix(spec, "cask:") {
		token := strings.TrimPrefix(spec, "cask:")
		index, err := appCaskIndexFetcher()
		if err != nil {
			return preparedImportSource{}, err
		}
		raw, ok := index[token]
		if !ok {
			return preparedImportSource{}, errors.New("token is missing from the signed Cask catalog")
		}
		macOS, err := appCaskSystemVersion()
		if err != nil {
			return preparedImportSource{}, err
		}
		candidate, err := appCaskParser(raw, token, macOS)
		if err != nil {
			return preparedImportSource{}, err
		}
		path, size, err := appCaskDownloader(candidate)
		if err != nil {
			return preparedImportSource{}, err
		}
		cleanup := func() { _ = os.Remove(path) }
		hash, _, err := hashFileSHA256SHA512(path)
		if err != nil {
			cleanup()
			return preparedImportSource{}, err
		}
		rec, err := appCaskInspector(path, candidate, hash, size)
		if err != nil {
			cleanup()
			return preparedImportSource{}, err
		}
		rec.SourceKind, rec.SourceCatalog, rec.SourceToken = "homebrew-cask", "homebrew/cask", token
		sum := sha256.Sum256(raw)
		rec.SourceMetadataSHA256 = hex.EncodeToString(sum[:])
		return preparedImportSource{record: rec, dmg: path, cleanup: cleanup}, nil
	}
	rec, path, cleanup, err := prepareDirectAppSource(spec, "external")
	if err != nil {
		return preparedImportSource{}, err
	}
	return preparedImportSource{record: rec, dmg: path, cleanup: cleanup}, nil
}

func prepareCatalogSource(d Distribution, installed *diskIdentity) (preparedImportSource, error) {
	if err := d.validate(); err != nil {
		return preparedImportSource{}, err
	}
	dir, err := os.MkdirTemp("", "nixmug-catalog-")
	if err != nil {
		return preparedImportSource{}, err
	}
	path := filepath.Join(dir, "source.dmg")
	cleanup := func() { _ = os.RemoveAll(dir) }
	d, err = downloadCatalogDMG(path, d, installed)
	if err != nil {
		cleanup()
		return preparedImportSource{}, err
	}
	// Electron manifests omit the build number. The downloader has
	// verified the published SHA-512. Bind the build from signed code.
	if d.BundleBuild != "" {
		if err := verifyDMGIdentity(path, d); err != nil {
			cleanup()
			return preparedImportSource{}, err
		}
	}
	var candidate Record
	if d.AdHocSignature {
		// Only the personal catalog can pin an ad hoc signed bundle.
		// Verify the exact identity and architectures as on restore.
		candidate = pinnedAppRecord(d, "")
		candidate.BundleCDHash, candidate.BundleDigest, err = appCandidateInspector(path, candidate)
	} else {
		candidate, err = appDirectInspector(path, cask.Candidate{URL: d.DMGURL, Version: d.Version, SHA256: d.DMGSHA256, BundleName: d.BundleName, BundleVersion: d.BundleBuild, BundleShortVersion: d.BundleVersion}, d.DMGSHA256, d.DMGSize, "")
	}
	if err != nil {
		cleanup()
		return preparedImportSource{}, err
	}
	if d.BundleBuild == "" {
		d.BundleBuild = candidate.BundleBuild
		if err := verifyDMGIdentity(path, d); err != nil {
			cleanup()
			return preparedImportSource{}, err
		}
	}
	candidate.Name, candidate.Version, candidate.SourceKind = d.Name, d.Version, "catalog"
	candidate.DMGSHA512 = d.DMGSHA512
	candidate.SparklePublicKey, candidate.SparkleEd25519 = d.SparklePublicKey, d.SparkleEd25519
	if err := importCandidateMatches(candidate, d.BundleName, d.BundleID, d.BundleVersion, d.BundleBuild, d.SignatureTeamID); err != nil {
		cleanup()
		return preparedImportSource{}, err
	}
	return preparedImportSource{record: candidate, dmg: path, cleanup: cleanup}, nil
}

func importCandidateMatches(rec Record, bundleName, bundleID, version, build, teamID string) error {
	if rec.BundleName != bundleName || rec.BundleID != bundleID || rec.BundleVersion != version || rec.BundleBuild != build || rec.TeamID != teamID || rec.BundleCDHash == "" || rec.BundleDigest == "" {
		return errors.New("the distribution .app does not match the existing .app in bundle name, ID, version/build, team, signature hash, or contents")
	}
	return nil
}

func inspectExternalApp(path string, expected Record) error {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("existing .app must be a regular directory, not a symlink")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Clean(resolved) != filepath.Clean(path) {
		return errors.New("refusing existing .app because its resolved path is ambiguous")
	}
	expected.BundleDigest = expected.diskDigest()
	cdhash, digest, err := appBundleInspector(path, expected)
	if err != nil {
		return err
	}
	if !strings.EqualFold(cdhash, expected.BundleCDHash) || digest != expected.BundleDigest {
		return errors.New("the existing .app signed CDHash or full digest does not match the distribution archive")
	}
	return nil
}

// Installation requires the app to be stopped. A read-only import can also
// proceed when the signed process matches the exact executable on disk.
func ensureImportAppStopped(bundleID string) error {
	return checkImportRunningCode(Record{BundleID: bundleID})
}

func checkImportRunningCode(rec Record) error {
	running, err := appRunningCode(rec.BundleID)
	if err != nil {
		return errors.New("cannot determine whether the existing .app is running")
	}
	if running.Found && (rec.AdHoc || rec.TeamID == "" || !runningMatchesRecord(running, rec)) {
		return fmt.Errorf("running app does not match the verified bundle (PID %d)", running.PID)
	}
	return nil
}

func importApp(path, source string, local ...SavedApp) int {
	return importExternal(path, source, nil, local...)
}

// ImportCask lets the CLI show the verified recovery input and the intended
// Homebrew change in one confirmation. Normal app imports remain strict.
func ImportCask(path, source string, confirm func(Record) bool, local ...SavedApp) int {
	return importExternal(path, source, confirm, local...)
}

// WithCaskRecovery keeps the recovery record locked while the caller retires
// the Cask. This also covers retries after a previous config write failed.
func WithCaskRecovery(path string, fn func(Record) error) error {
	_, unlock, err := LockRecords()
	if err != nil {
		return err
	}
	defer unlock()
	records, warnings := InventoryRecords()
	rec, ok := records[path]
	if len(warnings) != 0 || !ok || rec.Placement != "external" || rec.AdHoc || rec.TeamID == "" || rec.BundleCDHash == "" || rec.BundleDigest == "" {
		return errors.New("no verified external app record at the Cask path")
	}
	_, roots, _, err := appStatePaths()
	if err != nil {
		return err
	}
	if target, err := os.Readlink(filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)); err != nil || target != rec.StorePath {
		return errors.New("missing or changed app recovery root")
	}
	if _, _, err := inspectPinnedApp(rec); err != nil {
		return err
	}
	if err := inspectExternalApp(path, rec); err != nil {
		return err
	}
	if err := checkImportRunningCode(rec); err != nil {
		return err
	}
	return fn(rec)
}

// ImportName predicts a registration name for conflict checks only. The
// verified archive still determines the final name before any write.
func ImportName(source, bundleID string) string {
	if kind, name, _ := strings.Cut(source, ":"); kind == "cask" || kind == "catalog" {
		return name
	}
	if bundleID != "" && isDirectAppSource(source) {
		return DirectAppName(bundleID)
	}
	return ""
}

func importExternal(path, source string, confirmCask func(Record) bool, local ...SavedApp) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "app import is available only on Apple Silicon macOS")
		return 1
	}
	path = filepath.Clean(path)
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
		console.Error("import stopped because an app restore is incomplete", err)
		return 1
	}
	statePath := filepath.Join(dir, "apps.json")
	state, err := readAppState(statePath)
	if err != nil {
		console.Error("cannot read Nix records", err)
		return 1
	}
	var bundleID string
	if len(state.Archived)+len(local) != 0 {
		// A local identity is enough to refuse a conflict, never to
		// authorize an import. Some apps only identify themselves later.
		identity, _ := diskBundleIdentity(path)
		bundleID = identity.ID
		if err := state.checkSavedApps("", path, identity.ID, local); err != nil {
			console.Error("Cannot import app", err)
			return 1
		}
	}
	if source == "" {
		source, err = resolveImportSource(path)
		if err != nil {
			console.Error("cannot identify distribution source", err)
			return 1
		}
	}
	if name := ImportName(source, bundleID); name != "" {
		if err := state.checkSavedApps(name, "", "", local); err != nil {
			console.Error("Cannot import app", err)
			return 1
		}
	}
	prepared, err := appImportSourcePreparer(source, path)
	if err != nil {
		console.Error("cannot verify distribution archive", err)
		return 1
	}
	defer prepared.cleanup()
	rec := prepared.record
	if filepath.Base(path) != rec.BundleName {
		fmt.Fprintln(os.Stderr, "specified .app name does not match the verified distribution .app")
		return 1
	}
	rec.InstalledPath, rec.Placement = path, "external"
	if err := state.checkSavedApps(rec.Name, path, rec.BundleID, local); err != nil {
		console.Error("Cannot import app", err)
		return 1
	}
	err = inspectExternalApp(path, rec)
	if err != nil && confirmCask != nil && !rec.AdHoc && rec.TeamID != "" {
		// Homebrew may copy a signed bundle with different read permissions.
		// Keep two strict hashes so both trees can be verified independently.
		_, _, err = inspectCandidateAppDMGWith(prepared.dmg, rec, func(src, hash, digest string) error {
			if !strings.EqualFold(hash, rec.BundleCDHash) || digest != rec.BundleDigest {
				return errors.New("Cask source changed during verification")
			}
			copyDigest, err := bundleCopyDigest(src, true)
			if err != nil {
				return err
			}
			rec.InstalledDigest = copyDigest
			return inspectExternalApp(path, rec)
		})
	}
	if err != nil {
		console.Error("cannot compare existing .app with distribution archive", err)
		return 1
	}
	for key, old := range state.Apps {
		if key == rec.Name || old.BundleID == rec.BundleID || old.BundleName == rec.BundleName || filepath.Clean(old.InstalledPath) == path {
			fmt.Fprintf(os.Stderr, "%s: not registering because it conflicts with Nix record %s\n", rec.Name, key)
			return 1
		}
	}
	if pathWithin(dest, path) {
		fmt.Fprintln(os.Stderr, ".app inside the NixMug install directory cannot be imported")
		return 1
	}
	if err := checkImportRunningCode(rec); err != nil {
		console.Error("import aborted because running code could not be matched", err)
		return 1
	}
	if confirmCask == nil {
		confirmCask = func(r Record) bool { return appImportConfirmer(path, r) }
	}
	if !confirmCask(rec) {
		fmt.Fprintln(os.Stderr, "Confirmation declined. The Nix record and root are unchanged.")
		return 1
	}
	confirmedState, err := readAppState(statePath)
	if err != nil || !reflect.DeepEqual(confirmedState, state) {
		fmt.Fprintln(os.Stderr, "import aborted because the app record changed during confirmation")
		return 1
	}
	if err := inspectExternalApp(path, rec); err != nil {
		console.Error("import aborted because the existing .app changed during confirmation", err)
		return 1
	}
	if err := checkImportRunningCode(rec); err != nil {
		console.Error("import aborted because the running state changed during confirmation", err)
		return 1
	}
	d := appDistributionFromRecord(rec)
	pinned, err := appImportPinnedStore(dir, roots, d, prepared.dmg)
	if err != nil {
		console.Error("cannot pin verified DMG in Nix", err)
		return 1
	}
	if !pinnedMatchesDistribution(pinned, d) {
		cleanupErr := errors.New("pinner returned a record that does not match the distribution definition")
		if pinned.Name == rec.Name && pinned.DMGSHA256 == rec.DMGSHA256 {
			cleanupErr = removeOwnedAppRootChecked(roots, pinned)
		}
		fmt.Fprintf(os.Stderr, "did not save record because pinned Nix result does not match distribution definition (root cleanup: %v)\n", cleanupErr)
		return 1
	}
	pinned.InstalledPath, pinned.Placement = path, "external"
	pinned.InstalledDigest = rec.InstalledDigest
	pinned.SignatureSubject, pinned.BundleCDHash, pinned.BundleDigest = rec.SignatureSubject, rec.BundleCDHash, rec.BundleDigest
	pinned.SourceKind, pinned.SourceCatalog, pinned.SourceToken, pinned.SourceMetadataSHA256 = rec.SourceKind, rec.SourceCatalog, rec.SourceToken, rec.SourceMetadataSHA256
	if err := validateAppRecord(pinned, roots, dest); err != nil {
		cleanupErr := removeOwnedAppRootChecked(roots, pinned)
		fmt.Fprintf(os.Stderr, "did not save record because Nix record is invalid (record: %v, root cleanup: %v)\n", err, cleanupErr)
		return 1
	}
	pinnedHash, pinnedDigest, err := appCandidateInspector(pinned.StorePath, pinned)
	if err != nil || !strings.EqualFold(pinnedHash, rec.BundleCDHash) || pinnedDigest != rec.BundleDigest {
		cleanupErr := removeOwnedAppRootChecked(roots, pinned)
		fmt.Fprintf(os.Stderr, "signed .app in Nix store DMG does not match the verified app. Record not saved (root cleanup: %v)\n", cleanupErr)
		return 1
	}
	if err := inspectExternalApp(path, pinned); err != nil {
		cleanupErr := removeOwnedAppRootChecked(roots, pinned)
		fmt.Fprintf(os.Stderr, "existing .app changed after pinning in Nix. Record not saved (existing .app check: %v, root cleanup: %v)\n", err, cleanupErr)
		return 1
	}
	if err := checkImportRunningCode(rec); err != nil {
		cleanupErr := removeOwnedAppRootChecked(roots, pinned)
		fmt.Fprintf(os.Stderr, "running state changed during confirmation. Record not saved (state: %v, root cleanup: %v)\n", err, cleanupErr)
		return 1
	}
	state.Apps[pinned.Name] = pinned
	if err := appImportStateWriter(statePath, state); err != nil {
		cleanupErr := removeOwnedAppRootChecked(roots, pinned)
		fmt.Fprintf(os.Stderr, "cannot save import record (record: %v, root cleanup: %v)\n", err, cleanupErr)
		return 1
	}
	fmt.Printf("Saved a verified recovery archive for %s  %s. Kept the app in place.\n", pinned.displayName(), pinned.BundleVersion)
	console.Debugf("  Release: %s  Build: %s  App: %s  Archive: %s\n", pinned.Version, pinned.BundleBuild, path, pinned.StorePath)
	return 0
}
