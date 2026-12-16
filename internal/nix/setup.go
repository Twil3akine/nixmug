// Package nix locates, installs and invokes the Nix CLI.
package nix

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
)

// Require checks for an existing installation without attempting to install Nix.
func Require() error {
	if err := CheckInstallRecord(); err != nil {
		return err
	}
	status := inspectNix()
	switch status.kind {
	case nixAvailable:
		return nil
	case nixMissing:
		return errors.New("Nix was not found. Run mug setup for the initial installation")
	case nixPartial, nixUnknown:
		return fmt.Errorf("%s. Do not reinstall with mug setup. See the official recovery instructions: https://nix.dev/manual/nix/2.36/installation/uninstall.html", status.detail)
	default:
		return errors.New("Nix status is unknown")
	}
}

// Ensure finds Nix or starts an installation after explicit consent.
func Ensure() (string, error) {
	if err := CheckInstallRecord(); err != nil {
		return "", err
	}
	status := inspectNix()
	switch status.kind {
	case nixAvailable:
		return status.binary, nil
	case nixPartial, nixUnknown:
		return "", fmt.Errorf("Could not safely determine the Nix status. Do not reinstall. %s\nRecovery instructions: %s", status.detail, nixRecoveryURL)
	case nixMissing:
		if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
			return "", errors.New("Nix was not found. This installation method is for Apple Silicon Macs only")
		}
		if err := installNixAfterConsent(os.Stdin, os.Stdout); err != nil {
			return "", err
		}
		binary, err := Locate()
		if err != nil {
			return "", errors.New("The installer finished, but the Nix CLI was not found. Do not rerun it. See the official recovery instructions")
		}
		if err := clearNixInstallCheckpoint(); err != nil {
			return "", fmt.Errorf("Nix was found, but its installation records could not be cleaned up: %w", err)
		}
		return binary, nil
	default:
		return "", errors.New("Nix status is unknown")
	}
}

func confirmNixInstall(input io.Reader, output io.Writer) error {
	fmt.Fprintln(output, "Nix is not installed. The official multi-user installer will change the following system settings.")
	fmt.Fprintln(output, "  • Create an APFS volume and Nix store at /nix")
	fmt.Fprintln(output, "  • Add mount settings to /etc/synthetic.conf and /etc/fstab")
	fmt.Fprintln(output, "  • Configure Nix build users and group, and a launchd daemon")
	fmt.Fprintln(output, "  • Administrator authentication is required. NixMug does not run sudo for you")
	fmt.Fprintln(output, "Details: https://nix.dev/manual/nix/2.36/installation/installing-binary")
	fmt.Fprint(output, "Type yes to continue: ")
	line, err := bufio.NewReader(input).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "yes" {
		return errors.New("Consent was not confirmed. No changes were made.")
	}
	return nil
}
