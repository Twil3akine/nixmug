// Package apps embeds NixMug's built-in distribution catalog.
package apps

import "embed"

//go:embed catalog.json
var files embed.FS

// ReadCatalog returns the catalog bundled with this binary.
func ReadCatalog() ([]byte, error) {
	return files.ReadFile("catalog.json")
}
