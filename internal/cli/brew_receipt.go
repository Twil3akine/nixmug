package cli

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"nixmug/internal/backup"
	"nixmug/internal/cask"
	"nixmug/internal/userdir"
)

const brewPrefix = "/opt/homebrew"

type brewCask struct {
	token, version, root, tap string
	artifacts                 string
	fonts, wrappers, hooks    bool
	app, pkg, receiptID       string
	receiptHash               [sha256.Size]byte
}

// A Caskroom link can point to the only installed copy of an app. Never
// unlink its target or run uninstall scripts to transfer a registration.
func readBrewCask(prefix, token string) (brewCask, error) {
	var plan brewCask
	if !cask.ValidToken(token) {
		return plan, errors.New("invalid Cask token")
	}
	root := filepath.Join(prefix, "Caskroom", token)
	meta := filepath.Join(root, ".metadata")
	if actual, err := filepath.EvalSymlinks(meta); err != nil || actual != meta {
		return plan, errors.New("missing or redirected Cask metadata")
	}
	if err := userdir.VerifyDirectory(root, false); err != nil {
		return plan, err
	}
	raw, err := readInventoryData(filepath.Join(meta, "INSTALL_RECEIPT.json"), maxConfigSize)
	if err != nil {
		return plan, err
	}
	var receipt struct {
		Source       struct{ Tap, Version string }
		Dependencies map[string][]json.RawMessage `json:"runtime_dependencies"`
		Flight       *bool                        `json:"uninstall_flight_blocks"`
		Artifacts    []map[string]json.RawMessage `json:"uninstall_artifacts"`
	}
	if err := json.Unmarshal(raw, &receipt); err != nil || !validProviderName("cask", receipt.Source.Tap+"/"+token) || receipt.Flight == nil || *receipt.Flight {
		return plan, errors.New("requires complete uninstall metadata and no executable flight blocks")
	}
	if receipt.Dependencies == nil {
		return plan, errors.New("cannot verify runtime dependencies")
	}
	for _, items := range receipt.Dependencies {
		if len(items) > 0 {
			return plan, errors.New("this Cask still depends on Homebrew packages")
		}
	}
	v := receipt.Source.Version
	if !filepath.IsLocal(v) || filepath.Base(v) != v || strings.HasPrefix(v, ".") || !safeInventoryText(v) {
		return plan, errors.New("invalid installed version")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 2 || entries[0].Name() != ".metadata" || entries[1].Name() != v || !entries[1].IsDir() {
		return plan, errors.New("expected one unpinned Cask version")
	}
	if _, err := os.Lstat(filepath.Join(prefix, "var/homebrew/pinned_casks", token)); !errors.Is(err, os.ErrNotExist) {
		return plan, errors.New("pinned Cask")
	}
	artifacts, err := json.Marshal(receipt.Artifacts)
	if err != nil {
		return plan, err
	}
	plan = brewCask{root: root, token: token, version: v, tap: receipt.Source.Tap, artifacts: string(artifacts), receiptHash: sha256.Sum256(raw)}
	for _, artifact := range receipt.Artifacts {
		if len(artifact) != 1 {
			return plan, errors.New("ambiguous Cask artifact")
		}
		for kind, value := range artifact {
			switch kind {
			case "zap":
				// No uninstall or zap actions run.
			case "app":
				var names []string
				if json.Unmarshal(value, &names) != nil || len(names) != 1 || !cask.ValidBundleName(names[0]) || !safeInventoryText(names[0]) || plan.app != "" {
					return plan, errors.New("expected one application without a custom target")
				}
				plan.app = filepath.Join("/Applications", names[0])
			case "binary", "bash_completion", "zsh_completion", "fish_completion", "generate_completions_from_executable":
				// Checked against the actual files before any ownership change.
			case "command_wrapper":
				plan.wrappers = true
			case "font":
				plan.fonts = true
			case "postflight_steps":
				if strings.Contains(string(value), prefix) {
					return plan, errors.New("postflight references Homebrew paths")
				}
				plan.hooks = true
			case "uninstall":
				var actions []map[string]json.RawMessage
				if json.Unmarshal(value, &actions) != nil || len(actions) != 1 || plan.receiptID != "" {
					return plan, errors.New("custom uninstall actions or additional commands")
				}
				for key := range actions[0] {
					switch key {
					case "login_item", "script":
						plan.hooks = true
					case "pkgutil", "launchctl", "quit", "delete":
						// Preserve these instructions in the backup. Never run them.
					default:
						return plan, fmt.Errorf("unsupported uninstall action %q", key)
					}
				}
				if _, ok := actions[0]["pkgutil"]; ok && (json.Unmarshal(actions[0]["pkgutil"], &plan.receiptID) != nil || plan.receiptID == "") {
					return plan, errors.New("additional commands or unsupported uninstall actions")
				}
			default:
				return plan, fmt.Errorf("unsupported Cask artifact %q", kind)
			}
		}
	}
	if plan.fonts {
		if plan.app != "" || plan.receiptID != "" || plan.wrappers || plan.hooks {
			return plan, errors.New("ambiguous font Cask")
		}
		return plan, nil
	}
	if plan.app == "" && (plan.wrappers || plan.hooks || plan.tap != "homebrew/cask") {
		return plan, errors.New("unsupported installer actions or nonstandard PKG source")
	}
	dir := filepath.Join(root, v)
	files, err := os.ReadDir(dir)
	if err != nil {
		return plan, err
	}
	found := false
	for _, f := range files {
		if (f.Name() == ".DS_Store" || f.Name() == ".background.tiff") && f.Type().IsRegular() {
			continue
		}
		if plan.wrappers && f.Name() == ".homebrew-command-wrappers" && f.IsDir() {
			continue
		}
		p := filepath.Join(dir, f.Name())
		if plan.app != "" && plan.receiptID == "" && f.Name() == filepath.Base(plan.app) {
			if target, err := os.Readlink(p); err != nil || target != plan.app {
				return plan, errors.New("Cask link does not point to the expected app")
			}
			found = true
		} else if plan.app == "" && plan.receiptID != "" && plan.pkg == "" && strings.HasSuffix(f.Name(), ".pkg") && f.Type().IsRegular() && safeInventoryText(f.Name()) {
			plan.pkg = p
			found = true
		} else {
			return plan, errors.New("Caskroom contains additional files, commands or links")
		}
	}
	if !found {
		return plan, errors.New("no single app or matching PKG to transfer")
	}
	if _, err := brewAssets(prefix, plan); err != nil {
		return plan, err
	}
	return plan, nil
}

func lockBrewCask(prefix, token string) (*os.File, error) {
	dir := filepath.Join(prefix, "var/homebrew/locks")
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return nil, errors.New("unavailable Homebrew lock directory")
	}
	path := filepath.Join(dir, token+".cask.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("Cask is busy or cannot be locked")
	}
	if now, err := os.Lstat(path); err != nil || !os.SameFile(info, now) {
		f.Close()
		return nil, errors.New("Homebrew lock changed")
	}
	return f, nil
}

// The files stay installed but Homebrew would consider a dependency missing.
func checkCaskDependents(prefix, token string) error {
	room := filepath.Join(prefix, "Caskroom")
	entries, err := os.ReadDir(room)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == token || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		var receipt struct {
			Deps *struct {
				Cask []struct {
					Name string `json:"full_name"`
				}
			} `json:"runtime_dependencies"`
		}
		if err := inventoryJSON(filepath.Join(room, entry.Name(), ".metadata", "INSTALL_RECEIPT.json"), &receipt); err != nil || receipt.Deps == nil {
			return fmt.Errorf("cannot verify dependencies for %q", entry.Name())
		}
		for _, dep := range receipt.Deps.Cask {
			if dep.Name == "" || filepath.Base(dep.Name) == token {
				return fmt.Errorf("check the dependency of %q first", entry.Name())
			}
		}
	}
	return nil
}

func verifyCaskPKG(path, hash string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return errors.New("invalid Cask PKG")
	}
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err != nil || fmt.Sprintf("%x", sum.Sum(nil)) != hash {
		return errors.New("Cask PKG changed during verification")
	}
	return nil
}

// Preserve the whole entry, including its receipt, for manual recovery.
// The public .app, installed package receipts and user data stay in place.
func archiveBrewCask(paths userPaths, prefix string, plan brewCask, next *userConfig) error {
	return archiveWithAssets(paths, prefix, plan, next, nil, nil)
}

func archiveWithAssets(paths userPaths, prefix string, plan brewCask, next *userConfig, assets []brewAsset, local *backup.Input) error {
	current, err := readBrewCask(prefix, plan.token)
	if err != nil || current != plan {
		return errors.New("Cask changed during verification")
	}
	if err := checkCaskDependents(prefix, plan.token); err != nil {
		return err
	}
	if plan.pkg != "" {
		if err := verifyCaskPKG(plan.pkg, next.installers[plan.receiptID].SHA256); err != nil {
			return err
		}
	}
	base := filepath.Join(paths.StateDir, "homebrew-backups")
	if err := userdir.EnsureChain(paths.Home, base, 0700); err != nil {
		return err
	}
	if err := userdir.VerifyDirectory(base, true); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(base, plan.token+"-")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), paths.config.raw, 0600); err != nil {
		return err
	}
	fmt.Println("  Backup:", dir)
	return commitBrewTransfer(paths, prefix, plan, next, dir, assets, local)
}
