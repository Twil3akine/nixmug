package main

import "strings"

// One installation, not one catalog entry. Keep the version a manager
// recorded separate from the version found at the actual application path.
type inventoryItem struct {
	Name          string   `json:"name"`
	Source        string   `json:"source"`
	Kind          string   `json:"kind"`
	Version       string   `json:"version,omitempty"`
	Build         string   `json:"build,omitempty"`
	Recorded      string   `json:"recorded,omitempty"`
	RecordedBuild string   `json:"recorded_build,omitempty"`
	BundleID      string   `json:"bundle_id,omitempty"`
	Path          string   `json:"path,omitempty"`
	Commands      []string `json:"commands,omitempty"`
	Status        string   `json:"status"`
	Latest        string   `json:"latest,omitempty"`
	LatestBuild   string   `json:"latest_build,omitempty"`
	Via           string   `json:"via,omitempty"`
	Next          string   `json:"next,omitempty"`
	Notes         []string `json:"notes,omitempty"`
	Duplicate     bool     `json:"duplicate,omitempty"`
	Selected      []string `json:"selected_commands,omitempty"`
	Changed       bool     `json:"changed,omitempty"`
	ImportSource  string   `json:"import_candidate,omitempty"`
	Aliases       []string `json:"aliases,omitempty"`
	// Only the signed bulk catalog or a local Homebrew receipt can give
	// a cask its token. A name match alone does not establish ownership.
	cask, tap       string
	feedHint        bool
	publicRegistry  bool
	nixAttr, nixRef string
	major           string
	app             *appRecord
}

func (it *inventoryItem) offer(version, build, via string) {
	it.Latest, it.LatestBuild, it.Via = version, build, via
	cmp, ok := compareInventoryVersions(version, it.Version)
	if ok && cmp == 0 && build != "" && it.Build != "" {
		cmp, ok = compareInventoryVersions(build, it.Build)
	}
	switch {
	case !ok:
		it.Status = "unknown"
	case cmp > 0:
		it.Status = "available"
	case cmp < 0:
		it.Status = "ahead"
	default:
		it.Status = "current"
	}
}

// Do not infer an ordering from arbitrary labels, dates with suffixes or
// package-specific prerelease conventions. Never propose a downgrade.
func compareInventoryVersions(a, b string) (int, bool) {
	a, b = strings.TrimPrefix(a, "v"), strings.TrimPrefix(b, "v")
	if a == "" || b == "" || a == "latest" || b == "latest" || len(a) > 128 || len(b) > 128 {
		return 0, false
	}
	if a == b {
		return 0, true
	}
	if c, err := compareSemver(a, b); err == nil {
		return c, true
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for _, parts := range [][]string{x, y} {
		for _, v := range parts {
			if !isNumericIdentifier(v) {
				return 0, false
			}
		}
	}
	for len(x) < len(y) {
		x = append(x, "0")
	}
	for len(y) < len(x) {
		y = append(y, "0")
	}
	for i := range x {
		if c := compareNumericStrings(x[i], y[i]); c != 0 {
			return c, true
		}
	}
	return 0, true
}
