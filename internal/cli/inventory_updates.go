package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"nixmug/internal/cask"
	"nixmug/internal/macapp"
	"nixmug/internal/versions"
)

var inventoryCaskIndex = cask.FetchIndex

// Independent providers can fail separately. A missing answer must never
// be treated as a confirmation that a package is current.
func checkInventory(ctx context.Context, items []inventoryItem, registries bool) []string {
	var warnings []string
	var nixIndexes []int
	var nixItems []inventoryItem
	needCatalog, needMac, needLock := false, false, false
	for i, it := range items {
		if it.Kind == "app" {
			needMac = true
			if it.Source != "app-store" && it.Source != "macos" && it.BundleID != "" {
				needCatalog = true
			}
			if it.app != nil {
				needLock = true
			}
			continue
		}
		switch it.Source {
		case "nixmug", "nix-profile", "nix-darwin", "home-manager", "flake":
			nixIndexes = append(nixIndexes, i)
			nixItems = append(nixItems, it)
		case "homebrew-cask":
			needCatalog, needMac = true, true
		}
	}
	nixDone := make(chan []string, 1)
	if len(nixItems) > 0 {
		go func() { nixDone <- checkNixInventory(ctx, nixItems) }()
	}
	var macOS, region string
	if needMac {
		macOS, _ = macapp.SystemVersion()
		region = storeRegion(ctx)
	}
	type caskResult struct {
		catalog inventoryCatalog
		err     error
	}
	caskDone := make(chan caskResult, 1)
	if needCatalog {
		go func() {
			index, err := inventoryCaskIndex()
			cat := catalogForInventory(index, macOS)
			if err == nil && len(cat.byToken) == 0 {
				err = errors.New("No Cask data is available for this macOS version")
			}
			caskDone <- caskResult{cat, err}
		}()
	}
	var locked map[string]macapp.Record
	if needLock {
		// Re-read after taking the shared lock. Never mount an image using a
		// record that has changed since discovery.
		records, unlock, err := macapp.LockRecords()
		if err != nil {
			warnings = append(warnings, "Cannot lock app restore records. Check whether another app operation is in progress")
		} else {
			defer unlock()
			locked = records
		}
	}
	catalog, err := macapp.LoadCatalog()
	if err != nil && needMac {
		warnings = append(warnings, "Cannot verify personal app definitions")
	}
	client := &http.Client{
		Timeout:       12 * time.Second,
		Transport:     &http.Transport{DialContext: macapp.DialPublicSource, TLSHandshakeTimeout: 8 * time.Second, MaxConnsPerHost: 3, ForceAttemptHTTP2: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	jobs := make(chan *inventoryItem)
	var wg sync.WaitGroup
	for n := 0; n < 4; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				if ctx.Err() != nil {
					continue
				}
				scoped, cancel := context.WithTimeout(ctx, 25*time.Second)
				checkNonNixItem(scoped, it, client, macOS, region, registries, catalog, locked)
				cancel()
			}
		}()
	}
	for i := range items {
		it := &items[i]
		switch {
		case it.Status == "missing" || it.Status == "conflict" || it.Status == "pinned":
		case it.Kind == "app" || it.Source == "homebrew-formula" || it.Source == "npm" || it.Source == "uv" || it.Source == "cargo":
			jobs <- it
		}
	}
	close(jobs)
	wg.Wait()
	if needCatalog {
		r := <-caskDone
		if r.err != nil {
			warnings = append(warnings, "Cannot fetch or verify the signed Homebrew Cask index")
		} else {
			for i := range items {
				it := &items[i]
				if it.Status == "missing" || it.Status == "conflict" || it.Source == "app-store" || it.Source == "macos" || it.Status == "unknown" {
					continue
				}
				if (it.Kind == "app" && it.BundleID != "") || it.Source == "homebrew-cask" {
					r.catalog.checkHint(it)
				}
			}
		}
	}
	if len(nixItems) > 0 {
		warnings = append(warnings, (<-nixDone)...)
		for j, i := range nixIndexes {
			items[i] = nixItems[j]
		}
	}
	if ctx.Err() != nil {
		warnings = append(warnings, "The check timed out before it could finish")
	}
	return warnings
}

func checkNonNixItem(ctx context.Context, it *inventoryItem, client *http.Client, macOS, region string, registries bool, catalog map[string]macapp.Distribution, locked map[string]macapp.Record) {
	if it.Kind != "app" {
		checkRegistryVersion(ctx, it, client, registries)
		return
	}
	if it.BundleID == "" || it.Source == "macos" {
		return
	}
	if it.Source == "app-store" {
		checkStoreVersion(ctx, client, it, region, macOS)
		return
	}
	if it.app != nil {
		r, ok := locked[it.app.Name]
		if !ok || r.InstalledPath != it.Path || r.DMGSHA256 != it.app.DMGSHA256 || r.BundleID != it.BundleID {
			it.Status = "unknown"
			it.Notes = append(it.Notes, "Restore records changed or are in use. Check again")
			return
		}
		it.app = &r
	}
	for name, d := range catalog {
		if d.BundleID != it.BundleID || d.BundleName != filepath.Base(it.Path) {
			continue
		}
		if it.app == nil && d.BundleVersion == it.Version && d.BundleBuild == it.Build && !d.AdHocSignature {
			it.ImportSource = "catalog:" + name
		}
		if d.FeedURL != "" {
			it.feedHint = true
		}
	}
	// An unchanged copy with no supported updater metadata has no feed to
	// look up on the recovery image. Leave its update status inconclusive.
	if !it.feedHint && (it.app == nil || !it.Changed && it.app.MatchesBundleContents(it.Path)) {
		return
	}
	version, build, via, err := macapp.CheckFeed(ctx, it.Path, it.BundleID, it.app)
	switch {
	case err == nil && version != "" && safeInventoryText(version) && safeInventoryText(build):
		it.offer(version, build, via)
	case errors.Is(err, macapp.ErrNoUpdateFeed):
		// Catalog metadata may still give us a hint for an unsupported updater.
	default:
		it.Status = "unknown"
		it.Notes = append(it.Notes, "Could not safely check app update information")
	}
}

func storeRegion(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "/usr/bin/defaults", "read", "-g", "AppleLocale").Output()
	if err == nil {
		locale, _, _ := strings.Cut(strings.TrimSpace(string(out)), "@")
		_, country, ok := strings.Cut(locale, "_")
		if ok && len(country) == 2 && country[0] >= 'A' && country[0] <= 'Z' && country[1] >= 'A' && country[1] <= 'Z' {
			return strings.ToLower(country)
		}
	}
	return ""
}

func checkStoreVersion(ctx context.Context, client *http.Client, it *inventoryItem, region, macOS string) {
	if !macapp.ValidBundleID(it.BundleID) || len(it.BundleID) > 255 {
		return
	}
	q := url.Values{"entity": {"macSoftware"}, "bundleId": {it.BundleID}}
	if region != "" {
		q.Set("country", region)
	}
	var payload struct {
		Results []struct{ BundleID, Kind, Version, MinimumOSVersion string }
	}
	if lookupVersionJSON(ctx, client, "https://itunes.apple.com/lookup?"+q.Encode(), &payload) != nil {
		return
	}
	var found bool
	var version, minOS string
	for _, r := range payload.Results {
		if r.Kind == "mac-software" && r.BundleID == it.BundleID {
			if found {
				return
			}
			found = true
			version, minOS = r.Version, r.MinimumOSVersion
		}
	}
	if !found || version == "" || !safeInventoryText(version) {
		return
	}
	it.offer(version, "", "App Store")
	if minOS != "" && it.Status == "available" {
		if cmp, ok := versions.Compare(macOS, minOS); !ok || cmp < 0 {
			it.Status = "blocked"
			if safeInventoryText(minOS) {
				it.Notes = append(it.Notes, "The published version requires macOS "+minOS+" or later")
			}
		}
	}
}

var publicToolName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,155}$")
var formulaName = regexp.MustCompile(`^[a-z0-9][a-z0-9@+._-]{0,155}$`)

func checkRegistryVersion(ctx context.Context, it *inventoryItem, client *http.Client, registries bool) {
	// npm and uv can be backed by private registries. Never disclose names to
	// their public counterparts unless the caller explicitly chose them.
	if (it.Source == "npm" || it.Source == "uv") && !registries {
		it.Notes = append(it.Notes, "Use --registries to query public registries")
		return
	}
	var endpoint, via string
	var result struct {
		Version  string
		Versions struct{ Stable string }
		Revision json.RawMessage
		Info     struct{ Version string }
		Crate    struct {
			Version string `json:"max_stable_version"`
		}
	}
	switch it.Source {
	case "homebrew-formula":
		if it.tap != "homebrew/core" || !formulaName.MatchString(it.Name) {
			return
		}
		via, endpoint = "Homebrew", "https://formulae.brew.sh/api/formula/"+it.Name+".json"
	case "npm":
		if !validNPMName(it.Name) || len(it.Name) > 215 {
			return
		}
		via, endpoint = "npm", "https://registry.npmjs.org/"+url.PathEscape(it.Name)+"/latest"
	case "uv":
		if !publicToolName.MatchString(it.Name) {
			return
		}
		via, endpoint = "PyPI", "https://pypi.org/pypi/"+it.Name+"/json"
	case "cargo":
		if !it.publicRegistry || !publicToolName.MatchString(it.Name) {
			return
		}
		via, endpoint = "crates.io", "https://crates.io/api/v1/crates/"+it.Name
	default:
		return
	}
	if lookupVersionJSON(ctx, client, endpoint, &result) != nil {
		return
	}
	v := result.Version
	switch it.Source {
	case "homebrew-formula":
		v = result.Versions.Stable
		var revision int
		if v == "" || !safeInventoryText(v) || (len(result.Revision) != 0 && json.Unmarshal(result.Revision, &revision) != nil) || revision < 0 {
			return
		}
		installed, installedRevision := splitFormulaVersion(it.Version)
		it.Status = versions.UpdateStatus(installed, installedRevision, v, strconv.Itoa(revision))
		it.Latest, it.Via = v, via
		if revision > 0 {
			it.Latest += "_" + strconv.Itoa(revision)
		}
		return
	case "uv":
		v = result.Info.Version
	case "cargo":
		v = result.Crate.Version
	}
	if v != "" && safeInventoryText(v) {
		it.offer(v, "", via)
	}
}

// All destinations here have fixed HTTPS origins. User-controlled feed
// requests use the stricter redirect-aware app-source client separately.
func lookupVersionJSON(ctx context.Context, client *http.Client, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "NixMug (+https://github.com/Twil3akine/nixmug)")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	const limit = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return errors.New("cannot read update information")
	}
	return json.Unmarshal(body, out)
}
