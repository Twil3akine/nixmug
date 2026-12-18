package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nixmug/internal/backup"
)

func TestTransferChecklistChoices(t *testing.T) {
	m := transferMedia{
		Copies:      []backup.Generation{{Name: "local", Items: []backup.Item{{Kind: "bundle", Path: "Applications/Unlisted.app"}}}},
		Archives:    []transferArchive{{File: "stored.dmg", label: "Stored"}, {File: "driver.pkg", label: "Driver"}},
		ArchiveOnly: []string{"stored"},
		Tools:       []transferTool{{Name: "example", Provider: "npm", Version: "1.2.3"}},
	}
	var out bytes.Buffer
	m.mediaChoices(&out)
	m.checklist(&out, nil)
	for _, text := range []string{"Choose apps (1)", "Unlisted", "Archive only  stored", "PKG installers", "Driver", "example@1.2.3", "mug sync --external --dry-run", "Nix settings"} {
		if !strings.Contains(out.String(), text) {
			t.Fatalf("missing %q: %s", text, out.String())
		}
	}
}

func TestExportPreviewGroupsPurchasesWithoutWriting(t *testing.T) {
	h := newMugHarness(t)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	path := configPath(paths)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const config = "[app_store]\n\"org.example.demo\" = \"Demo\"\n\"org.example.editor\" = \"Editor\"\n"
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(h.home, "new")
	code, out, diagnostic := h.invoke(t, h.home, "export", dest, "--dry-run")
	if code != 0 || !strings.Contains(out, "Follow-up checklist (1)") || !strings.Contains(out, "App Store (2 apps)") || !strings.Contains(out, "Demo, Editor") {
		t.Fatalf("%s%s", out, diagnostic)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != config {
		t.Fatal("preview changed configuration")
	}
	for _, p := range []string{dest, paths.LockFile, paths.LockPath} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("unexpected write: %s", p)
		}
	}
}

func TestServicePreparationDoesNotRunOrDiscloseDependencies(t *testing.T) {
	home := t.TempDir()
	job := userService{program: "/usr/bin/python3", script: filepath.Join(home, "private.py")}
	if got := servicePreparation(home, job); !strings.Contains(got, "Missing or unreadable script") || strings.Contains(got, home) {
		t.Fatal(got)
	}
	if err := os.WriteFile(job.script, []byte("exit 1"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		job  userService
		want string
	}{
		{job, "Copy the script"},
		{userService{directory: home}, "project"},
		{userService{program: "/Applications/Test.app/Contents/MacOS/helper"}, "app helper"},
		{userService{profile: filepath.Join(home, "secret.yaml")}, "Missing or unreadable configuration file"},
		{userService{program: "/bin/true"}, "unverified"},
	} {
		if got := servicePreparation(home, tc.job); !strings.Contains(got, tc.want) || strings.Contains(got, home) || strings.Contains(got, "private.py") || strings.Contains(got, "secret.yaml") {
			t.Fatal(got)
		}
	}
}
