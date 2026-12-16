package cli

import (
	"encoding/json"
	"errors"
	"nixmug/internal/macapp"
	"strings"
)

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
	prev, build, _ := strings.Cut(meta.Version, ",")
	return macapp.ReleaseURL(meta.URL, prev, build, app.Version, app.Build)
}
