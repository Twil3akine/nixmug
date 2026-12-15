package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	nixInstallerVersion = "2.36.0"
	nixInstallerURL     = "https://releases.nixos.org/nix/nix-2.36.0/nix-installer-aarch64-darwin"
	nixInstallerSHA256  = "ccb2ba98a044ec0725ae197206595ab25d2821a7680557203f763e2f19e3aac2"
	nixRecoveryURL      = "https://nix.dev/manual/nix/2.36/installation/uninstall.html"
)

type nixInstallCheckpoint struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Phase   string `json:"phase"`
}

var officialInstallerDownload = downloadOfficialNixInstaller
var nixInstallerRunner = runOfficialNixInstaller

func installNixAfterConsent(input io.Reader, output io.Writer) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("自動導入は Apple Silicon macOS でのみ利用できます")
	}
	if checkpoint, err := readNixInstallCheckpoint(); err != nil {
		return fmt.Errorf("導入記録を確認できないため再実行しません: %w。復旧案内: %s", err, nixRecoveryURL)
	} else if checkpoint != nil {
		return fmt.Errorf("以前の導入処理 (%s) が完了したか確認できません。再実行せず状態確認と復旧を行ってください。復旧案内: %s", checkpoint.Phase, nixRecoveryURL)
	}
	if err := confirmNixInstall(input, output); err != nil {
		return err
	}
	if err := writeNixInstallCheckpoint(nixInstallCheckpoint{Version: nixInstallerVersion, SHA256: nixInstallerSHA256, Phase: "download_pending"}); err != nil {
		return fmt.Errorf("導入前の記録を保存できません。変更は開始していません: %w", err)
	}
	tempDir, err := os.MkdirTemp("", "nixmug-nix-installer-")
	if err != nil {
		_ = clearNixInstallCheckpoint()
		return fmt.Errorf("一時ディレクトリを作成できません: %w", err)
	}
	defer os.RemoveAll(tempDir)
	installerPath := filepath.Join(tempDir, "nix-installer")
	if err := officialInstallerDownload(installerPath); err != nil {
		if clearErr := clearNixInstallCheckpoint(); clearErr != nil {
			return fmt.Errorf("公式 installer の取得または SHA-256 検証に失敗し、導入記録も整理できませんでした: %v; %w", clearErr, err)
		}
		return fmt.Errorf("公式 installer の取得または SHA-256 検証に失敗しました。システム導入は開始していません: %w", err)
	}
	if err := writeNixInstallCheckpoint(nixInstallCheckpoint{Version: nixInstallerVersion, SHA256: nixInstallerSHA256, Phase: "installer_started"}); err != nil {
		return fmt.Errorf("installer 実行前の記録を更新できません。実行していません: %w", err)
	}
	fmt.Fprintln(output, "検証済みの公式 installer を起動します。管理者認証や確認が表示された場合は内容を読んで操作してください。")
	if err := nixInstallerRunner(installerPath); err != nil {
		return fmt.Errorf("Nix installer が失敗または中断しました。再実行せず、状態を確認してください。復旧案内: %s: %w", nixRecoveryURL, err)
	}
	if _, err := locateNixBinary(); err != nil {
		_ = writeNixInstallCheckpoint(nixInstallCheckpoint{Version: nixInstallerVersion, SHA256: nixInstallerSHA256, Phase: "verification_failed"})
		return fmt.Errorf("installer 終了後に Nix CLI を確認できません。再実行せず、公式復旧案内を確認してください: %s", nixRecoveryURL)
	}
	return nil
}

func downloadOfficialNixInstaller(destination string) error {
	client := &http.Client{
		Timeout: 2 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return errors.New("installer download redirect is not allowed")
		},
	}
	return downloadAndVerifyInstaller(destination, nixInstallerURL, nixInstallerSHA256, client)
}

func downloadAndVerifyInstaller(destination, sourceURL, expectedSHA string, client *http.Client) error {
	if !strings.HasPrefix(sourceURL, "https://") {
		return errors.New("installer source must use HTTPS")
	}
	request, err := http.NewRequest(http.MethodGet, sourceURL, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("公式配布元が HTTP %s を返しました", response.Status)
	}
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, 64<<20+1))
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written == 0 || written > 64<<20 {
		return errors.New("installer size is outside the allowed range")
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(actual, expectedSHA) {
		return fmt.Errorf("SHA-256 mismatch: got %s", actual)
	}
	return nil
}

func runOfficialNixInstaller(path string) error {
	cmd := exec.Command(path, "install")
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func nixInstallCheckpointPath() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "nixmug", "nix-install.json"), nil
}

func readNixInstallCheckpoint() (*nixInstallCheckpoint, error) {
	path, err := nixInstallCheckpointPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var checkpoint nixInstallCheckpoint
	if err := json.Unmarshal(data, &checkpoint); err != nil || checkpoint.Version == "" || checkpoint.SHA256 == "" || checkpoint.Phase == "" {
		return nil, errors.New("導入記録が壊れているか形式が不明です")
	}
	return &checkpoint, nil
}

func writeNixInstallCheckpoint(checkpoint nixInstallCheckpoint) error {
	path, err := nixInstallCheckpointPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("導入記録の保存先が通常のディレクトリではありません")
	}
	data, err := json.Marshal(checkpoint)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".nix-install-*.tmp")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		return err
	}
	return nil
}

func clearNixInstallCheckpoint() error {
	path, err := nixInstallCheckpointPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
