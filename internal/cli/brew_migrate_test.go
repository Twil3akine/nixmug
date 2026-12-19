package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrewPreviewChecksDirectNameBeforeImport(t *testing.T) {
	cfg, err := parseConfig([]byte("[transfer_apps]\ndirect-org-example-demo = \"archive\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	plan := brewCask{token: "demo", app: "/Applications/Demo.app"}
	saved := cfg.transferredNames()
	if err := plan.checkImportNames("org.example.Demo", "", saved); err == nil ||
		!strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "mug app recovery direct-org-example-demo") {
		t.Fatalf("missed the direct archive name: %v", err)
	}
	if err := plan.checkImportNames("org.example.Demo", "existing-import", saved); err != nil {
		t.Fatalf("a retry keeps the existing name: %v", err)
	}
}

func TestBrewConfigRemovesOnlyMatchingDeclaration(t *testing.T) {
	for _, list := range []string{`["demo"]`, `['other', "demo"]`, "[\n  \"demo\",\n  \"other\",\n]", "[\n  \"demo\", # keep this comment\n  \"other\",\n]"} {
		raw := []byte("[providers]\ncask = " + list + "\nnpm = [\"example\"]\n# \"demo\"\n")
		cfg, err := parseConfig(raw)
		if err != nil {
			t.Fatal(err)
		}
		next, err := cfg.withoutCask("demo")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(next.raw), "\n  \n") {
			t.Fatalf("left a whitespace-only line: %s", next.raw)
		}
		if _, exists := next.providers["demo"]; exists || next.providers["example"].kind != "npm" || strings.Contains(list, "other") != (next.providers["other"].kind == "cask") || !strings.Contains(string(next.raw), "# \"demo\"") || strings.Count(list, "#") != strings.Count(string(next.raw), "#")-1 {
			t.Fatalf("unexpected config: %s", next.raw)
		}
	}
}

func fixtureCask(t *testing.T, prefix, token, artifacts string) string {
	t.Helper()
	dir := filepath.Join(prefix, "Caskroom", token)
	for _, sub := range []string{".metadata", "1.0"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	data := fmt.Sprintf(`{"source":{"version":"1.0","tap":"homebrew/cask"},"uninstall_flight_blocks":false,"runtime_dependencies":{},"uninstall_artifacts":%s}`, artifacts)
	if err := os.WriteFile(filepath.Join(dir, ".metadata", "INSTALL_RECEIPT.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestBrewReceiptRequiresUnambiguousArtifacts(t *testing.T) {
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := fixtureCask(t, prefix, "demo", `[{"app":["Demo.app"]},{"zap":[{}]}]`)
	link := filepath.Join(dir, "1.0", "Demo.app")
	if err := os.Symlink("/Applications/Demo.app", link); err != nil {
		t.Fatal(err)
	}
	plan, err := readBrewCask(prefix, "demo")
	if err != nil || plan.app != "/Applications/Demo.app" {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	for _, artifacts := range []string{`[{"app":["Demo.app"]},{"binary":["tool"]}]`, `[{"app":["Demo.app"]},{"app":["Other.app"]}]`, `[{"app":["../Demo.app"]}]`, `[{"app":["Demo.app"]},{"uninstall":[{"unexpected":"com.example.demo"}]}]`} {
		fixtureCask(t, prefix, "demo", artifacts)
		if _, err := readBrewCask(prefix, "demo"); err == nil {
			t.Errorf("accepted: %s", artifacts)
		}
	}
	pkg := fixtureCask(t, prefix, "installer", `[{"uninstall":[{"pkgutil":"com.example.demo"}]}]`)
	p := filepath.Join(pkg, "1.0", "Demo.pkg")
	if err := os.WriteFile(p, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	if plan, err := readBrewCask(prefix, "installer"); err != nil || plan.pkg != p || plan.receiptID != "com.example.demo" {
		t.Fatalf("pkg: %+v %v", plan, err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "1.0", "other.pkg"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readBrewCask(prefix, "installer"); err == nil {
		t.Fatal("multiple PKGs accepted")
	}
}

func TestBrewApplyRequiresExplicitNames(t *testing.T) {
	h := newMugHarness(t)
	for _, args := range [][]string{{"--apply"}, {"--apply", "--apply", "demo"}, {"--from", "./demo.dmg", "a", "b"}, {"--from", "./demo.dmg"}, {"../apps"}, {"--force"}} {
		code, _, _ := h.invoke(t, t.TempDir(), append([]string{"migrate", "--brew"}, args...)...)
		if code != 2 {
			t.Fatalf("%v: exit %d", args, code)
		}
	}
}

func TestBrewRecoveryUsesInstalledBuildWithoutChangingHost(t *testing.T) {
	meta := []byte(`{"token":"demo","version":"4.2,205","url":"https://demo4.2.example.com/apps/4.2-205/Example.zip"}`)
	got, err := brewRecoveryURL(meta, "demo", inventoryPlist{Version: "4.1", Build: "200"}, "26.2")
	if err != nil || got != "https://demo4.2.example.com/apps/4.1-200/Example.zip" {
		t.Fatalf("got %q: %v", got, err)
	}
	variant := []byte(`{"token":"demo","version":"4.2","url":"https://example.org/x-4.2.dmg","variations":{"arm64_tahoe":{"version":"4.3","url":"https://example.org/mac-4.3.dmg"}}}`)
	got, err = brewRecoveryURL(variant, "demo", inventoryPlist{Version: "4.1"}, "26.2")
	if err != nil || got != "https://example.org/mac-4.1.dmg" {
		t.Fatalf("wrong platform archive: %s %v", got, err)
	}
	if _, err := brewRecoveryURL(meta, "demo", inventoryPlist{Version: "../../", Build: "200"}, "26.2"); err == nil {
		t.Fatal("unsafe substitution")
	}
}
