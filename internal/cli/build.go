package cli

import (
	"runtime/debug"
	"strings"
)

// Source archives and older Go toolchains can lack a VCS-derived version.
const sourceVersion = "v0.7.1"

// Release builds can set this with -ldflags "-X nixmug/internal/cli.releaseVersion=TAG".
var releaseVersion string

func buildLabel(release string, info *debug.BuildInfo) string {
	var revision string
	var modified, untagged bool
	if info != nil {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				revision = s.Value
			case "vcs.modified":
				modified = s.Value == "true"
			}
		}
		if release == "" {
			v := strings.TrimSuffix(info.Main.Version, "+dirty")
			// Go synthesizes a pseudo-version ending in a commit ID between tags.
			untagged = len(revision) >= 12 && strings.HasSuffix(v, "-"+revision[:12])
			if v != "(devel)" && !untagged {
				release = v
			}
		}
	}
	if release == "" {
		release = sourceVersion
	}
	label := "NixMug " + release
	if revision == "" {
		return label
	}
	commit := revision[:min(8, len(revision))]
	if untagged {
		commit += ", untagged"
	}
	if modified {
		commit += ", modified"
	}
	return label + " (" + commit + ")"
}
