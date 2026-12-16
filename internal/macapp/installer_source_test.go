package macapp

import "testing"

func TestInstallerTemplateOnlyReplacesPath(t *testing.T) {
	got, err := InstallerURL("https://example.com/v{version}/tool-{version}.dmg", "1.2.3")
	if err != nil || got != "https://example.com/v1.2.3/tool-1.2.3.dmg" {
		t.Fatal(got, err)
	}
	for _, s := range []string{"https://{version}.example.com/installer.pkg", "https://127.0.0.1/{version}.pkg", "https://example.com/latest.pkg", "https://example.com/a?version={version}", "https://example.com/{version}/../tool.pkg", "https://example.com/{version}.pkg?a=b"} {
		if _, err := InstallerURL(s, "1.2.3"); err == nil {
			t.Fatal(s)
		}
	}
	if _, err := InstallerURL("https://example.com/{version}.pkg", "../../trap"); err == nil {
		t.Fatal("injected path")
	}
}
