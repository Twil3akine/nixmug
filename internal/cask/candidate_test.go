package cask

import (
	"encoding/json"
	"strings"
	"testing"

	"nixmug/internal/testfixture"
)

func TestMacOSVariationDoesNotInheritAnotherVersionsBundleMetadata(t *testing.T) {
	for _, tc := range []struct{ override, build, short string }{
		{`"bundle_version":null,"bundle_short_version":null`, "", ""},
		{`"version":"2.0"`, "", ""},
		{`"version":"2.0","bundle_short_version":"2.0.1"`, "", "2.0.1"},
		{`"url":"https://vendor.example/tahoe.dmg"`, "15", "1.2.3"},
	} {
		raw := testfixture.Cask(`,"bundle_version":"15","bundle_short_version":"1.2.3","variations":{"arm64_tahoe":{` + tc.override + `}}`)
		got, err := Parse(raw, "demo", "26.2")
		if err != nil || got.BundleVersion != tc.build || got.BundleShortVersion != tc.short {
			t.Errorf("%s: got %q %q %v", tc.override, got.BundleVersion, got.BundleShortVersion, err)
		}
	}
}

func TestParseCandidateAcceptsPlainDMG(t *testing.T) {
	raw := testfixture.Cask(`,"depends_on":{"macos":{">=":["13"]}}`)
	got, err := Parse(raw, "demo", "26.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.BundleName != "Demo.app" || got.Version != "1.2.3" || got.URL != "https://vendor.example/Demo.dmg" {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestVariationOverridesPlatformSpecificFields(t *testing.T) {
	raw := testfixture.Cask(`,"variations":{"arm64_tahoe":{"url":"https://vendor.example/tahoe.dmg","sha256":"` + strings.Repeat("b", 64) + `","artifacts":[{"app":["Tahoe.app"],"target":"/Applications/Tahoe.app"}]},"arm64_sequoia":{"url":"https://vendor.example/old.dmg"}}`)
	got, err := Parse(raw, "demo", "26.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://vendor.example/tahoe.dmg" || got.SHA256 != strings.Repeat("b", 64) || got.BundleName != "Tahoe.app" {
		t.Fatalf("variation not applied: %+v", got)
	}
}
func TestRejectsNoCheckAndChromeLike(t *testing.T) {
	raw := testfixture.Cask(``)
	raw = json.RawMessage(strings.Replace(string(raw), strings.Repeat("a", 64), "no_check", 1))
	if _, err := Parse(raw, "demo", "26.2"); err == nil {
		t.Fatal("accepted no_check")
	}
}
func TestRejectsUnsafeOrUnsupportedCasks(t *testing.T) {
	cases := map[string]string{
		"non-https":              strings.Replace(string(testfixture.Cask(``)), "https://vendor.example/Demo.dmg", "http://vendor.example/Demo.dmg", 1),
		"unsafe-path":            strings.Replace(string(testfixture.Cask(``)), "Demo.dmg", "../Demo.dmg", 1),
		"not-dmg":                strings.Replace(string(testfixture.Cask(``)), "Demo.dmg", "Demo.zip", 1),
		"disabled":               strings.Replace(string(testfixture.Cask(``)), `"disabled":false`, `"disabled":true`, 1),
		"deprecated":             strings.Replace(string(testfixture.Cask(``)), `"deprecated":false`, `"deprecated":true`, 1),
		"wrong-platform":         strings.Replace(string(testfixture.Cask(``)), `"arm64_tahoe"`, `"arm64_sequoia"`, 1),
		"extra-binary":           strings.Replace(string(testfixture.Cask(``)), `{"zap":[{}]}`, `{"binary":["tool"]}`, 1),
		"extra-app":              strings.Replace(string(testfixture.Cask(``)), `{"zap":[{}]}`, `{"app":["Other.app"]}`, 1),
		"duplicate-app":          strings.Replace(string(testfixture.Cask(``)), `{"zap":[{}]}`, `{"app":["Demo.app"]}`, 1),
		"url-specs":              strings.Replace(string(testfixture.Cask(``)), `"url_specs":{}`, `"url_specs":{"verified":true}`, 1),
		"formula-dependency":     strings.Replace(string(testfixture.Cask(``)), `"depends_on":{"macos":{}}`, `"depends_on":{"formula":["helper"]}`, 1),
		"pkg-container":          strings.Replace(string(testfixture.Cask(``)), `"container":null`, `"container":{"type":"pkg"}`, 1),
		"unsafe-app-target":      strings.Replace(string(testfixture.Cask(``)), `"target":"/Applications/Demo.app"`, `"target":"/Applications/../Evil.app"`, 1),
		"renamed-app-target":     strings.Replace(string(testfixture.Cask(``)), `"target":"/Applications/Demo.app"`, `"target":"/Applications/Other.app"`, 1),
		"unknown-root-field":     strings.Replace(string(testfixture.Cask(``)), `"token":"demo"`, `"token":"demo","preflight_steps":[{}]`, 1),
		"unsupported-root-field": strings.Replace(string(testfixture.Cask(``)), `"token":"demo"`, `"token":"demo","future_installer":true`, 1),
		"invalid-macos-version":  strings.Replace(string(testfixture.Cask(`,"depends_on":{"macos":{">=":["13"]}}`)), `"13"`, `"not-a-version"`, 1),
		"missing-arm64-platform": strings.Replace(string(testfixture.Cask(``)), `"arm64_tahoe"`, `"intel_tahoe"`, 1),
		"variation-preflight":    strings.Replace(string(testfixture.Cask(`,"variations":{"arm64_tahoe":{"preflight_steps":[{}]}}`)), `"preflight_steps":[{}]`, `"preflight_steps":[{}]`, 1),
		"variation-unknown":      strings.Replace(string(testfixture.Cask(`,"variations":{"arm64_tahoe":{"future_installer":true}}`)), `"future_installer":true`, `"future_installer":true`, 1),
		"variation-url-specs":    strings.Replace(string(testfixture.Cask(`,"variations":{"arm64_tahoe":{"url_specs":{"verified":true}}}`)), `"verified":true`, `"verified":true`, 1),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(json.RawMessage(raw), "demo", "26.2"); err == nil {
				t.Fatal("accepted unsafe candidate")
			}
		})
	}
}
func TestRejectsTokenMismatchAndBadInput(t *testing.T) {
	if _, err := Parse(testfixture.Cask(``), "other", "26.2"); err == nil {
		t.Fatal("accepted token mismatch")
	}
	if _, err := Parse(testfixture.Cask(`,"variations":{"arm64_tahoe":{"url":null}}`), "demo", "26.2"); err == nil {
		t.Fatal("accepted null target variation")
	}
}

func TestCaskMaximumUsesSpecifiedReleasePrecision(t *testing.T) {
	for _, tc := range []struct {
		limit string
		ok    bool
	}{
		{"15", true}, {"15.2", true}, {"15.2.1", true}, {"16", true},
		{"14", false}, {"15.1", false}, {"15.2.0", false}, {"unknown", false},
	} {
		raw := json.RawMessage(`{"macos":{"<=":["` + tc.limit + `"]}}`)
		if err := validateCaskDependencies(raw, [3]int{15, 2, 1}); (err == nil) != tc.ok {
			t.Errorf("macOS 15.2.1 with maximum %q: %v", tc.limit, err)
		}
	}
}

func TestRejectsMacOSMinimumAboveRequestedVersion(t *testing.T) {
	raw := testfixture.Cask(`,"depends_on":{"macos":{">=":["27"]}}`)
	if _, err := Parse(raw, "demo", "26.2.0"); err == nil {
		t.Fatal("accepted a cask requiring newer macOS")
	}
}

func TestIgnoresUnsupportedFieldsInNonTargetVariation(t *testing.T) {
	raw := testfixture.Cask(`,"variations":{"arm64_sequoia":{"preflight_steps":[{}],"future_installer":true}}`)
	if _, err := Parse(raw, "demo", "26.2.0"); err != nil {
		t.Fatalf("non-target variation affected candidate: %v", err)
	}
}
