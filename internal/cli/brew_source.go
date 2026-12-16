package cli

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var archiveVersion = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,79}$")

// A URL in the signed index is a discovery hint, never proof of identity.
// For a different installed release only substitute plain version fields in
// the path. The archive still has to match the complete signed app on disk.
func brewRecoveryURL(raw json.RawMessage, token string, app inventoryPlist) (string, error) {
	var meta struct {
		Token, Version, URL string
		Disabled            bool
	}
	manual := errors.New("use --from with the exact publisher DMG or ZIP for this version")
	if json.Unmarshal(raw, &meta) != nil || meta.Token != token || meta.Disabled || meta.Version == "" {
		return "", manual
	}
	u, err := url.Parse(meta.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return "", manual
	}
	prev, build, _ := strings.Cut(meta.Version, ",")
	if !archiveVersion.MatchString(app.Version) || !archiveVersion.MatchString(app.Build) || !archiveVersion.MatchString(prev) {
		return "", manual
	}
	path := u.Path
	if build != "" && build != app.Build {
		if !archiveVersion.MatchString(build) || !strings.Contains(path, build) {
			return "", manual
		}
		path = strings.ReplaceAll(path, build, app.Build)
	}
	if prev != app.Version {
		if !strings.Contains(path, prev) || !strings.Contains(prev, ".") {
			return "", manual
		}
		path = strings.ReplaceAll(path, prev, app.Version)
	}
	u.Path = path
	return u.String(), nil
}
