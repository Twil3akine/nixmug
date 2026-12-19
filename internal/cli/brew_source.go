package cli

import (
	"encoding/json"
	"errors"
	"strings"

	"nixmug/internal/cask"
	"nixmug/internal/macapp"
)

// A URL in the signed index is a discovery hint, never proof of identity.
// For a different installed release only substitute plain version fields in
// the path. The archive still has to match the complete signed app on disk.
func brewRecoveryURL(raw json.RawMessage, token string, app inventoryPlist, system string) (string, error) {
	var meta struct {
		Token, Version, URL string
		Disabled            bool
		Variations          map[string]json.RawMessage
	}
	manual := errors.New("use --from with the exact publisher DMG or ZIP for this version")
	if json.Unmarshal(raw, &meta) != nil || meta.Token != token || meta.Disabled || meta.Version == "" {
		return "", manual
	}
	if len(meta.Variations) > 0 {
		osVersion, valid := cask.ParseVersion(system)
		platform, known := cask.Platform(osVersion[0])
		if !valid || !known {
			return "", manual
		}
		if data, ok := meta.Variations["arm64_"+platform]; ok {
			var fields map[string]json.RawMessage
			if json.Unmarshal(data, &fields) != nil || fields == nil {
				return "", manual
			}
			for key, dest := range map[string]*string{"version": &meta.Version, "url": &meta.URL} {
				if raw, set := fields[key]; set && (cask.IsNull(raw) || json.Unmarshal(raw, dest) != nil || *dest == "") {
					return "", manual
				}
			}
		}
	}
	prev, build, _ := strings.Cut(meta.Version, ",")
	return macapp.ReleaseURL(meta.URL, prev, build, app.Version, app.Build)
}
