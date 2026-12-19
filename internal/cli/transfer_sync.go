package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"nixmug/internal/backup"
	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/macos"
	"nixmug/internal/nix"
	"nixmug/internal/userdir"
)

func restoreTransferCommand(args []string) int {
	if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return console.UsageError(transferHelp)
	}
	preview, shadow := false, false
	verify := ""
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--verify" && verify == "" && i+1 < len(args) && backup.ValidID(args[i+1]):
			i++
			verify = args[i]
		case arg == "--dry-run" && !preview:
			preview = true
		case arg == "--allow-shadow" && !shadow:
			shadow = true
		default:
			return console.UsageError(transferHelp)
		}
	}
	paths, err := pathsForUser()
	if err == nil {
		err = restoreTransfer(paths, args[0], preview, shadow, verify)
	}
	if err != nil {
		console.Error("Cannot restore transfer", err)
		return 1
	}
	return 0
}

type transfer struct {
	transferManifest
	state         lockState
	config        []byte
	verifiedMedia []byte
}

// A portable lock contains only current outputs, never a user's old links,
// migration paths, mutable local sources or nested rollback history.
func (t *transfer) load(dir, expectedDigest string) error {
	raw, err := readTransferFile(dir, "transfer.json", 16<<20)
	if err != nil {
		return err
	}
	if expectedDigest != "" && digestBytes(raw) != expectedDigest {
		return errors.New("manifest does not match the digest from the source Mac")
	}
	if err := decodeTransfer(raw, &t.transferManifest); err != nil {
		return err
	}
	if t.Version != transferVersion || t.Platform != runtime.GOOS+"-"+runtime.GOARCH {
		return errors.New("unsupported transfer version or platform")
	}
	if t.CacheKey != "" && (!validTransferKey(t.CacheKey) || t.CacheHash == "") {
		return errors.New("invalid transfer signing key")
	}
	if t.CacheKey != "" && expectedDigest == "" {
		fmt.Println("Local signatures require --verify with the digest saved separately on the source Mac. This run uses only the existing Nix trust settings.")
		t.CacheKey = ""
	}
	if expectedDigest != "" {
		fmt.Println("Source manifest digest verified.")
	}
	lock, err := readTransferFile(dir, "nixmug.lock", 16<<20)
	if err != nil || digestBytes(lock) != t.LockHash {
		return errors.New("portable lock missing or damaged")
	}
	if err := decodeTransfer(lock, &t.state); err != nil {
		return err
	}
	if err := validateState(t.state); err != nil {
		return err
	}
	if t.state.Version != lockVersion {
		return errors.New("unsupported portable lock")
	}
	for name, r := range t.state.Packages {
		if !storePathPattern.MatchString(r.Output) || r.Root != name+"-"+r.Revision || r.Previous != nil || r.Migration != nil || strings.HasPrefix(r.Source, "path:") || len(r.Commands) == 0 {
			return fmt.Errorf("non-portable record for %s", name)
		}
	}
	config, err := readTransferFile(dir, "config.toml", maxConfigSize)
	if err != nil || digestBytes(config) != t.ConfigHash {
		return errors.New("portable configuration missing or damaged")
	}
	cfg, err := parseConfig(config)
	if err != nil {
		return err
	}
	// Require precisely the portable declarations. Do not activate arbitrary
	// settings from a transfer, even if its hashes have been recomputed.
	expected, err := transferConfig(t.state, cfg, t.Compact)
	if err != nil || !bytes.Equal(expected, config) {
		return errors.New("configuration differs from portable lock")
	}
	t.config = config
	if err := t.Media.validateRequests(); err != nil {
		return err
	}
	hasOptions := t.Media.present() || t.Media.RefreshApps
	if t.Compact && hasOptions {
		return errors.New("unexpected recovery files in lock-only transfer")
	}
	if expectedDigest != "" && !t.Compact {
		// Keep the verified manifest in private state, separate from the
		// recovery files. Never infer permission from a loose .app or DMG.
		t.verifiedMedia = raw
		t.config, err = t.Media.verifiedConfig(cfg)
		if err != nil {
			return err
		}
	}
	if !t.Compact && len(t.state.Packages) > 0 {
		sum, err := cacheDigest(dir)
		if err != nil {
			return err
		}
		if sum != t.CacheHash {
			return errors.New("Nix cache checksum mismatch")
		}
	} else if t.CacheHash != "" {
		return errors.New("unexpected Nix cache")
	}
	return nil
}

// Only sync --from --verify writes this private record. A loose recovery
// directory never authorizes commands, app restoration or login settings.
func verifiedRecovery(paths userPaths) (transferMedia, error) {
	home, err := filepath.EvalSymlinks(paths.Home)
	if err != nil {
		return transferMedia{}, err
	}
	dir := filepath.Join(home, ".local", "share", stateDirName)
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir || userdir.VerifyDirectory(dir, true) != nil {
		return transferMedia{}, errors.New("recovery needs a full transfer restored with mug sync --from DIRECTORY --verify SHA256")
	}
	data, err := readTransferFile(dir, verifiedTransfer, 16<<20)
	if err != nil {
		return transferMedia{}, errors.New("missing verified transfer record. Restore a full transfer with --verify first")
	}
	var t transferManifest
	if err := decodeTransfer(data, &t); err != nil || t.Version != transferVersion || t.Platform != "darwin-arm64" || t.Compact {
		return transferMedia{}, errors.New("invalid verified transfer record")
	}
	return t.Media, t.Media.validateRequests()
}

func (t transfer) preflight(paths userPaths, shadow, report bool) error {
	for _, path := range []string{paths.LockFile, configPath(paths), filepath.Join(paths.StateDir, verifiedTransfer)} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return fmt.Errorf("restore requires a fresh NixMug setup. Keeping %s", path)
		}
	}
	if apps, warnings := macapp.InventoryRecords(); len(apps) > 0 || len(warnings) > 0 {
		return errors.New("review existing app records before restoring")
	}
	if apps, warnings := macapp.ArchivedRecords(); len(apps) > 0 || len(warnings) > 0 {
		return errors.New("review existing archive-only apps before restoring")
	}
	if t.Media.present() {
		if _, err := os.Lstat(filepath.Join(paths.Home, recoveryFolder)); !os.IsNotExist(err) {
			return fmt.Errorf("keeping existing ~/%s", recoveryFolder)
		}
	}
	if err := checkUnrecordedLinks(paths, lockState{}); err != nil {
		return err
	}
	var conflicts []string
	for _, name := range sortedNames(t.state.Packages) {
		for _, cmd := range t.state.Packages[name].Commands {
			path := filepath.Join(paths.BinDir, cmd)
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				return fmt.Errorf("will not replace %s", path)
			}
			if other := pathConflict(paths, cmd); other != "" {
				_, first := pathStatus(paths, cmd)
				if first != "" {
					return fmt.Errorf("%s already takes priority. Put %s first on PATH", other, paths.BinDir)
				}
				conflicts = append(conflicts, cmd)
			}
		}
	}
	if len(conflicts) > 0 {
		if report || !shadow {
			fmt.Printf("PATH      %d commands would take priority over existing copies.\n", len(conflicts))
			for len(conflicts) > 0 {
				n := min(6, len(conflicts))
				fmt.Println("          " + strings.Join(conflicts[:n], ", "))
				conflicts = conflicts[n:]
			}
		}
		if !shadow {
			return errors.New("review these names and add --allow-shadow to accept PATH precedence. Existing files will stay in place")
		}
	}
	return nil
}

func restoreTransfer(paths userPaths, dir string, preview, shadow bool, verify string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	var t transfer
	if err := t.load(dir, verify); err != nil {
		return err
	}
	if t.Media.present() && !macos.HasExclusiveRename {
		return errors.New("restoring recovery files requires macOS with cgo enabled. Use the Apple Silicon release")
	}
	if len(t.state.Packages) > 0 {
		if err := nix.Require(); err != nil {
			return err
		}
		if err := nix.CheckInstallRecord(); err != nil {
			return err
		}
	}
	fmt.Printf("Restore %d CLI packages from the exact outputs in %s\n", len(t.state.Packages), dir)
	if len(t.Media.Archives)+len(t.Media.Copies) > 0 {
		fmt.Printf("Stage %d archives and %d recovery groups in ~/%s. Apps and services will stay inactive.\n", len(t.Media.Archives), len(t.Media.Copies), recoveryFolder)
	}
	if t.verifiedMedia != nil {
		if len(t.Media.Tools) > 0 {
			fmt.Printf("Restore %d provider declarations. Existing tools stay in place.\n", len(t.Media.Tools))
		}
		if len(t.Media.Services) > 0 {
			fmt.Printf("Keep %d eligible login settings for individual review with mug service restore LABEL.\n", len(t.Media.Services))
		}
		if t.Media.RefreshApps {
			fmt.Println("Enable app recovery refresh on full upgrades.")
		}
	} else {
		if len(t.Media.Tools)+len(t.Media.Services) > 0 || t.Media.RefreshApps {
			fmt.Println("Without --verify, native tool declarations, login settings and automatic refresh are excluded.")
		}
		if apps, _ := t.Media.applications("", t.Media.ArchiveOnly...); len(apps) > 0 {
			fmt.Println("Without --verify, app copies are staged for manual review only. Use --verify with the source digest to enable mug sync --restore-apps and retain archive-only choices.")
		}
	}
	if !preview {
		unlock, err := lockUser(paths)
		if err != nil {
			return err
		}
		defer unlock()
	}
	if err := t.preflight(paths, shadow, true); err != nil {
		return err
	}
	stage := ""
	if t.Media.present() && !preview {
		stage, err = os.MkdirTemp(paths.Home, ".nixmug-recovery-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(stage)
	}
	if err := t.Media.unpack(filepath.Join(dir, recoveryFolder), stage); err != nil {
		return err
	}
	key := t.CacheKey
	if key != "" && restrictedStore() {
		// A multi-user daemon ignores client trust changes. Existing store
		// paths and configurations trusted by the administrator still work.
		key = ""
		if preview {
			fmt.Println("Review    Nix restricts additional keys on this Mac. Missing local builds may need an administrator to import the verified cache.")
		}
	}
	if preview {
		fmt.Println("Preview only. File checks passed. Nix checks availability and trusted signatures when importing.")
		return nil
	}
	if !t.Compact {
		if err := copyClosure(dir, transferOutputs(t.state), false, key); err != nil {
			cacheImportHint(dir, t.CacheKey)
			return err
		}
	}
	if err := t.publish(paths, stage, shadow); err != nil {
		return err
	}
	fmt.Printf("Restored %d CLI packages. Run mug doctor in a new terminal.\n", len(t.state.Packages))
	if stage != "" {
		fmt.Printf("Review ~/%s/NEXT-STEPS.txt for remaining steps.\n", recoveryFolder)
		if t.verifiedMedia != nil {
			if apps, _ := t.Media.applications(""); len(apps) > 0 {
				fmt.Println("Preview app restoration with mug sync --restore-apps --dry-run. Select apps by name before applying.")
			}
			for _, name := range t.Media.ArchiveOnly {
				fmt.Printf("Archive only  %s · skipped during bulk restore. Preview with mug sync --restore-apps %s --dry-run\n", name, name)
			}
			if len(t.Media.ArchiveOnly) > 0 {
				fmt.Printf("Keep ~/%s for future exports. Review a choice with mug app recovery NAME.\n", recoveryFolder)
			}
			if len(t.Media.Tools) > 0 {
				fmt.Println("Compare external tools with mug sync --external --dry-run.")
			}
			for _, s := range t.Media.Services {
				fmt.Printf("Preview the login item with mug service restore %s.\n", s.Label)
			}
		}
	}
	return nil
}

func (t transfer) publish(paths userPaths, stage string, shadow bool) (err error) {
	// Stage all Nix outputs before publishing a single command. Remove only
	// newly created roots and links on failure, in reverse order.
	var undo []func() error
	defer func() {
		if err != nil {
			for i := len(undo) - 1; i >= 0; i-- {
				err = errors.Join(err, undo[i]())
			}
		}
	}()
	restored := cloneState(t.state)
	names := sortedNames(t.state.Packages)
	for _, name := range names {
		r, e := realizeTransfer(paths, name, t.state.Packages[name], t.Compact)
		if e != nil {
			return e
		}
		restored.Packages[name] = r
		undo = append(undo, func() error { return forgetRoot(paths, r.Root, r.Output) })
	}
	if err := validateState(restored); err != nil {
		return err
	}
	if err := t.preflight(paths, shadow, false); err != nil {
		return err
	}
	for _, name := range names {
		revert, e := applyPackageLinks(paths, name, nil, restored.Packages[name], false)
		if e != nil {
			return e
		}
		undo = append(undo, revert)
	}
	if err := writeConfig(paths, nil, t.config); err != nil {
		return err
	}
	undo = append(undo, func() error { return removeNewFile(configPath(paths), t.config) })
	lock, err := json.MarshalIndent(restored, "", "  ")
	if err != nil {
		return err
	}
	lock = append(lock, '\n')
	if err := publishTransferFile(paths.LockFile, lock); err != nil {
		return err
	}
	undo = append(undo, func() error { return removeNewFile(paths.LockFile, lock) })
	if t.verifiedMedia != nil {
		path := filepath.Join(paths.StateDir, verifiedTransfer)
		if err := publishTransferFile(path, t.verifiedMedia); err != nil {
			return err
		}
		undo = append(undo, func() error { return removeNewFile(path, t.verifiedMedia) })
	}
	if stage != "" {
		return macos.PublishNoReplace(stage, filepath.Join(paths.Home, recoveryFolder))
	}
	return nil
}

func publishTransferFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".transfer-lock-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Link(tmp.Name(), path)
}

func removeNewFile(path string, expected []byte) error {
	actual, err := readTransferFile(filepath.Dir(path), filepath.Base(path), int64(len(expected)))
	if err != nil || !bytes.Equal(actual, expected) {
		return fmt.Errorf("kept changed file %s", path)
	}
	return os.Remove(path)
}
