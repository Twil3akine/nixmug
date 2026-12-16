package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

type caskCandidate struct {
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

// parseCaskCandidate projects one official cask JSON object to a conservative,
// static candidate. It never executes Homebrew Ruby or installer/uninstaller artifacts.
func parseCaskCandidate(raw json.RawMessage, token, macOS string) (caskCandidate, error) {
	fail := func(reason string) (caskCandidate, error) {
		return caskCandidate{}, fmt.Errorf("%s: %s（公式DMG・単一.app・対応環境がそろう候補を選んでください）", token, reason)
	}
	if token == "" || strings.ContainsAny(token, "/\\\x00\r\n") {
		return fail("tokenを確認できません")
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return fail("JSON形式が不正です")
	}
	for key := range root {
		if !allowedCaskFields[key] {
			return fail("未対応のカタログ項目があります: " + key)
		}
	}
	for _, key := range []string{"preflight_steps", "postflight_steps", "uninstall_preflight_steps", "uninstall_postflight_steps"} {
		if value, exists := root[key]; exists && !rawNull(value) && !rawEmpty(value) {
			return fail("追加処理があります: " + key)
		}
	}
	var wanted [3]int
	parts := strings.Split(macOS, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return fail("macOS版の指定が不正です")
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return fail("macOS版の指定が不正です")
		}
		wanted[i] = n
	}
	platform, ok := macOSPlatform(wanted[0])
	if !ok {
		return fail("macOS版の対応プラットフォームを判定できません")
	}
	var c rawCask
	if err := json.Unmarshal(raw, &c); err != nil {
		return fail("JSON形式が不正です")
	}
	if c.Token != token {
		return fail("tokenが一致しません")
	}
	if c.Disabled || c.Deprecated {
		return fail("無効化または非推奨です")
	}
	if len(c.URLSpecs) != 0 {
		return fail("URLに特殊条件があります")
	}
	if rawPresent(c.Container) && !rawNull(c.Container) {
		return fail("入れ子コンテナが必要です")
	}
	if rawPresent(c.Rename) && !rawNull(c.Rename) && !rawEmpty(c.Rename) {
		return fail("インストール時の改名指定があります")
	}
	if rawPresent(c.LanguageVariations) && !rawNull(c.LanguageVariations) && !rawEmpty(c.LanguageVariations) {
		return fail("言語別配布があります")
	}
	if len(c.SupportedPlatforms) == 0 || !contains(c.SupportedPlatforms, "arm64_"+platform) {
		return fail("Apple Silicon向けmacOS配布がありません")
	}

	var targetVariation map[string]json.RawMessage
	if c.Variations != nil {
		if rawVariation, exists := c.Variations["arm64_"+platform]; exists {
			if err := json.Unmarshal(rawVariation, &targetVariation); err != nil || targetVariation == nil {
				return fail("プラットフォーム別variationが不正です")
			}
			for key, value := range targetVariation {
				if !allowedCaskVariationFields[key] {
					return fail("対象macOSのvariationに未対応項目があります: " + key)
				}
				if key == "url_specs" && !rawNull(value) && !rawEmpty(value) {
					return fail("対象macOSのvariationにURL特殊条件があります")
				}
			}
		}
	}
	fields := map[string]json.RawMessage{}
	for _, key := range []string{"url", "version", "sha256", "artifacts", "depends_on", "bundle_version", "bundle_short_version"} {
		if targetVariation != nil {
			if override, present := targetVariation[key]; present {
				if rawNull(override) {
					return fail("対象macOS向けの配布情報がありません")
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
		case "bundle_version":
			v = root[key]
		case "bundle_short_version":
			v = root[key]
		}
		fields[key] = v
	}
	var out caskCandidate
	if err := json.Unmarshal(fields["url"], &out.URL); err != nil || out.URL == "" {
		return fail("配布URLがありません")
	}
	if err := json.Unmarshal(fields["version"], &out.Version); err != nil || out.Version == "" {
		return fail("版情報がありません")
	}
	if err := json.Unmarshal(fields["sha256"], &out.SHA256); err != nil || !caskSHA256.MatchString(out.SHA256) {
		return fail("有効なSHA-256がありません")
	}
	out.SHA256 = strings.ToLower(out.SHA256)
	if !rawNull(fields["bundle_version"]) && rawPresent(fields["bundle_version"]) && json.Unmarshal(fields["bundle_version"], &out.BundleVersion) != nil {
		return fail("bundle version情報が不正です")
	}
	if !rawNull(fields["bundle_short_version"]) && rawPresent(fields["bundle_short_version"]) && json.Unmarshal(fields["bundle_short_version"], &out.BundleShortVersion) != nil {
		return fail("bundle short version情報が不正です")
	}
	if err := validateCaskURL(out.URL); err != nil {
		return fail("安全なHTTPS DMG URLではありません")
	}
	if err := validateCaskDependencies(fields["depends_on"], wanted); err != nil {
		return fail(err.Error())
	}
	if err := json.Unmarshal(fields["artifacts"], &c.Artifacts); err != nil {
		return fail("artifact情報が不正です")
	}
	bundle, err := singleApp(c.Artifacts)
	if err != nil {
		return fail(err.Error())
	}
	out.Token, out.BundleName = token, bundle
	return out, nil
}

func macOSPlatform(major int) (string, bool) {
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
		return errors.New("DMG形式のURLが必要です")
	}
	p := strings.ToLower(u.EscapedPath())
	if strings.Contains(p, "%2e") || strings.Contains(p, "%2f") || strings.Contains(p, "%5c") || strings.Contains(u.Path, "\\") {
		return errors.New("不正なパスです")
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." || seg == "." {
			return errors.New("不正なパスです")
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
		return errors.New("依存情報が不正です")
	}
	for k, v := range d {
		switch k {
		case "macos":
			var m map[string][]string
			if json.Unmarshal(v, &m) != nil {
				return errors.New("macOS条件が不明です")
			}
			if min := m[">="]; len(min) > 0 {
				for _, s := range min {
					need, ok := parseVersionStrict(s)
					if !ok || !versionAtLeast(osver, need) {
						return errors.New("最低macOS版を満たしません")
					}
				}
			}
			if max := m["<="]; len(max) > 0 {
				for _, s := range max {
					limit, ok := parseVersionStrict(s)
					if !ok || !versionAtMost(osver, limit) {
						return errors.New("上限macOS版を超えています")
					}
				}
			}
			for op := range m {
				if op != "<=" && op != ">=" {
					return errors.New("未対応のmacOS条件があります")
				}
			}
		case "arch":
			var a []struct {
				Type string `json:"type"`
				Bits int    `json:"bits"`
			}
			if json.Unmarshal(v, &a) != nil {
				return errors.New("CPU条件が不明です")
			}
			ok := false
			for _, x := range a {
				if x.Type == "arm" && x.Bits == 64 {
					ok = true
				}
			}
			if !ok {
				return errors.New("Apple Siliconに対応しません")
			}
		default:
			return errors.New("追加依存または未対応条件があります")
		}
	}
	return nil
}
func versionAtLeast(have, need [3]int) bool {
	for i := 0; i < 3; i++ {
		if have[i] != need[i] {
			return have[i] > need[i]
		}
	}
	return true
}
func versionAtMost(have, max [3]int) bool {
	return versionAtLeast(max, have)
}
func parseVersionStrict(s string) ([3]int, bool) {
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
				return "", errors.New("単一の.appではありません")
			}
			src := list[0]
			if !safeAppName.MatchString(src) || path.Base(src) != src {
				return "", errors.New(".appの名前またはパスが安全ではありません")
			}
			if seen[src] {
				return "", errors.New(".app指定が重複しています")
			}
			seen[src] = true
			appName = src
			target := src
			if tr, ok := a["target"]; ok {
				if json.Unmarshal(tr, &target) != nil {
					return "", errors.New("app targetが不正です")
				}
			}
			if strings.Contains(target, "\\") || strings.ContainsRune(target, 0) || hasDotDotSegment(target) || !safeAppName.MatchString(path.Base(target)) || path.Base(target) != src || (target != src && target != "/Applications/"+src) {
				return "", errors.New("app targetが安全ではありません")
			}
			for k := range a {
				if k != "app" && k != "target" {
					return "", errors.New("appに追加処理があります")
				}
			}
			continue
		}
		for k := range a {
			if k != "uninstall" && k != "zap" {
				return "", errors.New(".app以外のインストールartifactまたは追加処理があります")
			}
		}
	}
	if apps != 1 {
		return "", errors.New("単一の.app artifactがありません")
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
func rawNull(r json.RawMessage) bool    { return string(bytes.TrimSpace(r)) == "null" }
func rawEmpty(r json.RawMessage) bool {
	s := string(bytes.TrimSpace(r))
	return s == "[]" || s == "{}" || s == "\"\""
}
