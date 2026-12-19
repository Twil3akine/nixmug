package cli

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"nixmug/internal/backup"
	"nixmug/internal/cask"
	"nixmug/internal/console"
	"nixmug/internal/macos"
	"nixmug/internal/userdir"
)

// The journal is private and never supplies arbitrary absolute paths.
// Recovery only moves original Cask files back into empty prefix slots.
type brewJournal struct {
	Token         string
	Before, After [32]byte
	Originals     []brewOriginal
}

type brewOriginal struct {
	Path, Target, Hash string
	Device, Inode      uint64
}

func originalIdentity(path string) (uint64, uint64, error) {
	var st syscall.Stat_t
	err := syscall.Lstat(path, &st)
	return uint64(st.Dev), uint64(st.Ino), err
}

func makeBrewJournal(paths userPaths, prefix, dir string, plan brewCask, next *userConfig, assets []brewAsset) error {
	j := brewJournal{Token: plan.token, Before: sha256.Sum256(paths.config.raw), After: sha256.Sum256(next.raw)}
	dev, _, err := originalIdentity(dir)
	if err != nil {
		return err
	}
	j.Originals = append(j.Originals, brewOriginal{Path: filepath.Join("Caskroom", plan.token), Hash: fmt.Sprintf("%x", plan.receiptHash)})
	for _, a := range assets {
		if a.old != "" {
			j.Originals = append(j.Originals, brewOriginal{Path: a.old, Target: a.original, Hash: a.input.Hash})
		}
	}
	for i, item := range j.Originals {
		d, n, err := originalIdentity(filepath.Join(prefix, item.Path))
		if err != nil || d != dev {
			return errors.New("registration, supplementary files and backup must share a volume")
		}
		j.Originals[i].Device, j.Originals[i].Inode = d, n
	}
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "pending.json"), os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

func validBrewOriginal(token, rel string) bool {
	if rel == filepath.Join("Caskroom", token) {
		return true
	}
	if !validCommand(filepath.Base(rel)) || filepath.Clean(rel) != rel {
		return false
	}
	if filepath.Dir(rel) == "bin" {
		return filepath.Base(rel) != "brew"
	}
	for _, d := range completionDirs {
		if filepath.Dir(rel) == d.prefix {
			return true
		}
	}
	return false
}

func resumeBrewRollback(paths userPaths, prefix, dir string, apply bool) error {
	pending := filepath.Join(dir, "pending.json")
	var j brewJournal
	if err := userdir.VerifyDirectory(dir, true); err != nil {
		return err
	}
	if err := inventoryJSON(pending, &j); err != nil || !cask.ValidToken(j.Token) || len(j.Originals) == 0 || !strings.HasPrefix(filepath.Base(dir), j.Token+"-") {
		return errors.New("invalid or missing transfer journal")
	}
	before, err := readInventoryData(filepath.Join(dir, "config.toml"), maxConfigSize)
	if err != nil || sha256.Sum256(before) != j.Before || paths.config == nil {
		return errors.New("the original configuration is unavailable")
	}
	if !bytes.Equal(paths.config.raw, before) && sha256.Sum256(paths.config.raw) != j.After {
		return errors.New("configuration changed after transfer; preserve the newer settings and review the backup")
	}
	var restore [][2]string
	for _, item := range j.Originals {
		if !validBrewOriginal(j.Token, item.Path) {
			return errors.New("invalid prefix path")
		}
		src, dst := filepath.Join(dir, "prefix", item.Path), filepath.Join(prefix, item.Path)
		receipt := item.Path == filepath.Join("Caskroom", j.Token)
		if receipt {
			src = filepath.Join(dir, j.Token)
		}
		path := src
		if _, err := os.Lstat(src); os.IsNotExist(err) {
			path = dst
		} else if err != nil {
			return err
		} else {
			if _, e := os.Lstat(dst); !os.IsNotExist(e) {
				return fmt.Errorf("refusing to replace %s", dst)
			}
			restore = append(restore, [2]string{src, dst})
		}
		for _, p := range []string{path, dst} {
			if actual, e := filepath.EvalSymlinks(filepath.Dir(p)); e != nil || actual != filepath.Dir(p) {
				return errors.New("redirected backup or prefix")
			}
		}
		d, n, err := originalIdentity(path)
		if err != nil || d != item.Device || n != item.Inode {
			return fmt.Errorf("original changed: %s", path)
		}
		if receipt {
			raw, e := readInventoryData(filepath.Join(path, ".metadata/INSTALL_RECEIPT.json"), maxConfigSize)
			if e != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != item.Hash {
				return errors.New("receipt changed")
			}
		} else if item.Target != "" {
			if dst, e := os.Readlink(path); e != nil || dst != item.Target {
				return errors.New("link changed")
			}
		} else if in, e := backup.Inspect(path, item.Path, "file"); e != nil || in.Hash != item.Hash {
			return errors.New("completion changed")
		}
	}
	if !apply {
		fmt.Printf("Recover %s from %s. Restore %d original paths and the saved provider settings. Leave local copies in place.\n", j.Token, dir, len(restore))
		return nil
	}
	for _, m := range restore {
		if err := macos.PublishNoReplace(m[0], m[1]); err != nil {
			return err
		}
	}
	if !bytes.Equal(paths.config.raw, before) {
		if err := writeConfig(paths, paths.config.raw, before); err != nil {
			return err
		}
	}
	return os.Remove(pending)
}

// User-requested recovery needs consent. Automatic rollback on a failed
// migration uses resumeBrewRollback directly so it never waits for input.
func recoverBrewWithConsent(paths userPaths, prefix, dir string, apply bool, input *bufio.Reader) error {
	if err := resumeBrewRollback(paths, prefix, dir, false); err != nil || !apply {
		return err
	}
	fmt.Fprint(os.Stderr, "Restore the original Homebrew registration and saved settings? [yes/no] ")
	if !confirmMigrationPrompt(input) {
		return errors.New("recovery canceled")
	}
	// Recheck ownership and conflicts after the user has reviewed the plan.
	return resumeBrewRollback(paths, prefix, dir, true)
}

func recoverBrew(args []string) int {
	if len(args) < 1 || len(args) > 2 || len(args) == 2 && args[1] != "--apply" || !cask.ValidToken(args[0]) {
		return console.UsageError("mug migrate --brew --recover TOKEN [--apply]")
	}
	paths, unlock, _, code := openPackages(len(args) != 2)
	if code != 0 {
		return code
	}
	defer unlock()
	token := args[0]
	dir, err := pendingBrew(paths, token)
	if err != nil || dir == "" {
		console.Error("No unique pending transfer", errors.Join(err, errors.New(token)))
		return 1
	}
	if len(args) == 2 {
		lock, e := lockBrewCask(brewPrefix, token)
		if e != nil {
			console.Error("Cannot lock Cask", e)
			return 1
		}
		defer lock.Close()
	}
	if err := recoverBrewWithConsent(paths, brewPrefix, dir, len(args) == 2, bufio.NewReader(os.Stdin)); err != nil {
		console.Error("Cannot recover transfer", err)
		return 1
	}
	if len(args) == 2 {
		fmt.Println("Recovered Homebrew registration for", token)
	}
	return 0
}

func pendingBrew(paths userPaths, token string) (string, error) {
	base := filepath.Join(paths.StateDir, "homebrew-backups")
	entries, err := os.ReadDir(base)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var dir string
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), token+"-") {
			continue
		}
		p := filepath.Join(base, e.Name())
		var j brewJournal
		if err := inventoryJSON(filepath.Join(p, "pending.json"), &j); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return "", err
		}
		if j.Token != token {
			continue
		}
		if dir != "" {
			return "", errors.New("multiple transfer journals")
		}
		dir = p
	}
	return dir, nil
}
