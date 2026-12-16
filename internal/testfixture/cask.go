// Package testfixture holds test inputs shared across packages.
package testfixture

import (
	"encoding/json"
	"strings"
)

// Cask returns a sample Cask with optional extra JSON fields.
func Cask(extra string) json.RawMessage {
	return json.RawMessage(`{"token":"demo","name":["Demo"],"url":"https://vendor.example/Demo.dmg","version":"1.2.3","sha256":"` + strings.Repeat("a", 64) + `","artifacts":[{"app":["Demo.app"],"target":"/Applications/Demo.app"},{"uninstall":[{}]},{"zap":[{}]}],"depends_on":{"macos":{}},"url_specs":{},"container":null,"deprecated":false,"disabled":false,"supported_platforms":["arm64_tahoe"]` + extra + `}`)
}
