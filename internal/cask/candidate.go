package cask

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Candidate describes one compatible single-app disk image.
type Candidate struct {
	Token              string
	URL                string
	Version            string
	SHA256             string
	BundleName         string
	BundleVersion      string
	BundleShortVersion string
}

var allowedCaskFields = map[string]bool{
	"token": true, "full_token": true, "old_tokens": true, "name": true, "desc": true,
	"homepage": true, "url": true, "url_specs": true, "appcast": true, "version": true,
	"autobump": true, "no_autobump_message": true, "skip_livecheck": true,
	"installed": true, "installed_time": true, "bundle_version": true, "bundle_short_version": true,
	"pinned": true, "pinned_version": true, "outdated": true, "sha256": true,
	"artifacts": true, "caveats": true, "caveats_rosetta": true, "depends_on": true,
	"conflicts_with": true, "container": true, "rename": true, "auto_updates": true,
	"deprecated": true, "deprecation_date": true, "deprecation_reason": true,
	"deprecation_replacement_formula": true, "deprecation_replacement_cask": true, "deprecate_args": true,
	"disabled": true, "disable_date": true, "disable_reason": true,
	"disable_replacement_formula": true, "disable_replacement_cask": true, "disable_args": true,
	"tap": true, "tap_git_head": true, "languages": true, "language_variations": true,
	"ruby_source_path": true, "ruby_source_checksum": true, "variations": true,
	"supported_platforms": true, "preflight_steps": true, "postflight_steps": true,
	"uninstall_preflight_steps": true, "uninstall_postflight_steps": true,
}

type rawCask struct {
	Token              string                       `json:"token"`
	Name               json.RawMessage              `json:"name"`
	URL                *string                      `json:"url"`
	Version            *string                      `json:"version"`
	SHA256             *string                      `json:"sha256"`
	Artifacts          []map[string]json.RawMessage `json:"artifacts"`
	DependsOn          map[string]json.RawMessage   `json:"depends_on"`
	URLSpecs           map[string]json.RawMessage   `json:"url_specs"`
	Container          json.RawMessage              `json:"container"`
	Deprecated         bool                         `json:"deprecated"`
	Disabled           bool                         `json:"disabled"`
	Rename             json.RawMessage              `json:"rename"`
	LanguageVariations json.RawMessage              `json:"language_variations"`
	Variations         map[string]json.RawMessage   `json:"variations"`
	SupportedPlatforms []string                     `json:"supported_platforms"`
}

var allowedCaskVariationFields = map[string]bool{
	"url": true, "url_specs": true, "version": true, "sha256": true,
	"depends_on": true, "artifacts": true, "bundle_version": true,
	"bundle_short_version": true, "skip_livecheck": true,
}

var caskSHA256 = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
var safeAppName = regexp.MustCompile(`^[^/\\\x00-\x1f]+\.app$`)

// Parse projects one official cask JSON object to a conservative,
// static candidate. It never executes Homebrew Ruby or installer/uninstaller artifacts.
func Parse(raw json.RawMessage, token, macOS string) (Candidate, error) {
	fail := func(reason string) (Candidate, error) {
		return Candidate{}, fmt.Errorf("%s: %s (choose a candidate with an official DMG, a single .app, and a compatible environment)", token, reason)
	}
	if token == "" || strings.ContainsAny(token, "/\\\x00\r\n") {
		return fail("could not verify the token")
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return fail("invalid JSON")
	}
	for key := range root {
		if !allowedCaskFields[key] {
			return fail("unsupported catalog field: " + key)
		}
	}
	for _, key := range []string{"preflight_steps", "postflight_steps", "uninstall_preflight_steps", "uninstall_postflight_steps"} {
		if value, exists := root[key]; exists && !IsNull(value) && !rawEmpty(value) {
			return fail("additional installation steps are present: " + key)
		}
	}
	var wanted [3]int
	parts := strings.Split(macOS, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return fail("invalid macOS version argument")
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return fail("invalid macOS version argument")
		}
		wanted[i] = n
	}
	platform, ok := Platform(wanted[0])
	if !ok {
		return fail("could not determine the platform for this macOS version")
	}
	var c rawCask
	if err := json.Unmarshal(raw, &c); err != nil {
		return fail("invalid JSON")
	}
	if c.Token != token {
		return fail("token does not match")
	}
	if c.Disabled || c.Deprecated {
		return fail("Cask is disabled or deprecated")
	}
	if len(c.URLSpecs) != 0 {
		return fail("URL has special conditions")
	}
	if rawPresent(c.Container) && !IsNull(c.Container) {
		return fail("a nested container is required")
	}
	if rawPresent(c.Rename) && !IsNull(c.Rename) && !rawEmpty(c.Rename) {
		return fail("an install-time rename is specified")
	}
	if rawPresent(c.LanguageVariations) && !IsNull(c.LanguageVariations) && !rawEmpty(c.LanguageVariations) {
		return fail("language-specific downloads are configured")
	}
	if len(c.SupportedPlatforms) == 0 || !slices.Contains(c.SupportedPlatforms, "arm64_"+platform) {
		return fail("no macOS download is available for Apple Silicon")
	}

	var targetVariation map[string]json.RawMessage
	if c.Variations != nil {
		if rawVariation, exists := c.Variations["arm64_"+platform]; exists {
			if err := json.Unmarshal(rawVariation, &targetVariation); err != nil || targetVariation == nil {
				return fail("invalid platform-specific variation")
			}
			for key, value := range targetVariation {
				if !allowedCaskVariationFields[key] {
					return fail("unsupported field in the target macOS variation: " + key)
				}
				if key == "url_specs" && !IsNull(value) && !rawEmpty(value) {
					return fail("target macOS variation has special URL conditions")
				}
			}
		}
	}
	fields := map[string]json.RawMessage{}
	for _, key := range []string{"url", "version", "sha256", "artifacts", "depends_on", "bundle_version", "bundle_short_version"} {
		if targetVariation != nil {
			if override, present := targetVariation[key]; present {
				if IsNull(override) && key != "bundle_version" && key != "bundle_short_version" {
					return fail("download metadata is missing for the target macOS version")
				}
				fields[key] = override
				continue
			}
		}
		var v json.RawMessage
		switch key {
		case "url":
			if c.URL != nil {
				v, _ = json.Marshal(*c.URL)
			}
		case "version":
			if c.Version != nil {
				v, _ = json.Marshal(*c.Version)
			}
		case "sha256":
			if c.SHA256 != nil {
				v, _ = json.Marshal(*c.SHA256)
			}
		case "artifacts":
			v, _ = json.Marshal(c.Artifacts)
		case "depends_on":
			v, _ = json.Marshal(c.DependsOn)
		case "bundle_version", "bundle_short_version":
			if _, changedVersion := targetVariation["version"]; !changedVersion {
				v = root[key]
			}
		}
		fields[key] = v
	}
	var out Candidate
	if err := json.Unmarshal(fields["url"], &out.URL); err != nil || out.URL == "" {
		return fail("download URL is missing")
	}
	if err := json.Unmarshal(fields["version"], &out.Version); err != nil || out.Version == "" {
		return fail("version is missing")
	}
	if err := json.Unmarshal(fields["sha256"], &out.SHA256); err != nil || !caskSHA256.MatchString(out.SHA256) {
		return fail("a valid SHA-256 is missing")
	}
	out.SHA256 = strings.ToLower(out.SHA256)
	if !IsNull(fields["bundle_version"]) && rawPresent(fields["bundle_version"]) && json.Unmarshal(fields["bundle_version"], &out.BundleVersion) != nil {
		return fail("invalid bundle version metadata")
	}
	if !IsNull(fields["bundle_short_version"]) && rawPresent(fields["bundle_short_version"]) && json.Unmarshal(fields["bundle_short_version"], &out.BundleShortVersion) != nil {
		return fail("invalid bundle short version metadata")
	}
	if err := validateCaskURL(out.URL); err != nil {
		return fail("not a safe HTTPS DMG URL")
	}
	if err := validateCaskDependencies(fields["depends_on"], wanted); err != nil {
		return fail(err.Error())
	}
	if err := json.Unmarshal(fields["artifacts"], &c.Artifacts); err != nil {
		return fail("invalid artifact metadata")
	}
	bundle, err := singleApp(c.Artifacts)
	if err != nil {
		return fail(err.Error())
	}
	out.Token, out.BundleName = token, bundle
	return out, nil
}

// Platform looks up the Homebrew platform name for a macOS major version.
func Platform(major int) (string, bool) {
	switch major {
	case 26:
		return "tahoe", true
	case 15:
		return "sequoia", true
	case 14:
		return "sonoma", true
	case 13:
		return "ventura", true
	case 12:
		return "monterey", true
	case 11:
		return "big_sur", true
	}
	return "", false
}

func validateCaskURL(s string) error {
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || !strings.EqualFold(path.Ext(u.Path), ".dmg") {
		return errors.New("URL must point to a DMG")
	}
	p := strings.ToLower(u.EscapedPath())
	if strings.Contains(p, "%2e") || strings.Contains(p, "%2f") || strings.Contains(p, "%5c") || strings.Contains(u.Path, "\\") {
		return errors.New("invalid path")
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." || seg == "." {
			return errors.New("invalid path")
		}
	}
	return nil
}
func validateCaskDependencies(raw json.RawMessage, osver [3]int) error {
	var d map[string]json.RawMessage
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if json.Unmarshal(raw, &d) != nil {
		return errors.New("invalid dependency metadata")
	}
	for k, v := range d {
		switch k {
		case "macos":
			var m map[string][]string
			if json.Unmarshal(v, &m) != nil {
				return errors.New("unrecognized macOS requirement")
			}
			if min := m[">="]; len(min) > 0 {
				for _, s := range min {
					need, ok := ParseVersion(s)
					if !ok || !VersionAtLeast(osver, need) {
						return errors.New("macOS version is below the minimum requirement")
					}
				}
			}
			if max := m["<="]; len(max) > 0 {
				for _, s := range max {
					if !versionAtMost(osver, s) {
						return errors.New("macOS version exceeds the maximum requirement")
					}
				}
			}
			for op := range m {
				if op != "<=" && op != ">=" {
					return errors.New("unsupported macOS requirement")
				}
			}
		case "arch":
			var a []struct {
				Type string `json:"type"`
				Bits int    `json:"bits"`
			}
			if json.Unmarshal(v, &a) != nil {
				return errors.New("unrecognized CPU requirement")
			}
			ok := false
			for _, x := range a {
				if x.Type == "arm" && x.Bits == 64 {
					ok = true
				}
			}
			if !ok {
				return errors.New("not supported on Apple Silicon")
			}
		default:
			return errors.New("additional dependencies or unsupported requirements are present")
		}
	}
	return nil
}

// VersionAtLeast compares major, minor, and patch components in order.
func VersionAtLeast(have, need [3]int) bool {
	for i := 0; i < 3; i++ {
		if have[i] != need[i] {
			return have[i] > need[i]
		}
	}
	return true
}

func versionAtMost(have [3]int, bound string) bool {
	max, ok := ParseVersion(bound)
	if !ok {
		return false
	}
	// An upper bound of "15" covers the whole macOS 15 release.
	clear(have[1+strings.Count(bound, "."):])
	return VersionAtLeast(max, have)
}

// ParseVersion parses up to three macOS version components, filling missing parts with zeros.
func ParseVersion(s string) ([3]int, bool) {
	var v [3]int
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return v, false
	}
	for i, p := range parts {
		if i > 2 {
			return v, false
		}
		if p == "" || strings.TrimSpace(p) != p {
			return v, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}
func singleApp(arts []map[string]json.RawMessage) (string, error) {
	var appName string
	apps := 0
	seen := map[string]bool{}
	for _, a := range arts {
		if raw, ok := a["app"]; ok {
			apps++
			var list []string
			if json.Unmarshal(raw, &list) != nil || len(list) != 1 {
				return "", errors.New("expected exactly one .app")
			}
			src := list[0]
			if !safeAppName.MatchString(src) || path.Base(src) != src {
				return "", errors.New("unsafe .app name or path")
			}
			if seen[src] {
				return "", errors.New("duplicate .app entry")
			}
			seen[src] = true
			appName = src
			target := src
			if tr, ok := a["target"]; ok {
				if json.Unmarshal(tr, &target) != nil {
					return "", errors.New("invalid app target")
				}
			}
			if strings.Contains(target, "\\") || strings.ContainsRune(target, 0) || hasDotDotSegment(target) || !safeAppName.MatchString(path.Base(target)) || path.Base(target) != src || (target != src && target != "/Applications/"+src) {
				return "", errors.New("unsafe app target")
			}
			for k := range a {
				if k != "app" && k != "target" {
					return "", errors.New("additional installation steps are attached to the app")
				}
			}
			continue
		}
		for k := range a {
			if k != "uninstall" && k != "zap" {
				return "", errors.New("non-app install artifact or additional installation step is present")
			}
		}
	}
	if apps != 1 {
		return "", errors.New("no single .app artifact was found")
	}
	return appName, nil
}
func hasDotDotSegment(value string) bool {
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}

func rawPresent(r json.RawMessage) bool { return len(r) > 0 }

// IsNull reports whether an explicit JSON null was supplied.
func IsNull(r json.RawMessage) bool { return string(bytes.TrimSpace(r)) == "null" }

func rawEmpty(r json.RawMessage) bool {
	s := string(bytes.TrimSpace(r))
	return s == "[]" || s == "{}" || s == "\"\""
}

// ValidBundleName accepts a single .app name without path separators.
func ValidBundleName(name string) bool { return safeAppName.MatchString(name) }
