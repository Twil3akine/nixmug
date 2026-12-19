package macapp

import "testing"

func TestReleaseURLChangesOnlyLiteralPathFields(t *testing.T) {
	src := "https://v1.2.example.com/v1.2/MyApp-1.2-12345.zip"
	got, err := ReleaseURL(src, "1.2", "12345", "1.3", "12346")
	if err != nil || got != "https://v1.2.example.com/v1.3/MyApp-1.3-12346.zip" {
		t.Fatalf("got %s (%v)", got, err)
	}
	for _, bad := range []string{"http://example.com/1.2.dmg", "https://user@example.com/1.2", "https://example.com/current", src + "?signature=1.2", src + "#v1.2"} {
		if _, err := ReleaseURL(bad, "1.2", "", "1.3", ""); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestInstalledReleaseUsesOnlyDistinctBuildFieldsInThePath(t *testing.T) {
	for _, test := range []struct{ path, build, nextBuild, want string }{
		{"Tool-1.2.3.zip", "1.2.3", "1.3.0", "Tool-1.3.0.zip"},
		{"Tool-1.2.3.zip", "2026", "2027", "Tool-1.3.0.zip"},
		{"Tool-1.2.3-2048.zip", "2048", "2049", "Tool-1.3.0-2049.zip"},
	} {
		const host = "https://2026.example.org/"
		got, err := installedReleaseURL(Record{SourceURL: host + test.path, BundleVersion: "1.2.3", BundleBuild: test.build}, diskIdentity{Version: "1.3.0", Build: test.nextBuild})
		if err != nil || got != host+test.want {
			t.Fatalf("got %q, %v for %s", got, err, test.path)
		}
	}
	if got, err := ReleaseURL("https://example.org/1.2.3/app.zip", "1.2.3", "1.2.3", "2.0.0", "2.0.0"); err != nil || got != "https://example.org/2.0.0/app.zip" {
		t.Fatal(got, err)
	}
}
