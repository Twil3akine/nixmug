package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/testfixture"
)

func TestNoFeedSkipsOnlyIdenticalRecoveryContent(t *testing.T) {
	path := t.TempDir()
	file := filepath.Join(path, "example")
	if err := os.WriteFile(file, []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}
	digest, err := macapp.BundleContentDigest(path)
	if err != nil {
		t.Fatal(err)
	}
	rec := macapp.Record{Name: "example", BundleID: "org.example.app", BundleDigest: digest, InstalledPath: path}
	it := inventoryItem{Kind: "app", Path: path, BundleID: rec.BundleID, app: &rec}
	checkNonNixItem(context.Background(), &it, nil, "", "", false, nil, map[string]macapp.Record{rec.Name: rec})
	if it.Status != "" || it.Latest != "" {
		t.Fatalf("unexpected update claim for app without a feed: %+v", it)
	}
	if err := os.WriteFile(file, []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if rec.MatchesBundleContents(path) {
		t.Fatal("accepted modified bundle")
	}
}

func TestInventoryParsingAndSelection(t *testing.T) {
	for _, argv := range [][]string{{"--apply"}, {"--all", "tool"}, {"--offline", "--registries"}, {"bad\x1bname"}, {"\n"}, {""}} {
		if _, err := parseInventoryOptions(true, argv); err == nil {
			t.Fatalf("invalid args accepted: %q", argv)
		}
	}
	if _, err := parseInventoryOptions(false, []string{"--registries"}); err == nil {
		t.Fatal("list --all must stay local")
	}
	opts, err := parseInventoryOptions(true, []string{"--json", "rg", "rg", "APP.Example", "My App", "missing", "--offline"})
	if err != nil || !opts.offline || !opts.json || len(opts.names) != 4 {
		t.Fatalf("opts=%#v err=%v", opts, err)
	}
	items := []inventoryItem{
		{Name: "ripgrep", Kind: "cli", Commands: []string{"rg"}},
		{Name: "tool", Kind: "cli"},
		{Name: "my-app", Kind: "app", BundleID: "app.example", Path: "/Applications/My App.app"},
	}
	got, missing := selectInventory(items, opts.names)
	if len(got) != 2 || got[1].Name != "my-app" || len(missing) != 1 || missing[0] != "missing" {
		t.Fatalf("got=%v missing=%v", got, missing)
	}
}

func TestInventoryVersionComparisonDoesNotDowngrade(t *testing.T) {
	for _, c := range []struct{ installed, latest, status string }{
		{"v1.9.0", "1.10.0", "available"}, {"3.7.0", "3.7", "current"},
		{"26.2.1.101", "26.2.1.99", "ahead"}, {"1.26b", "1.27b", "unknown"},
		{"latest", "latest", "unknown"}, {"", "2", "unknown"}, {"1.1.0", "bad", "unknown"},
	} {
		it := inventoryItem{Version: c.installed}
		it.offer(c.latest, "", "fixture")
		if it.Status != c.status {
			t.Errorf("%+v status=%v", c, it.Status)
		}
	}
}

func TestInventoryOfferUsesBuildWhenReleaseMatches(t *testing.T) {
	item := inventoryItem{Version: "1.2.0", Build: "100"}
	for _, tc := range []struct{ build, want string }{
		{"101", "available"}, {"99", "ahead"}, {"100", "current"},
	} {
		item.offer("1.2.0", tc.build, "Sparkle")
		if item.Status != tc.want || item.LatestBuild != tc.build || item.Latest != item.Version || item.Via != "Sparkle" {
			t.Errorf("offer build %s: got %+v, want %s", tc.build, item, tc.want)
		}
	}
}

func TestInventoryConflictsShowExecutableOnPath(t *testing.T) {
	d := t.TempDir()
	first, second := filepath.Join(d, "one"), filepath.Join(d, "two")
	for _, p := range []string{first, second} {
		if err := os.MkdirAll(filepath.Join(p, "bin"), 0700); err != nil {
			t.Fatal(err)
		}
		testfixture.WriteExecutable(t, filepath.Join(p, "bin", "tool"), "#!/bin/sh\nexit 42\n")
	}
	t.Setenv("PATH", filepath.Join(second, "bin")+string(os.PathListSeparator)+filepath.Join(first, "bin"))
	items := []inventoryItem{
		{Name: "one", Path: first, Commands: []string{"tool"}},
		{Name: "two", Path: second, Commands: []string{"tool"}},
		{Name: "one", Kind: "app", BundleID: "org.example.one", Path: "/Applications/One.app"},
		{Name: "other", Kind: "app", BundleID: "org.example.one", Path: "/Applications/Two.app"},
		{Name: "one", Kind: "flake"},
		{Name: "one", Kind: "installer"},
		{Name: "one", Kind: "service"},
		{Name: "one", Kind: "font"},
	}
	markInventoryConflicts(items)
	for _, item := range items[4:] {
		if item.Duplicate {
			t.Fatalf("unrelated %s marked as a duplicate", item.Kind)
		}
	}
	if !items[0].Duplicate || !items[1].Duplicate || !items[2].Duplicate || !items[3].Duplicate || items[4].Duplicate {
		t.Fatalf("wrong duplicate set: %+v", items)
	}
	if len(items[0].Selected) != 0 || !slices.Contains(items[1].Selected, "tool") {
		t.Fatalf("wrong PATH selection: %+v", items)
	}
}

func TestInventoryContinuesAfterUnreadableAppFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires ordinary directory permissions")
	}
	root := t.TempDir()
	locked := filepath.Join(root, "A_Locked")
	app := filepath.Join(root, "Tools", "Z_Demo.app")
	if err := os.MkdirAll(app, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(locked, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0700) })
	found := map[string]bool{}
	if err := inventoryAppPaths(root, 2, found); !os.IsPermission(err) || !found[app] {
		t.Fatalf("expected a partial result with a warning: %v %v", found, err)
	}
}

func TestInventoryHomebrewAndInstalledBundleDrift(t *testing.T) {
	root := t.TempDir()
	cask := filepath.Join(root, "Caskroom", "demo")
	app := filepath.Join(root, "Applications", "Demo.app")
	formula := filepath.Join(root, "Cellar", "other", "2.0")
	for _, p := range []string{app, formula, filepath.Join(cask, ".metadata"), filepath.Join(cask, "1.2.3,10")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		filepath.Join(cask, ".metadata", "INSTALL_RECEIPT.json"): `{"source":{"tap":"homebrew/cask","version":"1.2.3,10"}}`,
		filepath.Join(formula, "INSTALL_RECEIPT.json"):           `{"source":{"tap":"homebrew/core"}}`,
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(app, filepath.Join(cask, "1.2.3,10", "Demo.app")); err != nil {
		t.Fatal(err)
	}
	items, warnings := brewInstallations(root)
	if len(items) != 2 || len(warnings) != 0 || items[0].tap != "homebrew/core" {
		t.Fatalf("items=%+v warnings=%v", items, warnings)
	}
	read := func(_ context.Context, path string) (inventoryPlist, error) {
		if path != app {
			t.Fatalf("read unexpected app %s", path)
		}
		return inventoryPlist{ID: "org.example.demo", Version: "1.2.3", Build: "11"}, nil
	}
	got := mergeInstalledApps(context.Background(), items, map[string]bool{app: true}, nil, root, read)
	if len(got) != 2 || !got[1].Changed || got[1].RecordedBuild != "10" || got[1].Build != "11" || got[1].Path != app {
		t.Fatalf("incorrect receipt merge: %+v", got)
	}
}

func TestInventoryHomeManagerComparesAppNotPackageRevision(t *testing.T) {
	home := t.TempDir()
	store := filepath.Join(home, "store")
	app := filepath.Join(home, "Applications", "Home Manager Apps", "Demo.app")
	for _, p := range []string{app, filepath.Join(store, "Applications", "Demo.app")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	items := []inventoryItem{{Name: "demo", Source: "home-manager", Kind: "package", Version: "1.2.3-1", Path: store}}
	read := func(context.Context, string) (inventoryPlist, error) {
		return inventoryPlist{ID: "org.example.demo", Version: "1.2.3", Build: "10"}, nil
	}
	got := mergeInstalledApps(context.Background(), items, map[string]bool{app: true}, nil, home, read)
	if len(got) != 1 || got[0].Changed || got[0].Recorded != "1.2.3" || got[0].Kind != "app" {
		t.Fatal(got)
	}
	missing := filepath.Join(home, "Missing.app")
	managed := map[string]macapp.Record{missing: {Name: "example", BundleID: "org.example.demo", BundleVersion: "1.0", BundleBuild: "9"}}
	got = mergeInstalledApps(context.Background(), nil, map[string]bool{missing: true}, managed, home, read)
	if len(got) != 1 || !got[0].Changed || got[0].Status != "missing" || got[0].Recorded != "1.0" {
		t.Fatal(got)
	}
}

func TestInventoryAppRecoveryDependsOnPlacementAndIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, placement, status, hint string
	}{
		{"missing", "", "missing", "mug app sync demo"},
		{"moved", "external", "missing", "original install location"},
		{"unreadable", "", "unknown", "mug app list"},
		{"different-id", "external", "unknown", "mug app list"},
		{"regular-file", "", "unknown", "mug app list"},
		{"new-version", "external", "", "mug app adopt demo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "Demo.app")
			rec := macapp.Record{Name: "demo", Placement: tc.placement, BundleID: "org.example.demo", BundleVersion: "1.0", BundleBuild: "10"}
			if tc.name == "regular-file" {
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			} else if tc.status != "missing" {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			read := func(context.Context, string) (inventoryPlist, error) {
				if tc.name == "unreadable" {
					return inventoryPlist{}, errors.New("bad plist")
				}
				id := rec.BundleID
				if tc.name == "different-id" {
					id = "org.example.other"
				}
				return inventoryPlist{ID: id, Version: "2.0", Build: "20"}, nil
			}
			items := mergeInstalledApps(context.Background(), nil, map[string]bool{path: true}, map[string]macapp.Record{path: rec}, home, read)
			if len(items) != 1 || !items[0].Changed || items[0].Status != tc.status || !strings.Contains(items[0].Next, tc.hint) {
				t.Fatalf("incorrect recovery guidance: %+v", items)
			}
			var out bytes.Buffer
			printInventory(&out, inventoryReport{Online: true, Items: items}, false)
			if !strings.Contains(out.String(), tc.hint) || tc.status != "" && strings.Contains(out.String(), "app adopt") {
				t.Fatalf("default update hid or misreported a problem: %s", out.String())
			}
		})
	}
}

func TestInventoryHomeManagerSymlinkMergesOnlyMatchingPackage(t *testing.T) {
	home := t.TempDir()
	store := filepath.Join(home, "store")
	app := filepath.Join(store, "Applications", "Demo.app")
	link := filepath.Join(home, "Applications", "Home Manager Apps", "Demo.app")
	other := filepath.Join(home, "other")
	for _, p := range []string{app, filepath.Dir(link), filepath.Join(other, "Applications", "Demo.app")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(app, link); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(link)
	if err != nil {
		t.Fatal(err)
	}
	read := func(context.Context, string) (inventoryPlist, error) {
		return inventoryPlist{ID: "org.example.demo", Version: "1.0", Build: "10"}, nil
	}
	items := []inventoryItem{
		{Name: "right", Source: "home-manager", Kind: "package", Path: store},
		{Name: "wrong", Source: "home-manager", Kind: "package", Path: other},
	}
	got := mergeInstalledApps(context.Background(), items, map[string]bool{resolved: true}, nil, home, read)
	if len(got) != 2 || got[0].Kind != "app" || got[0].Source != "home-manager" || got[0].Path != resolved || got[1].Kind != "package" {
		t.Fatalf("wrong package or extra app: %+v", got)
	}
}

func TestInventoryCaskHintsSeparateOwnershipAndInstallability(t *testing.T) {
	raw := testfixture.Cask("")
	index := map[string]json.RawMessage{"demo": raw}
	cat := catalogForInventory(index, "26.2")
	it := inventoryItem{Kind: "app", Name: "demo", Version: "1.1.0", Build: "1", Path: "/Applications/Demo.app"}
	cat.checkHint(&it)
	if it.Status != "reference" || it.Latest != "1.2.3" || it.ImportSource != "" || it.cask != "" {
		t.Fatal(it)
	}
	it.cask, it.tap = "demo", "homebrew/cask"
	it.Latest = ""
	cat.checkHint(&it)
	if it.Status != "available" || it.ImportSource != "" {
		t.Fatal(it)
	}
	it.Version = "1.2.3"
	cat.checkHint(&it)
	if it.ImportSource != "cask:demo" {
		t.Fatal(it)
	}
	it.tap = "other/tap"
	if _, ok := cat.lookup(it); ok {
		t.Fatal("used official cask for another tap")
	}
	index["alt"] = json.RawMessage(strings.Replace(string(raw), `"token":"demo"`, `"token":"alt"`, 1))
	it.cask = ""
	if _, ok := catalogForInventory(index, "26.2").lookup(it); ok {
		t.Fatal("ambiguous filename matched")
	}
	variant := testfixture.Cask(`,"variations":{"arm64_tahoe":{"version":"1.2.4","url":"https://vendor.example/demo.zip"}}`)
	it = inventoryItem{Kind: "app", Version: "1.2.3", Build: "20", cask: "demo", tap: "homebrew/cask", Path: "/Applications/Demo.app"}
	catalogForInventory(map[string]json.RawMessage{"demo": variant}, "26.2").checkHint(&it)
	if it.Status != "available" || it.Latest != "1.2.4" || it.ImportSource != "" {
		t.Fatal(it)
	}
}

func TestHomebrewPrefixFindsNpmToolsWithoutDuplicatingFormula(t *testing.T) {
	home := t.TempDir()
	bin, _ := addNPMPrefix(t, t.TempDir(), "@example/mug-tool", "tool", "1.2.3")
	prefix := filepath.Dir(filepath.Dir(bin))
	t.Setenv("HOMEBREW_PREFIX", prefix)
	t.Setenv("NPM_CONFIG_PREFIX", "")
	t.Setenv("npm_config_prefix", "")
	formula := filepath.Join(prefix, "Cellar", "demo", "2.3.4", "bin", "demo")
	writeAttributionExecutable(t, formula)
	if err := os.Symlink(formula, filepath.Join(prefix, "bin", "demo")); err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, it := range appendUserTools(userPaths{Home: home, BinDir: filepath.Join(home, ".local", "bin")}, nil) {
		if it.Path == filepath.Join(prefix, "bin", "demo") {
			t.Fatal("discovered a second copy of a Cellar formula")
		}
		if it.Path == bin && it.Source == "npm" && it.Name == "@example/mug-tool" {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("npm package count: %d", found)
	}
}

func TestSecondaryCommandWinsPathForNpmAndCargo(t *testing.T) {
	for _, src := range []string{"npm", "cargo"} {
		t.Run(src, func(t *testing.T) {
			a, b := t.TempDir(), t.TempDir()
			for _, p := range []string{filepath.Join(a, "one"), filepath.Join(a, "two"), filepath.Join(b, "two")} {
				testfixture.WriteExecutable(t, p, "#!/bin/sh\nexit 23\n")
			}
			t.Setenv("PATH", a+string(os.PathListSeparator)+b)
			items := []inventoryItem{
				{Name: "tools", Source: src, Kind: "cli", Path: filepath.Join(a, "one"), Commands: []string{"one", "two"}},
				{Name: "other", Source: "local", Kind: "cli", Path: filepath.Join(b, "two"), Commands: []string{"two"}},
			}
			markInventoryConflicts(items)
			if !slices.Equal(items[0].Selected, []string{"two"}) || len(items[1].Selected) != 0 {
				t.Fatal(items)
			}
		})
	}
}

func TestHomebrewFormulaRevisionComparison(t *testing.T) {
	for _, tc := range []struct{ installed, stable, revision, latest, status string }{
		{"2.47.0_1", "2.47.0", "1", "2.47.0_1", "current"},
		{"2.47.0_1", "2.47.0", "2", "2.47.0_2", "available"},
		{"2.47.0_1", "2.48.0", "0", "2.48.0", "available"},
		{"2.47.0_2", "2.47.0", "1", "2.47.0_1", "ahead"},
		{"2.47.0", "2.47.0", "1", "2.47.0_1", "available"},
		{"2.47_1", "2.47", "2", "2.47_2", "available"},
	} {
		client := &http.Client{Transport: testfixture.RoundTripper(func(*http.Request) (*http.Response, error) {
			body := `{"versions":{"stable":"` + tc.stable + `"},"revision":` + tc.revision + `}`
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		it := inventoryItem{Source: "homebrew-formula", tap: "homebrew/core", Name: "git", Version: tc.installed}
		checkRegistryVersion(context.Background(), &it, client, false)
		if it.Status != tc.status || it.Latest != tc.latest || it.Version != tc.installed {
			t.Errorf("%s vs %s: got %s (%s)", tc.installed, tc.latest, it.Status, it.Latest)
		}
		got, ok := homebrewMetadata("/opt/homebrew/Cellar/git/" + tc.installed + "/bin/git")
		if !ok || got.Version != tc.installed {
			t.Errorf("missing Cellar revision: %+v", got)
		}
	}
}

func TestHomebrewFormulaUsesItsOwnNameRules(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: testfixture.RoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://formulae.brew.sh/api/formula/python@3.12.json" {
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"versions":{"stable":"3.12.12"}}`))}, nil
	})}
	for _, name := range []string{"../bad", "demo?x", "a/b", "x#y", "python@3.12"} {
		it := inventoryItem{Source: "homebrew-formula", tap: "homebrew/core", Name: name, Version: "3.12.11"}
		checkRegistryVersion(context.Background(), &it, client, false)
		if name == "python@3.12" && it.Status != "available" {
			t.Fatal(it)
		}
	}
	if calls != 1 {
		t.Fatalf("unexpected calls: %d", calls)
	}
}

func TestNixStoreFoundBesideStandardNixWithoutPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	bin := filepath.Join(home, ".nix-profile", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	ref := "/nix/store/" + strings.Repeat("a", 32) + "-demo-1.2.3"
	testfixture.WriteExecutable(t, filepath.Join(bin, "nix"), "#!/bin/sh\nexit 1\n")
	testfixture.WriteExecutable(t, filepath.Join(bin, "nix-store"), "#!/bin/sh\necho "+ref+"\n")
	got, err := nixStoreReferences(context.Background(), "/nix/store/example")
	if err != nil || !slices.Equal(got, []string{ref}) {
		t.Fatalf("references: %v, %v", got, err)
	}
}

func TestInventoryRegistryPrivacyAndStoreCompatibility(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: testfixture.RoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		body := `{"version":"2.0.0"}`
		switch r.URL.Hostname() {
		case "itunes.apple.com":
			if r.URL.Query().Get("country") != "jp" || r.URL.Query().Get("bundleId") != "org.example.demo" {
				t.Fatal(r.URL)
			}
			body = `{"results":[{"kind":"mac-software","bundleId":"another.app","version":"70"},{"kind":"mac-software","bundleId":"org.example.demo","version":"2.0","minimumOsVersion":"26.6"}]}`
		case "registry.npmjs.org":
			if r.URL.Path != "/@example/demo/latest" {
				t.Fatal(r.URL)
			}
		default:
			t.Fatalf("unexpected network request: %s", r.URL.Hostname())
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for _, src := range []string{"npm", "uv", "cargo", "homebrew-formula"} {
		it := inventoryItem{Source: src, Name: "private", Version: "1.0"}
		checkRegistryVersion(context.Background(), &it, client, false)
		if calls != 0 || it.Latest != "" {
			t.Fatalf("disclosed %s package", src)
		}
	}
	it := inventoryItem{Name: "@example/demo", Version: "1.0.0", Source: "npm"}
	checkRegistryVersion(context.Background(), &it, client, true)
	if calls != 1 || it.Status != "available" {
		t.Fatal(it)
	}
	it = inventoryItem{BundleID: "org.example.demo", Version: "1.0"}
	checkStoreVersion(context.Background(), client, &it, "jp", "26.2")
	if calls != 2 || it.Status != "blocked" || it.Latest != "2.0" {
		t.Fatal(it)
	}
}

func TestUpdateProgressUsesSelectedCountAndSkipsOfflineLookup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	useEmptyNixStore(t)
	addNPMPrefix(t, home, "mug-progress-test", "mug-progress-test", "1.0.0")
	t.Setenv("NPM_CONFIG_PREFIX", filepath.Join(home, "prefix"))
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	var progress bytes.Buffer
	opts := inventoryOptions{update: true, names: []string{"mug-progress-test"}, progress: &progress}
	inventory(context.Background(), paths, opts)
	const scan = "Scanning installed apps and packages…\n"
	if got := progress.String(); got != scan+"Checking for updates…  Items: 1\n" {
		t.Fatalf("online progress: %q", got)
	}
	progress.Reset()
	opts.offline = true
	inventory(context.Background(), paths, opts)
	if got := progress.String(); got != scan {
		t.Fatalf("offline progress: %q", got)
	}
}

func TestInventoryLocalDoesNotCreateStateOrContactCatalog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	old := inventoryCaskIndex
	t.Cleanup(func() { inventoryCaskIndex = old })
	inventoryCaskIndex = func() (map[string]json.RawMessage, error) { panic("offline command contacted catalog") }
	for _, opts := range []inventoryOptions{{}, {update: true, offline: true}} {
		report, _ := inventory(context.Background(), paths, opts)
		if report.Online {
			t.Fatal("local report is online")
		}
		if _, err := os.Lstat(paths.StateDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("state directory created: %v", err)
		}
	}
}

func TestInventoryDefaultShowsProductsAndKeepsWarnings(t *testing.T) {
	report := inventoryReport{Items: []inventoryItem{
		{Kind: "app", Name: "direct-4911", Source: "local", Path: "/Applications/Example.app", Version: "1", Status: "unknown", Notes: []string{"Cannot verify app identity"}},
		{Kind: "app", Name: "Build", Version: "2", Recorded: "2", Build: "102", RecordedBuild: "101", Changed: true, Latest: "2", Source: "local", Status: "reference"},
		{Kind: "cli", Name: "tool", Version: "1", Latest: "2", Source: "local", Status: "available"},
		{Kind: "flake", Name: "nix-darwin", Source: "flake", Version: "123abcd", Changed: true, Status: "changed", Next: "Inspect flake.lock"},
	}}
	var buf bytes.Buffer
	printInventory(&buf, report, true)
	plain := buf.String()
	for _, want := range []string{"Example  1", "Cannot verify app identity", "Build  2 (102)", "recorded 2 / 101", "mug update --offline -v nix-darwin"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q: %s", want, plain)
		}
	}
	if strings.Contains(plain, "direct-4911") || strings.Contains(plain, "123abcd") || strings.Contains(plain, "Published 2") || !strings.Contains(plain, "tool  1 → 2\n") {
		t.Fatal(plain)
	}
	buf.Reset()
	old := console.Verbose
	console.Verbose = true
	defer func() { console.Verbose = old }()
	printInventory(&buf, report, true)
	if !strings.Contains(buf.String(), "direct-4911") || !strings.Contains(buf.String(), "123abcd") {
		t.Fatal(buf.String())
	}
}

func TestInventoryRenderingEscapesControls(t *testing.T) {
	var buf bytes.Buffer
	printInventory(&buf, inventoryReport{Online: true, Items: []inventoryItem{
		{Name: "unsafe\x1b[2J", Source: "local", Status: "unknown", Duplicate: true},
		{Name: "StoreApp", Source: "app-store", Version: "1", Latest: "2", Status: "blocked"},
		{Name: "Fixture", Source: "local", Version: "1", Latest: "2", Status: "reference"},
	}}, false)
	s := buf.String()
	if strings.Contains(s, "\x1b") || !strings.Contains(s, "StoreApp") || !strings.Contains(s, "Reference only: 1") || !strings.Contains(s, "Updates available: 0") {
		t.Fatal(s)
	}
}

func TestInventoryFlagsChangedManagedLinkWithoutRepairingIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	paths, err := pathsForUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureUserDirs(paths); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(home, "tool-2.0.0")
	if err := os.MkdirAll(filepath.Join(output, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	testfixture.WriteExecutable(t, filepath.Join(output, "bin", "demo"), "#!/bin/sh\nexit 1\n")
	rec := packageRecord{Root: "demo-" + revOne, Revision: revOne, Output: output, Commands: []string{"demo"}}
	if err := os.Symlink(output, packageRootForRecord(paths, rec)); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(paths.BinDir, "demo")
	if err := os.Symlink("/missing/foreign-target", link); err != nil {
		t.Fatal(err)
	}
	items, _ := collectNixInventory(context.Background(), paths, lockState{Packages: map[string]packageRecord{"demo": rec}})
	for _, it := range items {
		if it.Source == "nixmug" && it.Name == "demo" {
			if !it.Changed || it.Status != "unknown" || !strings.Contains(it.Next, "doctor demo") || it.nixAttr != "" {
				t.Fatal(it)
			}
			if target, err := os.Readlink(link); err != nil || target != "/missing/foreign-target" {
				t.Fatal("link modified")
			}
			return
		}
	}
	t.Fatal("missing managed CLI")
}
