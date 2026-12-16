package cli

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"nixmug/internal/cask"
)

// Read version hints for a broader set of casks than we can safely install.
// No Ruby, URL or installer from this catalog is run by the inventory.
type catalogHint struct {
	token, version, build string
	raw                   json.RawMessage
}

type inventoryCatalog struct {
	byToken  map[string]catalogHint
	byBundle map[string][]catalogHint
	macOS    string
}

func catalogForInventory(index map[string]json.RawMessage, macOS string) inventoryCatalog {
	cat := inventoryCatalog{byToken: make(map[string]catalogHint), byBundle: make(map[string][]catalogHint), macOS: macOS}
	major, _, _ := strings.Cut(macOS, ".")
	n, err := strconv.Atoi(major)
	platform, ok := cask.Platform(n)
	if err != nil || !ok {
		return cat
	}
	target := "arm64_" + platform
	for token, raw := range index {
		var entry struct {
			Token, Version       string
			Disabled, Deprecated bool
			Supported            []string `json:"supported_platforms"`
			Artifacts            []map[string]json.RawMessage
			Variations           map[string]json.RawMessage
			Short                string `json:"bundle_short_version"`
			Build                string `json:"bundle_version"`
		}
		if json.Unmarshal(raw, &entry) != nil || !cask.ValidToken(token) || entry.Token != token || entry.Disabled || entry.Deprecated || !slices.Contains(entry.Supported, target) {
			continue
		}
		if variation, ok := entry.Variations[target]; ok {
			var values map[string]json.RawMessage
			if json.Unmarshal(variation, &values) != nil || values == nil {
				continue
			}
			if version, ok := values["version"]; ok {
				// A version override invalidates architecture-specific bundle metadata.
				entry.Short, entry.Build = "", ""
				if cask.IsNull(version) || json.Unmarshal(version, &entry.Version) != nil {
					continue
				}
			}
			if json.Unmarshal(variation, &entry) != nil {
				continue
			}
			if entry.Token != token || entry.Disabled || entry.Deprecated || !slices.Contains(entry.Supported, target) {
				continue
			}
		}
		v, b, _ := strings.Cut(entry.Version, ",")
		if v == "" && entry.Short != "" {
			v = entry.Short
		}
		if entry.Build != "" && entry.Short == v {
			b = entry.Build
		}
		if v == "" || v == "latest" || !safeInventoryText(v) || !safeInventoryText(b) {
			continue
		}
		h := catalogHint{token: token, version: v, build: b, raw: raw}
		cat.byToken[token] = h
		for _, a := range entry.Artifacts {
			var apps []string
			if json.Unmarshal(a["app"], &apps) != nil || len(apps) != 1 {
				continue
			}
			name := apps[0]
			if !cask.ValidBundleName(name) || filepath.Base(name) != name {
				continue
			}
			if t, ok := a["target"]; ok {
				if json.Unmarshal(t, &name) != nil {
					continue
				}
				name = strings.TrimPrefix(name, "/Applications/")
				if !cask.ValidBundleName(name) {
					continue
				}
			}
			cat.byBundle[name] = append(cat.byBundle[name], h)
		}
	}
	return cat
}

func (cat inventoryCatalog) lookup(it inventoryItem) (catalogHint, bool) {
	if it.cask != "" {
		if it.tap != "" && it.tap != "homebrew/cask" {
			return catalogHint{}, false
		}
		h, ok := cat.byToken[it.cask]
		return h, ok
	}
	hints := cat.byBundle[filepath.Base(it.Path)]
	if len(hints) != 1 {
		return catalogHint{}, false
	}
	return hints[0], true
}

// Matching a filename is only a hint. The installer must still validate the
// entire archive against the live app before it can claim ownership.
func (cat inventoryCatalog) checkHint(it *inventoryItem) {
	h, ok := cat.lookup(*it)
	if !ok {
		return
	}
	via := "Homebrew Cask"
	if it.cask == "" {
		via = "Cask filename match only"
	}
	if it.Latest == "" && (it.Source != "nixmug-app" || it.cask != "") {
		it.offer(h.version, h.build, via)
		if it.cask == "" {
			// The distribution's version scheme may differ from the bundle's.
			// A filename match cannot establish that the app is current either.
			it.Status = "reference"
		}
	}
	if it.Kind != "app" || it.app != nil || it.ImportSource != "" ||
		it.Version != h.version || it.Build == "" || h.build != "" && it.Build != h.build {
		return
	}
	if candidate, err := cask.Parse(h.raw, h.token, cat.macOS); err == nil &&
		candidate.BundleName == filepath.Base(it.Path) &&
		(candidate.BundleShortVersion == "" || candidate.BundleShortVersion == it.Version) &&
		(candidate.BundleVersion == "" || candidate.BundleVersion == it.Build) {
		it.ImportSource = "cask:" + h.token
	}
}
