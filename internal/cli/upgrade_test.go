package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/testfixture"
)

func TestUpgradeVerifiesNewAliasTarget(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	if code, _, err := h.invoke(t, dir, "install", "nodejs@22", "--as", "node22"); code != 0 {
		t.Fatal(err)
	}
	link := filepath.Join(h.publicBin, "node22")
	before, err := os.Readlink(link)
	if err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	h.setenv(t, "NIXMUG_TEST_NODE_VERSION", "22.25.0")
	h.setenv(t, "NIXMUG_TEST_MAIN_PROGRAM", "missing-command")
	if code, _, _ := h.invoke(t, dir, "upgrade", "node22"); code == 0 {
		t.Error("upgrade accepted a main program missing from the new build")
	}
	if after, err := os.Readlink(link); err != nil || after != before || h.lock(t)["node22"] != revOne {
		t.Fatalf("failed upgrade changed alias: %q %v", after, err)
	}
	h.setenv(t, "NIXMUG_TEST_MAIN_PROGRAM", "npm")
	if code, _, err := h.invoke(t, dir, "upgrade", "node22"); code != 0 {
		t.Fatal(err)
	}
	if after, err := filepath.EvalSymlinks(link); err != nil || filepath.Base(after) != "npm" {
		t.Fatalf("alias missed the new main program: %q %v", after, err)
	}
}

func TestUpgradeSameRevisionDoesNotPublishBrokenCommand(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	installRipgrep(t, h, dir)
	for _, p := range []string{filepath.Join(h.publicBin, "rg"), filepath.Join(filepath.Dir(h.stateFile), "ripgrep-"+revOne)} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	code, out, stderr := h.invoke(t, dir, "upgrade", "ripgrep")
	if code == 0 || strings.Contains(out, "is up to date") || !strings.Contains(stderr, "mug sync") {
		t.Fatalf("missing executable reported as current: %d %s %s", code, out, stderr)
	}
	if _, err := os.Lstat(filepath.Join(h.publicBin, "rg")); !os.IsNotExist(err) {
		t.Fatal("published a dangling link")
	}
}

func TestUpgradeHoldsOnlyPackageWithFailedVersionLookup(t *testing.T) {
	for _, tc := range []struct {
		name, rev, result string
	}{
		{"current unavailable", revOne, "exit 1"},
		{"candidate unavailable", revTwo, "exit 1"},
		{"version missing", revTwo, "echo 'error: attribute version missing' >&2; exit 1"},
		{"bad response", revTwo, "echo nope; exit 0"},
		{"incomparable", revTwo, "echo '\"custom\"'; exit 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newMugHarness(t)
			dir := t.TempDir()
			h.setenv(t, "PATH", h.publicBin+string(os.PathListSeparator)+h.fakeBin)
			h.setenv(t, "NIXMUG_TEST_NODE_VERSION", "23.5.0")
			if code, _, err := h.invoke(t, dir, "install", "nodejs", "ripgrep"); code != 0 {
				t.Fatal(err)
			}
			node := filepath.Join(h.publicBin, "node")
			before, err := os.Readlink(node)
			if err != nil {
				t.Fatal(err)
			}
			failVersionEval(t, h, "nodejs", tc.rev, tc.result)
			h.setenv(t, "NIXMUG_TEST_REV", revTwo)
			h.setenv(t, "NIXMUG_TEST_NODE_VERSION", "20.5.0")
			code, out, stderr := h.invoke(t, dir, "upgrade", "nodejs", "ripgrep")
			if code != 1 || !strings.Contains(stderr, "Upgrade canceled for nodejs") ||
				!strings.Contains(stderr, "Retry: nixmug upgrade nodejs\n") || strings.Contains(out, "nodejs upgraded") {
				t.Fatalf("expected a retry for nodejs only: %d %s %s", code, out, stderr)
			}
			if after, err := os.Readlink(node); err != nil || after != before {
				t.Fatalf("changed node link: %s, %v", after, err)
			}
			if got := h.lock(t); got["nodejs"] != revOne || got["ripgrep"] != revTwo {
				t.Fatalf("unexpected revisions: %v", got)
			}
			if roots, err := filepath.Glob(filepath.Join(filepath.Dir(h.stateFile), "nodejs-"+revTwo+"*")); err != nil || len(roots) != 0 {
				t.Fatalf("uncommitted root: %v, %v", roots, err)
			}
		})
	}
}

func TestFailedVersionCheckPreservesDistinctRollbackAndAllowsRetry(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	h.setenv(t, "PATH", h.publicBin+string(os.PathListSeparator)+h.fakeBin)
	installRipgrep(t, h, dir)
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	if code, _, err := h.invoke(t, dir, "upgrade", "ripgrep"); code != 0 {
		t.Fatal(err)
	}
	before, err := os.ReadFile(h.stateFile)
	if err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "NIXMUG_TEST_REV", revThree)
	failVersionEval(t, h, "ripgrep", revThree, "exit 1")
	if code, _, _ := h.invoke(t, dir, "upgrade", "ripgrep"); code != 1 {
		t.Fatal("unverified rebuild accepted")
	}
	if after, err := os.ReadFile(h.stateFile); err != nil || string(before) != string(after) {
		t.Fatalf("failed lookup changed package history: %v", err)
	}
	// A rebuild at a different store path has the same upstream version.
	script := strings.ReplaceAll(fakeNixScript, "14.1.2", "14.1.1")
	testfixture.WriteExecutable(t, filepath.Join(h.fakeBin, "nix"), script)
	code, out, stderr := h.invoke(t, dir, "upgrade", "ripgrep")
	if code != 0 || h.lock(t)["ripgrep"] != revThree {
		t.Fatalf("retry failed: %s", stderr)
	}
	if !strings.Contains(out, "new build of the same version") || strings.Contains(out, "ripgrep upgraded") {
		t.Fatalf("misleading rebuild message: %s", out)
	}
	if code, _, err := h.invoke(t, dir, "rollback", "ripgrep"); code != 0 || h.lock(t)["ripgrep"] != revOne {
		t.Fatalf("rollback to the previous distinct version failed: %s", err)
	}
}

func TestUpgradeChecksNumericVersionsOutsideSemver(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	h.setenv(t, "NIXMUG_TEST_NODE_VERSION", "26.06")
	if code, _, err := h.invoke(t, dir, "install", "nodejs"); code != 0 {
		t.Fatal(err)
	}
	h.setenv(t, "NIXMUG_TEST_OLD_NODE_VERSION", "26.06")
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	h.setenv(t, "NIXMUG_TEST_NODE_VERSION", "25.01")
	if code, _, err := h.invoke(t, dir, "upgrade", "nodejs"); code != 1 || !strings.Contains(err, "older") || h.lock(t)["nodejs"] != revOne {
		t.Fatalf("numeric downgrade was not blocked: %d, %s", code, err)
	}
	h.setenv(t, "NIXMUG_TEST_NODE_VERSION", "26.10")
	if code, _, err := h.invoke(t, dir, "upgrade", "nodejs"); code != 0 || h.lock(t)["nodejs"] != revTwo {
		t.Fatalf("numeric upgrade failed: %d, %s", code, err)
	}
}

func failVersionEval(t *testing.T, h *mugHarness, attr, rev, result string) {
	t.Helper()
	needle := "    if [ \"$field\" = mainProgram ]"
	rule := "    case \"$rev:$attr:$field\" in " + rev + ":" + attr + ":version) " + result + " ;; esac\n"
	script := strings.Replace(fakeNixScript, needle, rule+needle, 1)
	if script == fakeNixScript {
		t.Fatal("version fixture did not match")
	}
	testfixture.WriteExecutable(t, filepath.Join(h.fakeBin, "nix"), script)
}
