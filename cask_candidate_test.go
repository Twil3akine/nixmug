package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func fixture(extra string) json.RawMessage {
	return json.RawMessage(`{"token":"demo","name":["Demo"],"url":"https://vendor.example/Demo.dmg","version":"1.2.3","sha256":"` + strings.Repeat("a", 64) + `","artifacts":[{"app":["Demo.app"],"target":"/Applications/Demo.app"},{"uninstall":[{}]},{"zap":[{}]}],"depends_on":{"macos":{}},"url_specs":{},"container":null,"deprecated":false,"disabled":false,"supported_platforms":["arm64_tahoe"]` + extra + `}`)
}

func TestParseCandidateAcceptsPlainDMG(t *testing.T) {
	raw := fixture(`,"depends_on":{"macos":{">=":["13"]}}`)
	got, err := parseCaskCandidate(raw, "demo", "26.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.BundleName != "Demo.app" || got.Version != "1.2.3" || got.URL != "https://vendor.example/Demo.dmg" {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestAppNamesAcceptCaskTokensWithoutPaths(t *testing.T) {
	for _, name := range []string{"discord", "rectangle", "firefox@beta", "foo+bar"} {
		if !validAppName(name) {
			t.Errorf("valid Cask token rejected: %q", name)
		}
	}
	for _, name := range []string{"../discord", "foo/bar", "@beta", "foo?bar"} {
		if validAppName(name) {
			t.Errorf("unsafe app name accepted: %q", name)
		}
	}
}

func TestVariationOverridesPlatformSpecificFields(t *testing.T) {
	raw := fixture(`,"variations":{"arm64_tahoe":{"url":"https://vendor.example/tahoe.dmg","sha256":"` + strings.Repeat("b", 64) + `","artifacts":[{"app":["Tahoe.app"],"target":"/Applications/Tahoe.app"}]},"arm64_sequoia":{"url":"https://vendor.example/old.dmg"}}`)
	got, err := parseCaskCandidate(raw, "demo", "26.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://vendor.example/tahoe.dmg" || got.SHA256 != strings.Repeat("b", 64) || got.BundleName != "Tahoe.app" {
		t.Fatalf("variation not applied: %+v", got)
	}
}
func TestRejectsNoCheckAndChromeLike(t *testing.T) {
	raw := fixture(``)
	raw = json.RawMessage(strings.Replace(string(raw), strings.Repeat("a", 64), "no_check", 1))
	if _, err := parseCaskCandidate(raw, "demo", "26.2"); err == nil {
		t.Fatal("accepted no_check")
	}
}
func TestRejectsUnsafeOrUnsupportedCasks(t *testing.T) {
	cases := map[string]string{
		"non-https":              strings.Replace(string(fixture(``)), "https://vendor.example/Demo.dmg", "http://vendor.example/Demo.dmg", 1),
		"unsafe-path":            strings.Replace(string(fixture(``)), "Demo.dmg", "../Demo.dmg", 1),
		"not-dmg":                strings.Replace(string(fixture(``)), "Demo.dmg", "Demo.zip", 1),
		"disabled":               strings.Replace(string(fixture(``)), `"disabled":false`, `"disabled":true`, 1),
		"deprecated":             strings.Replace(string(fixture(``)), `"deprecated":false`, `"deprecated":true`, 1),
		"wrong-platform":         strings.Replace(string(fixture(``)), `"arm64_tahoe"`, `"arm64_sequoia"`, 1),
		"extra-binary":           strings.Replace(string(fixture(``)), `{"zap":[{}]}`, `{"binary":["tool"]}`, 1),
		"extra-app":              strings.Replace(string(fixture(``)), `{"zap":[{}]}`, `{"app":["Other.app"]}`, 1),
		"duplicate-app":          strings.Replace(string(fixture(``)), `{"zap":[{}]}`, `{"app":["Demo.app"]}`, 1),
		"url-specs":              strings.Replace(string(fixture(``)), `"url_specs":{}`, `"url_specs":{"verified":true}`, 1),
		"formula-dependency":     strings.Replace(string(fixture(``)), `"depends_on":{"macos":{}}`, `"depends_on":{"formula":["helper"]}`, 1),
		"pkg-container":          strings.Replace(string(fixture(``)), `"container":null`, `"container":{"type":"pkg"}`, 1),
		"unsafe-app-target":      strings.Replace(string(fixture(``)), `"target":"/Applications/Demo.app"`, `"target":"/Applications/../Evil.app"`, 1),
		"renamed-app-target":     strings.Replace(string(fixture(``)), `"target":"/Applications/Demo.app"`, `"target":"/Applications/Other.app"`, 1),
		"unknown-root-field":     strings.Replace(string(fixture(``)), `"token":"demo"`, `"token":"demo","preflight_steps":[{}]`, 1),
		"unsupported-root-field": strings.Replace(string(fixture(``)), `"token":"demo"`, `"token":"demo","future_installer":true`, 1),
		"invalid-macos-version":  strings.Replace(string(fixture(`,"depends_on":{"macos":{">=":["13"]}}`)), `"13"`, `"not-a-version"`, 1),
		"missing-arm64-platform": strings.Replace(string(fixture(``)), `"arm64_tahoe"`, `"intel_tahoe"`, 1),
		"variation-preflight":    strings.Replace(string(fixture(`,"variations":{"arm64_tahoe":{"preflight_steps":[{}]}}`)), `"preflight_steps":[{}]`, `"preflight_steps":[{}]`, 1),
		"variation-unknown":      strings.Replace(string(fixture(`,"variations":{"arm64_tahoe":{"future_installer":true}}`)), `"future_installer":true`, `"future_installer":true`, 1),
		"variation-url-specs":    strings.Replace(string(fixture(`,"variations":{"arm64_tahoe":{"url_specs":{"verified":true}}}`)), `"verified":true`, `"verified":true`, 1),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseCaskCandidate(json.RawMessage(raw), "demo", "26.2"); err == nil {
				t.Fatal("accepted unsafe candidate")
			}
		})
	}
}
func TestRejectsTokenMismatchAndBadInput(t *testing.T) {
	if _, err := parseCaskCandidate(fixture(``), "other", "26.2"); err == nil {
		t.Fatal("accepted token mismatch")
	}
	if _, err := parseCaskCandidate(fixture(`,"variations":{"arm64_tahoe":{"url":null}}`), "demo", "26.2"); err == nil {
		t.Fatal("accepted null target variation")
	}
}

func TestRejectsMacOSMinimumAboveRequestedVersion(t *testing.T) {
	raw := fixture(`,"depends_on":{"macos":{">=":["27"]}}`)
	if _, err := parseCaskCandidate(raw, "demo", "26.2.0"); err == nil {
		t.Fatal("accepted a cask requiring newer macOS")
	}
}

func TestIgnoresUnsupportedFieldsInNonTargetVariation(t *testing.T) {
	raw := fixture(`,"variations":{"arm64_sequoia":{"preflight_steps":[{}],"future_installer":true}}`)
	if _, err := parseCaskCandidate(raw, "demo", "26.2.0"); err != nil {
		t.Fatalf("non-target variation affected candidate: %v", err)
	}
}
