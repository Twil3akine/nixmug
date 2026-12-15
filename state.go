package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
)

const (
	lockFileName = "nixbrew.lock"
	stateDirName = ".nixbrew"
)

var (
	namePattern     = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_+-]*$`)
	revisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// loadLock reads the cwd-local lock file. A missing file means no packages are
// locked; malformed JSON and invalid entries are returned as errors.
func loadLock() (map[string]string, error) {
	path := filepath.Join(".", lockFileName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ロックファイルを確認できません: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("nixbrew.lockは通常ファイルである必要があります")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("ロックファイルを読み込めません: %w", err)
	}
	var packages map[string]string
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	if err := decoder.Decode(&packages); err != nil {
		return nil, fmt.Errorf("nixbrew.lockのJSONが不正です: %w", err)
	}
	if packages == nil {
		return nil, errors.New("nixbrew.lockはJSONオブジェクトである必要があります")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("nixbrew.lockに余分なデータがあります")
		}
		return nil, fmt.Errorf("nixbrew.lockのJSONが不正です: %w", err)
	}
	if err := validatePackages(packages); err != nil {
		return nil, err
	}
	return packages, nil
}

// saveLock writes a deterministic, indented JSON lock file using a temporary
// file in the same directory so rename is atomic on the local filesystem.
func saveLock(packages map[string]string) error {
	if err := ensureStateDir(); err != nil {
		return err
	}
	if packages == nil {
		return errors.New("パッケージ一覧は空のJSONオブジェクトで指定してください")
	}
	if err := validatePackages(packages); err != nil {
		return err
	}

	data, err := json.MarshalIndent(packages, "", "  ")
	if err != nil {
		return fmt.Errorf("ロックファイルをJSON化できません: %w", err)
	}
	data = append(data, '\n')
	file, err := os.CreateTemp(".", ".nixbrew.lock-*")
	if err != nil {
		return fmt.Errorf("ロックファイルの一時ファイルを作成できません: %w", err)
	}
	tempPath := file.Name()
	defer os.Remove(tempPath)
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return fmt.Errorf("一時ファイルの権限を設定できません: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("ロックファイルを書き込めません: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("ロックファイルを同期できません: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("一時ファイルを閉じられません: %w", err)
	}
	if err := os.Rename(tempPath, filepath.Join(".", lockFileName)); err != nil {
		return fmt.Errorf("ロックファイルを更新できません: %w", err)
	}
	return nil
}

func validName(name string) bool {
	return namePattern.MatchString(name)
}

func validRevision(rev string) bool {
	return revisionPattern.MatchString(rev)
}

func validatePackages(packages map[string]string) error {
	for name, revision := range packages {
		if !validName(name) {
			return fmt.Errorf("パッケージ名が不正です: %q", name)
		}
		if !validRevision(revision) {
			return fmt.Errorf("リビジョンが不正です: %q", revision)
		}
	}
	return nil
}

// lockWorkspace takes a nonblocking exclusive advisory lock for this cwd.
// The state directory is created for mutations and may not be a symlink.
func lockWorkspace() (func(), error) {
	if err := ensureStateDir(); err != nil {
		return nil, err
	}
	path := filepath.Join(stateDirName, "lock")
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return nil, errors.New(".nixbrew/lockは通常ファイルである必要があります")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("ワークスペースロックを確認できません: %w", err)
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("ワークスペースロックを開けません: %w", err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errors.New("別のnixbrew処理が実行中です")
		}
		return nil, fmt.Errorf("ワークスペースをロックできません: %w", err)
	}

	var once sync.Once
	unlock := func() {
		once.Do(func() {
			_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
			_ = file.Close()
		})
	}
	return unlock, nil
}

func ensureStateDir() error {
	path := filepath.Join(".", stateDirName)
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf(".nixbrewディレクトリを作成できません: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf(".nixbrewディレクトリを確認できません: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New(".nixbrewはシンボリックリンクではないディレクトリである必要があります")
	}
	return nil
}
