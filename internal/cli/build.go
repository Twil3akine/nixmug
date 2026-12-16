package cli

import (
	"runtime/debug"
	"strings"
)

// Release builds can set this with -ldflags "-X nixmug/internal/cli.releaseVersion=TAG".
var releaseVersion string

func buildLabel(release string, info *debug.BuildInfo) string {
	var revision string
	var modified bool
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
			if v != "(devel)" && !(len(revision) >= 12 && strings.HasSuffix(v, "-"+revision[:12])) {
				release = v
			}
		}
	}
	if release == "" {
		release = "dev"
	}
	label := "NixMug " + release
	if revision == "" {
		return label
	}
	commit := shortRevision(revision)
	if modified {
		commit += ", modified"
	}
	return label + " (" + commit + ")"
}
