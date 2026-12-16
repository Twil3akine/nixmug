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
