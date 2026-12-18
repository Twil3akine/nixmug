package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"
	"nixmug/internal/console"
	"nixmug/internal/macos"
)

const transferHelp = `Usage:
  mug export --dry-run [--lock-only | --include-services]
  mug export NEW_DIRECTORY [--lock-only | --include-services]
  mug sync --from DIRECTORY [--dry-run] [--verify SHA256] [--allow-shadow]
  mug sync --restore-apps [--dry-run] [NAME...]

A full export saves recorded CLI builds, active and archived recovery files,
external tool versions and a manual checklist. --lock-only saves exact CLI
requests and outputs without their bytes. Keep the directory private. Use only exports you trust.
--include-services includes eligible user login settings for separate review.
--from requires a fresh setup. Save the SHA-256 separately on the source Mac.
Use it with --verify for app, external tool and service recovery.
--restore-apps skips archive-only copies unless you select them by name.`

const transferVersion = 1

type transferManifest struct {
	Version    int           `json:"version"`
	Platform   string        `json:"platform"`
	Compact    bool          `json:"lock_only"`
	LockHash   string        `json:"lock_sha256"`
	ConfigHash string        `json:"config_sha256"`
	CacheHash  string        `json:"cache_sha256,omitempty"`
	CacheKey   string        `json:"cache_public_key,omitempty"`
	Media      transferMedia `json:"recovery"`
}

func byteSize(n int64) string {
	v := float64(n)
	for _, unit := range []string{"B", "KiB", "MiB", "GiB", "TiB"} {
		if v < 1024 || unit == "TiB" {
			return fmt.Sprintf("%.2f %s", v, unit)
		}
		v /= 1024
	}
	return ""
}

func exportCommand(args []string) int {
	if len(args) == 0 || len(args) == 1 && (args[0] == "--help" || args[0] == "help") {
		fmt.Println(transferHelp)
		return 0
	}
	var dest string
	var compact, preview, services bool
	for _, arg := range args {
		switch {
		case arg == "--include-services" && !services && !compact:
			services = true
		case arg == "--lock-only" && !compact && !services:
			compact = true
		case arg == "--dry-run" && !preview:
			preview = true
		case arg != "" && !strings.HasPrefix(arg, "-") && dest == "":
			dest = arg
		default:
			return console.UsageError(transferHelp)
		}
	}
	if !preview && dest == "" {
		return console.UsageError(transferHelp)
	}
	paths, err := pathsForUser()
	if err == nil {
		err = exportTransfer(paths, dest, preview, compact, services)
	}
	if err != nil {
		console.Error("Cannot export", err)
		return 1
	}
	return 0
}

func transferConfig(state lockState, cfg *userConfig, compact bool) ([]byte, error) {
	channel := defaultChannel
	if cfg != nil {
		channel = cfg.channel
	}
	data, err := configFromRecords(state, nil, channel)
	if err != nil {
		return nil, err
	}
	if !compact && cfg != nil && len(cfg.storeApps) > 0 {
		var b strings.Builder
		b.Write(data)
		fmt.Fprintln(&b, "\n[app_store]")
		for _, id := range sortedKeys(cfg.storeApps) {
			fmt.Fprintf(&b, "%s = %q\n", toml.Key{id}.String(), cfg.storeApps[id])
		}
		data = []byte(b.String())
	}
	if len(data) > maxConfigSize {
		return nil, errors.New("portable configuration is too large")
	}
	_, err = parseConfig(data)
	return data, err
}

// The recorded output is the only export source. A different command on
// PATH is worth reporting, but it must never be run or added to the export.
func exportCLIWarning(paths userPaths, state lockState, name string) (string, error) {
	rec := state.Packages[name]
	if err := verifyPackageRoot(paths, name, rec); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	if !matchesRecordedCommands(rec) {
		return "", fmt.Errorf("cannot verify recorded output for %s. Run mug sync --dry-run", name)
	}
	var reason string
	if repair, err := checkCommandLinks(paths, name, rec); err != nil || repair {
		reason = "a managed link is missing or different"
	} else if len(unselectedCommands(paths, state, name)) > 0 {
		reason = "PATH selects a different copy or misses a command"
	} else {
		return "", nil
	}
	return fmt.Sprintf("%s · %s. Export uses the recorded NixMug package. Check mug doctor %s -v.", name, reason, name), nil
}

func exportTransfer(paths userPaths, dest string, preview, compact, services bool) error {
	if !macos.HasExclusiveRename {
		if !preview {
			return errors.New("saving an export requires macOS with cgo enabled. Use the Apple Silicon release")
		}
		fmt.Println("This build can preview exports only. Use the Apple Silicon release to save one.")
	}
	if !preview {
		unlock, err := lockUser(paths)
		if err != nil {
			return err
		}
		defer unlock()
	}
	if dest != "" {
		abs, err := filepath.Abs(dest)
		if err != nil {
			return err
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
		if err != nil {
			return err
		}
		dest = filepath.Join(parent, filepath.Base(abs))
		if _, err := os.Lstat(dest); !os.IsNotExist(err) {
			return errors.New("choose a new export directory")
		}
	}
	cfg, err := readConfig(paths)
	if err != nil {
		return err
	}
	state, err := loadState(paths)
	if err != nil {
		return err
	}
	if err := checkUnrecordedLinks(paths, state); err != nil {
		return err
	}
	for _, name := range sortedNames(state.Packages) {
		r := state.Packages[name]
		if err := cfg.checkRecord(name, r); err != nil {
			return err
		}
		warning, err := exportCLIWarning(paths, state, name)
		if err != nil {
			return err
		}
		if warning != "" {
			fmt.Println("  Review  " + warning)
		}
	}
	portable, pinned, err := portableState(state)
	if err != nil {
		return err
	}
	manifest := transferManifest{Version: transferVersion, Platform: runtime.GOOS + "-" + runtime.GOARCH, Compact: compact}
	config, err := transferConfig(portable, cfg, compact)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(portable, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > 16<<20 {
		return errors.New("portable lock is too large")
	}
	manifest.LockHash = digestBytes(data)
	manifest.ConfigHash = digestBytes(config)
	outputs := transferOutputs(portable)
	fmt.Printf("CLI       %d locked packages, %d unique outputs\n", len(portable.Packages), len(outputs))
	if len(pinned) > 0 {
		fmt.Printf("Pinned    Local flakes become fixed store outputs: %s\n", strings.Join(pinned, ", "))
	}
	if cfg != nil {
		for _, name := range sortedKeys(cfg.packages) {
			if _, ok := state.Packages[name]; !ok {
				return fmt.Errorf("%s has no locked output. Run mug sync before exporting", name)
			}
		}
	}
	sign := false
	if compact {
		fmt.Println("Lock only. Rebuilding requires the exact outputs or available sources. App files are excluded.")
	} else {
		size, unsigned, err := closureSize(outputs)
		if err != nil {
			return err
		}
		fmt.Printf("Nix       %s before compression, shared dependencies counted once.\n", byteSize(size))
		if unsigned > 0 {
			sign = true
			fmt.Printf("Signing   %d local paths need a transfer signature. Keep the digest from this Mac for --verify.\n", unsigned)
		}
		if err := manifest.Media.collect(paths, cfg, state, services); err != nil {
			return err
		}
		manifest.Media.summary()
	}
	if preview {
		fmt.Println("Preview only. A full export verifies and saves the last recorded copies, including older copies of self-updating apps. Check mug doctor for drift.")
		return nil
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".nixmug-export-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := os.WriteFile(filepath.Join(stage, "nixmug.lock"), data, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "config.toml"), config, 0600); err != nil {
		return err
	}
	if !compact && len(outputs) > 0 {
		fmt.Println("Copying CLI tools and dependencies...")
		manifest.CacheKey, err = exportClosure(stage, outputs, sign)
		if err != nil {
			return err
		}
		manifest.CacheHash, err = cacheDigest(stage)
		if err != nil {
			return err
		}
	}
	if manifest.Media.present() {
		fmt.Println("Verifying and copying recovery files...")
	}
	if err := manifest.Media.write(paths, filepath.Join(stage, recoveryFolder)); err != nil {
		return err
	}
	b, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil || len(b) > 16<<20 {
		return errors.New("invalid transfer manifest size")
	}
	b = append(b, '\n')
	if err := os.WriteFile(filepath.Join(stage, "transfer.json"), b, 0600); err != nil {
		return err
	}
	if err := macos.PublishNoReplace(stage, dest); err != nil {
		return err
	}
	fmt.Printf("Private transfer saved in %s\nManifest SHA-256  %s\n", dest, digestBytes(b))
	fmt.Println("Keep this digest separately. Pass it to --verify on the destination Mac.")
	return nil
}

func digestBytes(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func readTransferFile(dir, name string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("invalid %s", name)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) != st.Size() {
		return nil, fmt.Errorf("cannot read %s", name)
	}
	return b, nil
}

func decodeTransfer(data []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("unexpected trailing data")
	}
	return nil
}
