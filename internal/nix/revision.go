package nix

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const (
	gitNixpkgsURL      = "https://github.com/NixOS/nixpkgs.git"
	gitNixpkgsRef      = "refs/heads/nixpkgs-unstable"
	apiRateLimitMarker = "API rate limit exceeded"
)

var gitRevisionTimeout = 60 * time.Second

// LatestRevision resolves the default nixpkgs branch.
func LatestRevision() (string, error) {
	return LatestRevisionForRef("nixpkgs-unstable")
}

// LatestRevisionForRef resolves a supported nixpkgs branch without changing branches on failure.
func LatestRevisionForRef(ref string) (string, error) {
	if !ValidRef(ref) {
		return "", errors.New("nixpkgs branch is not allowed")
	}
	if ref == "" {
		ref = "nixpkgs-unstable"
	}
	flakeRef := "github:NixOS/nixpkgs/" + ref
	cmd := Command("flake", "metadata", "--json", "--refresh", flakeRef)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("nix command not found: %w", err)
		}
		if isGitHubRateLimit(stderr.String()) {
			rev, fallbackErr := latestRevisionFromGitForRef(ref)
			if fallbackErr == nil {
				fmt.Fprintf(os.Stderr, "GitHub API rate limit reached. Fetched the %s revision with git ls-remote\n", ref)
				return rev, nil
			}
			_, _ = io.WriteString(os.Stderr, stderr.String())
			return "", fmt.Errorf("nix flake metadata failed: %w. Git fallback also failed: %v", err, fallbackErr)
		}
		_, _ = io.WriteString(os.Stderr, stderr.String())
		return "", fmt.Errorf("could not fetch latest nixpkgs %s: %w", ref, err)
	}
	_, _ = io.WriteString(os.Stderr, stderr.String())
	var metadata struct {
		Locked struct {
			Rev string `json:"rev"`
		} `json:"locked"`
	}
	if err := json.Unmarshal(output, &metadata); err != nil {
		return "", fmt.Errorf("could not read nix flake metadata JSON: %w", err)
	}
	if !ValidRevision(metadata.Locked.Rev) {
		return "", errors.New("nix flake metadata did not return a valid revision")
	}
	return metadata.Locked.Rev, nil
}

func isGitHubRateLimit(diagnostic string) bool {
	normalized := strings.ToLower(diagnostic)
	return strings.Contains(normalized, strings.ToLower(apiRateLimitMarker)) &&
		strings.Contains(normalized, "api.github.com")
}

func latestRevisionFromGitForRef(ref string) (string, error) {
	if !ValidRef(ref) || ref == "" {
		return "", errors.New("nixpkgs branch is not allowed")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return "", fmt.Errorf("git command not found: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitRevisionTimeout)
	defer cancel()
	workDir, err := os.MkdirTemp("", "nixmug-git-")
	if err != nil {
		return "", fmt.Errorf("could not create temporary directory for git: %w", err)
	}
	defer os.Remove(workDir)
	cmd := exec.CommandContext(ctx, git, "ls-remote", "--exit-code", "--refs", gitNixpkgsURL, "refs/heads/"+ref)
	cmd.Dir = workDir
	cmd.Env = gitRevisionEnvironment(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 250 * time.Millisecond
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("git ls-remote did not finish within %s", gitRevisionTimeout)
		}
		return "", fmt.Errorf("git ls-remote failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	line := strings.TrimSuffix(stdout.String(), "\n")
	if line == "" || strings.ContainsAny(line, "\r\n") {
		return "", errors.New("git ls-remote output is not a single line")
	}
	fields := strings.Split(line, "\t")
	if len(fields) != 2 || fields[1] != "refs/heads/"+ref || !ValidRevision(fields[0]) {
		return "", errors.New("git ls-remote output does not contain a valid revision and target ref")
	}
	return fields[0], nil
}

func gitRevisionEnvironment(source []string) []string {
	keep := map[string]bool{
		"PATH": true, "HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true,
		"http_proxy": true, "https_proxy": true, "all_proxy": true,
		"NO_PROXY": true, "no_proxy": true, "SSL_CERT_FILE": true,
		"SSL_CERT_DIR": true, "CURL_CA_BUNDLE": true,
	}
	env := make([]string, 0, len(keep)+5)
	for _, entry := range source {
		key, _, ok := strings.Cut(entry, "=")
		if ok && keep[key] {
			env = append(env, entry)
		}
	}
	env = append(env,
		"HOME="+os.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
	)
	return env
}

var revisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ValidRevision reports whether rev is a full lowercase Git commit ID.
func ValidRevision(rev string) bool {
	return revisionPattern.MatchString(rev)
}

// ValidRef accepts supported branch names and the empty legacy default.
func ValidRef(ref string) bool {
	return ref == "" || ref == "nixpkgs-unstable" || ref == "master"
}
