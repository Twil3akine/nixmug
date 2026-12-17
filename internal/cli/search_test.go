package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/testfixture"
)

func TestSearchAndMissingPackageHint(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	script := `#!/bin/sh
case "$1" in
  eval) echo '[{"name":"ripgrep","version":"16.0.0"}]' ;;
  flake) printf '{"locked":{"rev":"%s"}}' "$NIXMUG_TEST_REV" ;;
  build)
    case "$4" in
      *ripgrpe) echo "error: flake '...' does not provide attribute 'legacyPackages.aarch64-darwin.ripgrpe'" >&2
                echo '  Did you mean ripgrep?' >&2 ;;
      *) echo 'network unavailable' >&2 ;;
    esac
    exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(h.fakeBin, "nix"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if code, out, err := h.invoke(t, dir, "search", "rip"); code != 0 || !strings.Contains(out, "ripgrep") || !strings.Contains(out, "16.0.0") {
		t.Fatalf("search: %d %s %s", code, out, err)
	}
	if code, _, err := h.invoke(t, dir, "add", "ripgrpe"); code == 0 || !strings.Contains(err, "Did you mean ripgrep?") || strings.Contains(err, "legacyPackages") || strings.Contains(err, "Retry:") {
		t.Fatalf("unknown package: %d %q", code, err)
	}
	if code, _, err := h.invoke(t, dir, "add", "ripgrep"); code == 0 || !strings.Contains(err, "network unavailable") || strings.Contains(err, "package not found") {
		t.Fatalf("build error: %d %q", code, err)
	}
}

func TestSearchFallsBackOnceOnGitHubLimits(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	testfixture.WriteExecutable(t, filepath.Join(h.fakeBin, "nix"), `#!/bin/sh
case "$3" in
  *"/$NIXMUG_TEST_REV#"*) echo '[{"name":"nodejs","version":"22"}]' ;;
  *) echo 'https://api.github.com/ HTTP 403 API rate limit exceeded' >&2; exit 1 ;;
esac
`)
	code, _, err := h.invoke(t, dir, "search", "node")
	if code == 0 || !strings.Contains(err, "GitHub") || !strings.Contains(err, "later") || strings.Contains(err, "api.github.com") {
		t.Fatalf("without Git: %d %q", code, err)
	}
	testfixture.WriteExecutable(t, filepath.Join(h.fakeBin, "git"), `#!/bin/sh
printf '%s\t%s\n' `+revOne+` refs/heads/nixpkgs-unstable
`)
	if code, out, err := h.invoke(t, dir, "search", "node"); code != 0 || !strings.Contains(out, "nodejs") || err != "" {
		t.Fatalf("fallback: %d %q %q", code, out, err)
	}
	if code, out, err := h.invoke(t, dir, "-v", "search", "node"); code != 0 || !strings.Contains(out, "nodejs") || !strings.Contains(err, "git ls-remote") {
		t.Fatalf("verbose fallback: %d %q %q", code, out, err)
	}
}
