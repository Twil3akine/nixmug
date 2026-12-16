package cli

import (
	"os"
	"runtime/debug"
	"strings"
	"testing"
)

func TestBuildLabel(t *testing.T) {
	const revision = "123456789abc123456789abc123456789abc1234"
	if got := buildLabel("", nil); got != "NixMug "+sourceVersion {
		t.Errorf("missing build information: %q", got)
	}
	if got := buildLabel("v1.2.3", nil); got != "NixMug v1.2.3" {
		t.Errorf("archive release: %q", got)
	}
	for _, tc := range []struct {
		version, override, modified, want string
	}{
		{"(devel)", "", "false", "NixMug " + sourceVersion + " (12345678)"},
		{"v0.0.0-20261216100648-123456789abc+dirty", "", "true", "NixMug " + sourceVersion + " (12345678, untagged, modified)"},
		{"v0.1.1-0.20261216100648-123456789abc", "", "false", "NixMug " + sourceVersion + " (12345678, untagged)"},
		{"v1.2.3-rc.1", "", "false", "NixMug v1.2.3-rc.1 (12345678)"},
		{"v1.0.0", "", "false", "NixMug v1.0.0 (12345678)"},
		{"(devel)", "v1.2.3", "false", "NixMug v1.2.3 (12345678)"},
	} {
		info := &debug.BuildInfo{
			Main: debug.Module{Version: tc.version},
			Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: revision},
				{Key: "vcs.modified", Value: tc.modified},
			},
		}
		if got := buildLabel(tc.override, info); got != tc.want {
			t.Errorf("version %q with override %q: got %q, want %q", tc.version, tc.override, got, tc.want)
		}
	}
}

func TestVersionNeedsNoStateOrExternalCommands(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	h.setenv(t, "PATH", dir)
	h.setenv(t, "HOME", "")
	var version string
	for _, flag := range []string{"--version", "-V", "version"} {
		code, out, err := h.invoke(t, dir, flag)
		if code != 0 || err != "" || !strings.HasPrefix(out, "NixMug ") || strings.Count(out, "\n") != 1 {
			t.Fatalf("%s returned %d, %q, %q", flag, code, out, err)
		}
		if version != "" && version != out {
			t.Fatalf("inconsistent versions: %q and %q", version, out)
		}
		version = out
	}
	if code, _, _ := h.invoke(t, dir, "--version", "codex"); code != 2 {
		t.Fatalf("unexpected arguments returned %d", code)
	}
	if _, err := os.Stat(h.stateFile); !os.IsNotExist(err) {
		t.Fatalf("version touched state: %v", err)
	}
}
