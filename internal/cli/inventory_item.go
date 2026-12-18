package cli

import (
	"nixmug/internal/macapp"
	"nixmug/internal/versions"
)

// One installation, not one catalog entry. Keep the version a manager
// recorded separate from the version found at the actual application path.
type inventoryItem struct {
	Name             string                  `json:"name"`
	Source           string                  `json:"source"`
	Kind             string                  `json:"kind"`
	Version          string                  `json:"version,omitempty"`
	Build            string                  `json:"build,omitempty"`
	Recorded         string                  `json:"recorded,omitempty"`
	RecordedBuild    string                  `json:"recorded_build,omitempty"`
	BundleID         string                  `json:"bundle_id,omitempty"`
	Application      string                  `json:"application,omitempty"`
	Installed        string                  `json:"installed,omitempty"`
	Path             string                  `json:"path,omitempty"`
	Commands         []string                `json:"commands,omitempty"`
	Status           string                  `json:"status"`
	Latest           string                  `json:"latest,omitempty"`
	LatestBuild      string                  `json:"latest_build,omitempty"`
	Via              string                  `json:"via,omitempty"`
	Next             string                  `json:"next,omitempty"`
	Notes            []string                `json:"notes,omitempty"`
	Duplicate        bool                    `json:"duplicate,omitempty"`
	Selected         []string                `json:"selected_commands,omitempty"`
	Changed          bool                    `json:"changed,omitempty"`
	Managed          bool                    `json:"managed,omitempty"`
	ImportSource     string                  `json:"import_candidate,omitempty"`
	Aliases          []string                `json:"aliases,omitempty"`
	Extensions       []macapp.ExtensionCheck `json:"extensions,omitempty"`
	refreshCandidate bool
	// Only the signed bulk catalog or a local Homebrew receipt can give
	// a cask its token. A name match alone does not establish ownership.
	cask, tap, brewPrefix string
	feedHint              bool
	publicRegistry        bool
	defaultBuild          bool
	nixAttr, nixRef       string
	customSource          string
	major                 string
	app                   *macapp.Record
}

func (it *inventoryItem) offer(version, build, via string) {
	it.Latest, it.LatestBuild, it.Via = version, build, via
	it.Status = versions.UpdateStatus(it.Version, it.Build, version, build)
}
