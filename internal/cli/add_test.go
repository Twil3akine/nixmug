package cli

import (
	"os"
	"testing"
)

func TestAddDispatch(t *testing.T) {
	h := newMugHarness(t)
	dir, _ := newProjectDirs(t)
	for _, args := range [][]string{
		{"add"},
		{"add", "ripgrep", "Example.app"},
		{"add", "ripgrep", "--apply"},
		{"add", "example.pkg", "ripgrep"},
		{"add", "--app", "foo", "bar"},
	} {
		if code, _, _ := h.invoke(t, dir, args...); code == 0 {
			t.Fatalf("accepted %q", args)
		}
	}
	if _, err := os.Stat(h.logFile); !os.IsNotExist(err) {
		t.Fatal("invalid requests must not run Nix")
	}
	if code, _, stderr := h.invoke(t, dir, "add", "ripgrep"); code != 0 || h.lock(t)["ripgrep"] != revOne {
		t.Fatalf("add failed: %s", stderr)
	}
}

func TestSnapshotName(t *testing.T) {
	for name, want := range map[string]string{"My App.app": "my-app", "Config.app": "app-org-example", "⭐.app": "app-org-example"} {
		if got := snapshotName("/Applications/"+name, "org.example"); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}
