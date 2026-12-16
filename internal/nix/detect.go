package nix

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type nixState uint8

const (
	nixMissing nixState = iota
	nixAvailable
	nixPartial
	nixUnknown
)

type nixInspection struct {
	kind   nixState
	binary string
	detail string
}

func inspectNix() nixInspection {
	if binary, err := Locate(); err == nil {
		return nixInspection{kind: nixAvailable, binary: binary}
	}
	if runtime.GOOS != "darwin" {
		return nixInspection{kind: nixMissing, detail: "automatic installation is only available on Apple Silicon macOS"}
	}
	markers := []string{
		"/nix",
		"/etc/nix/nix.conf",
		"/Library/LaunchDaemons/org.nixos.nix-daemon.plist",
		"/Library/LaunchDaemons/org.nixos.darwin-store.plist",
		filepath.Join(os.Getenv("HOME"), ".nix-profile"),
	}
	for _, path := range markers {
		if _, err := os.Lstat(path); err == nil {
			return nixInspection{kind: nixPartial, detail: fmt.Sprintf("found a remnant of a Nix installation at %s. Inspect the current state and follow the official recovery instructions", path)}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nixInspection{kind: nixUnknown, detail: fmt.Sprintf("could not inspect %s: %v", path, err)}
		}
	}
	for _, path := range []string{"/etc/synthetic.conf", "/etc/fstab"} {
		contents, err := os.ReadFile(path)
		if err == nil {
			if strings.Contains(strings.ToLower(string(contents)), "nix") {
				return nixInspection{kind: nixPartial, detail: fmt.Sprintf("%s contains Nix-related configuration. Inspect the current state before reinstalling", path)}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nixInspection{kind: nixUnknown, detail: fmt.Sprintf("could not inspect %s: %v", path, err)}
		}
	}
	return nixInspection{kind: nixMissing}
}

// Locate looks for Nix on PATH and in standard installation directories.
func Locate() (string, error) {
	return locateTool("nix")
}

// LocateStore uses the same profile search for DMG roots and inventory.
func LocateStore() (string, error) {
	return locateTool("nix-store")
}

func locateTool(name string) (string, error) {
	var candidates []string
	if path, err := exec.LookPath(name); err == nil {
		candidates = append(candidates, path)
	}
	home := os.Getenv("HOME")
	if home != "" {
		candidates = append(candidates, filepath.Join(home, ".nix-profile/bin", name))
	}
	candidates = append(candidates,
		"/nix/var/nix/profiles/default/bin/"+name,
		"/run/current-system/sw/bin/"+name,
		"/opt/homebrew/bin/"+name,
		"/usr/local/bin/"+name,
	)
	seen := make(map[string]bool)
	for _, candidate := range candidates {
		abs, err := filepath.Abs(candidate)
		if err != nil || seen[abs] {
			continue
		}
		seen[abs] = true
		info, err := os.Stat(abs)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
			continue
		}
		return abs, nil
	}
	return "", fmt.Errorf("%s executable not found", name)
}

// Command prepares a Nix subprocess using the detected executable.
func Command(args ...string) *exec.Cmd {
	binary, err := Locate()
	if err != nil {
		binary = "nix"
	}
	cmd := exec.Command(binary, args...)
	cmd.Env = ProcessEnvironment(os.Environ())
	return cmd
}

// ProcessEnvironment configures the Nix features for a child process.
func ProcessEnvironment(source []string) []string {
	env := make([]string, 0, len(source)+1)
	config := ""
	for _, entry := range source {
		key, value, ok := strings.Cut(entry, "=")
		if ok && key == "NIX_CONFIG" {
			config = value
			continue
		}
		env = append(env, entry)
	}
	if config != "" {
		config += "\n"
	}
	env = append(env, "NIX_CONFIG="+config+"extra-experimental-features = nix-command flakes")
	return env
}
