package nix

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nixmug/internal/console"
	"nixmug/internal/testfixture"
)

const fallbackTestRev = "0123456789abcdef0123456789abcdef01234567"

type fallbackHarness struct {
	root   string
	bin    string
	gitLog string
}

func newFallbackHarness(t *testing.T) *fallbackHarness {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	gitLog := filepath.Join(root, "git.log")
	nixScript := `#!/bin/sh
if [ "$NIX_FIXTURE" = normal ]; then printf '%s\n' 'warning: using cache' >&2; fi
case "$NIX_FIXTURE" in
  normal) printf '{"locked":{"rev":"` + fallbackTestRev + `"}}\n' ;;
  rate) printf '%s\n' 'error: fetching https://api.github.com/repos/NixOS/nixpkgs/commits/nixpkgs-unstable: HTTP error 403: {"message":"API rate limit exceeded for example"}' >&2; exit 23 ;;
  other) printf '%s\n' 'error: fetching https://api.github.com/repos/NixOS/nixpkgs/commits/nixpkgs-unstable: HTTP error 403 Forbidden: {"message":"Forbidden"}' >&2; exit 24 ;;
  *) exit 25 ;;
esac
`
	testfixture.WriteExecutable(t, filepath.Join(bin, "nix"), nixScript)
	gitScript := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" > %s
printf '%%s\t%%s\n' %s %s
`,
		shellQuoteForTest(gitLog), shellQuoteForTest(fallbackTestRev), shellQuoteForTest(gitNixpkgsRef))
	testfixture.WriteExecutable(t, filepath.Join(bin, "git"), gitScript)
	t.Setenv("HOME", filepath.Join(root, "home"))
	if err := os.MkdirAll(os.Getenv("HOME"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	return &fallbackHarness{root: root, bin: bin, gitLog: gitLog}
}

func (h *fallbackHarness) installGit(t *testing.T, output string, exitCode int) {
	t.Helper()
	log := shellQuoteForTest(h.gitLog)
	outputLiteral := shellQuoteForTest(output)
	script := fmt.Sprintf(`#!/bin/sh
printf 'args=%%s\npwd=%%s\nhome=%%s\nprompt=%%s\nglobal=%%s\nsystem=%%s\ncount=%%s\naskpass=%%s\n' "$*" "$PWD" "$HOME" "$GIT_TERMINAL_PROMPT" "$GIT_CONFIG_GLOBAL" "$GIT_CONFIG_SYSTEM" "$GIT_CONFIG_COUNT" "$GIT_ASKPASS" > %s
printf '%%s' %s
exit %d
`, log, outputLiteral, exitCode)
	testfixture.WriteExecutable(t, filepath.Join(h.bin, "git"), script)
}

func shellQuoteForTest(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func captureLatestRevision(t *testing.T) (string, error, string) {
	t.Helper()
	previousMode := console.Verbose
	console.Verbose = true
	defer func() { console.Verbose = previousMode }()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stderr
	os.Stderr = w
	revision, callErr := LatestRevision()
	_ = w.Close()
	os.Stderr = previous
	diagnostic, readErr := io.ReadAll(r)
	_ = r.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	return revision, callErr, string(diagnostic)
}

func TestLatestRevisionUsesNixNormally(t *testing.T) {
	h := newFallbackHarness(t)
	t.Setenv("NIX_FIXTURE", "normal")
	revision, err, stderr := captureLatestRevision(t)
	if err != nil || revision != fallbackTestRev || stderr != "warning: using cache\n" {
		t.Fatalf("latestRevision() = %q, %v, stderr %q", revision, err, stderr)
	}
	if _, err := os.Stat(h.gitLog); !os.IsNotExist(err) {
		t.Fatalf("git fallback unexpectedly ran: %v", err)
	}
}

func TestLatestRevisionUsesIsolatedGitOnlyForRateLimit(t *testing.T) {
	h := newFallbackHarness(t)
	project := filepath.Join(h.root, "project")
	gitDir := filepath.Join(project, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte("[url \"https://bad.invalid/\"]\n\t insteadOf = https://github.com/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previousDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(project); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(previousDir)
	t.Setenv("NIX_FIXTURE", "rate")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.https://bad.invalid/.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/")
	t.Setenv("GIT_ASKPASS", "/bin/false")
	h.installGit(t, fallbackTestRev+"\trefs/heads/nixpkgs-unstable\n", 0)
	revision, callErr, stderr := captureLatestRevision(t)
	if callErr != nil || revision != fallbackTestRev {
		t.Fatalf("fallback result = %q, %v (stderr %q)", revision, callErr, stderr)
	}
	if !strings.Contains(stderr, "git ls-remote") {
		t.Fatalf("missing fallback notice: %q", stderr)
	}
	log, err := os.ReadFile(h.gitLog)
	if err != nil {
		t.Fatal(err)
	}
	text := string(log)
	if !strings.Contains(text, "args=ls-remote --exit-code --refs https://github.com/NixOS/nixpkgs.git refs/heads/nixpkgs-unstable") {
		t.Fatalf("unexpected git invocation: %s", text)
	}
	if strings.Contains(text, "pwd="+project) || !strings.Contains(text, "global=/dev/null") || !strings.Contains(text, "system=/dev/null") || !strings.Contains(text, "prompt=0") {
		t.Fatalf("git config/auth isolation failed: %s", text)
	}
	if strings.Contains(text, "count=1") || strings.Contains(text, "askpass=/bin/false") {
		t.Fatalf("inherited git configuration or askpass leaked: %s", text)
	}
}

func TestLatestRevisionRejectsInvalidGitOutput(t *testing.T) {
	invalid := []string{
		"0123456789abcdef0123456789abcdef0123456\trefs/heads/nixpkgs-unstable\n",
		fallbackTestRev + "\trefs/heads/master\n",
		fallbackTestRev + "\trefs/heads/nixpkgs-unstable\n" + fallbackTestRev + "\trefs/heads/nixpkgs-unstable\n",
		fallbackTestRev + "\textra\trefs/heads/nixpkgs-unstable\n",
	}
	for i, output := range invalid {
		t.Run(fmt.Sprintf("case-%d", i), func(t *testing.T) {
			h := newFallbackHarness(t)
			t.Setenv("NIX_FIXTURE", "rate")
			h.installGit(t, output, 0)
			if revision, err, stderr := captureLatestRevision(t); err == nil || revision != "" || !strings.Contains(stderr, apiRateLimitMarker) {
				t.Fatalf("invalid reply accepted: %q, %v, stderr %q", revision, err, stderr)
			}
		})
	}
}

func TestLatestRevisionDoesNotFallbackForOtherErrors(t *testing.T) {
	h := newFallbackHarness(t)
	t.Setenv("NIX_FIXTURE", "other")
	_, err, stderr := captureLatestRevision(t)
	if err == nil || !strings.Contains(stderr, "HTTP error 403 Forbidden") {
		t.Fatalf("Nix diagnostic was not preserved: %v, stderr %q", err, stderr)
	}
	if _, err := os.Stat(h.gitLog); !os.IsNotExist(err) {
		t.Fatalf("git fallback ran for unrelated error: %v", err)
	}
}

func TestRateLimitDetectionRequiresGitHubAndRateLimitText(t *testing.T) {
	if !isGitHubRateLimit("https://api.github.com/repo HTTP 403: API rate limit exceeded") {
		t.Fatal("GitHub API rate limit was not detected")
	}
	for _, diagnostic := range []string{
		"https://api.github.com/repo HTTP 403 Forbidden",
		"https://api.example.com/repo HTTP 403: API rate limit exceeded",
		"https://github.com/repo API rate limit exceeded",
		"HTTP 403 Forbidden",
	} {
		if isGitHubRateLimit(diagnostic) {
			t.Fatalf("unrelated error triggered fallback: %q", diagnostic)
		}
	}
}

func TestLatestRevisionGitFallbackHasTimeout(t *testing.T) {
	h := newFallbackHarness(t)
	t.Setenv("NIX_FIXTURE", "rate")
	childPIDPath := filepath.Join(h.root, "child.pid")
	testfixture.WriteExecutable(t, filepath.Join(h.bin, "git"), "#!/bin/sh\n/bin/sleep 30 &\nprintf '%s\\n' $! > "+shellQuoteForTest(childPIDPath)+"\nwait\n")
	previousTimeout := gitRevisionTimeout
	// Allow the shell to start its child even while other test builds are busy.
	gitRevisionTimeout = 3 * time.Second
	t.Cleanup(func() { gitRevisionTimeout = previousTimeout })
	started := time.Now()
	_, err, stderr := captureLatestRevision(t)
	// Include Nix startup and scheduling delays, but catch a wait for the full 30s.
	if elapsed := time.Since(started); elapsed > 15*time.Second {
		t.Fatalf("fallback timeout took too long: %s", elapsed)
	}
	if err == nil || !strings.Contains(stderr, "did not finish within "+gitRevisionTimeout.String()) || !strings.Contains(stderr, apiRateLimitMarker) {
		t.Fatalf("fallback timeout not enforced: %v, stderr %q", err, stderr)
	}
	pidBytes, err := os.ReadFile(childPIDPath)
	if err != nil {
		t.Fatalf("child PID was not recorded: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if err != nil {
		t.Fatalf("invalid child PID %q: %v", pidBytes, err)
	}
	// The OS may reap the grandchild just after Wait returns for Git.
	until := time.Now().Add(time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if err != nil || time.Now().After(until) {
			t.Fatalf("child process %d is still running (kill -0 error: %v)", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
