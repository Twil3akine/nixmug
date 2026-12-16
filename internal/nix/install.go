package nix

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

// CheckInstallRecord stops mutations after an interrupted installation,
// even if the installer has already placed a nix executable on PATH.
func CheckInstallRecord() error {
	if checkpoint, err := readNixInstallCheckpoint(); err != nil {
		return fmt.Errorf("cannot inspect the installation record. Retry stopped: %w. Recovery instructions: %s", err, nixRecoveryURL)
	} else if checkpoint != nil {
		path, _ := nixInstallCheckpointPath()
		return fmt.Errorf("cannot confirm whether the previous installation attempt (%s) completed. Review %s and the recovery instructions before retrying: %s", checkpoint.Phase, path, nixRecoveryURL)
	}
	return nil
}

func installNixAfterConsent(input io.Reader, output io.Writer) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("automatic installation is only available on Apple Silicon macOS")
	}
	if err := CheckInstallRecord(); err != nil {
		return err
	}
	if err := confirmNixInstall(input, output); err != nil {
		return err
	}
	if err := writeNixInstallCheckpoint(nixInstallCheckpoint{Version: nixInstallerVersion, SHA256: nixInstallerSHA256, Phase: "download_pending"}); err != nil {
		return fmt.Errorf("could not save the pre-installation record. No changes were made: %w", err)
	}
	tempDir, err := os.MkdirTemp("", "nixmug-nix-installer-")
	if err != nil {
		_ = clearNixInstallCheckpoint()
		return fmt.Errorf("could not create a temporary directory: %w", err)
	}
	defer os.RemoveAll(tempDir)
	installerPath := filepath.Join(tempDir, "nix-installer")
	if err := officialInstallerDownload(installerPath); err != nil {
		if clearErr := clearNixInstallCheckpoint(); clearErr != nil {
			return fmt.Errorf("could not download or verify the official installer, and could not clear the installation record: %v, %w", clearErr, err)
		}
		return fmt.Errorf("could not download or verify the official installer. System installation was not started: %w", err)
	}
	if err := writeNixInstallCheckpoint(nixInstallCheckpoint{Version: nixInstallerVersion, SHA256: nixInstallerSHA256, Phase: "installer_started"}); err != nil {
		return fmt.Errorf("could not update the record before running the installer. The installer was not run: %w", err)
	}
	fmt.Fprintln(output, "Starting the verified official installer. Read and respond to any prompts for administrator authentication or confirmation.")
	if err := nixInstallerRunner(installerPath); err != nil {
		return fmt.Errorf("Nix installer failed or was interrupted. Inspect the current state before retrying. Recovery instructions: %s: %w", nixRecoveryURL, err)
	}
	if _, err := Locate(); err != nil {
		_ = writeNixInstallCheckpoint(nixInstallCheckpoint{Version: nixInstallerVersion, SHA256: nixInstallerSHA256, Phase: "verification_failed"})
		return fmt.Errorf("could not find the Nix CLI after the installer exited. Do not retry before reviewing the official recovery instructions: %s", nixRecoveryURL)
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
		return fmt.Errorf("official download source returned HTTP %s", response.Status)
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
		return nil, errors.New("installation record is corrupted or has an unknown format")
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
		return errors.New("installation record location is not a regular directory")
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
	if checkpoint.Phase == "download_pending" {
		// Concurrent confirmations must not overwrite the first installer's record.
		return os.Link(temp, path)
	}
	return os.Rename(temp, path)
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
