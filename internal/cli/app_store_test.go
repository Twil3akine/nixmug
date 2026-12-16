package cli

import "testing"

func TestStoreDeclarationsAndSelection(t *testing.T) {
	cfg, err := parseConfig([]byte(`[app_store]
"com.example.App" = "Example"
"com.example.Other" = "Missing"
`))
	if err != nil {
		t.Fatal(err)
	}
	apps := storeInventory([]inventoryItem{
		{Kind: "app", Name: "Example", BundleID: "com.example.App", Source: "app-store", Version: "1.0"},
		{Kind: "app", Name: "Other", BundleID: "com.example.Unmanaged", Source: "app-store", Version: "2.0"},
	}, cfg.storeApps)
	if len(apps) != 3 || !apps[0].Managed || apps[1].Managed || apps[2].Status != "missing" {
		t.Fatal(apps)
	}
	if _, err := selectStoreApps(apps, "upgrade", []string{"Other"}); err == nil {
		t.Fatal("included unregistered app")
	}
	selected, err := selectStoreApps(apps, "upgrade", []string{"Example", "com.example.App"})
	if err != nil || len(selected) != 1 {
		t.Fatal(selected, err)
	}
	apps = storeInventory([]inventoryItem{{Kind: "app", Name: "Example", BundleID: "com.other.app", Source: "mac-app", Path: "/Applications/Example.app"}}, cfg.storeApps)
	if apps[1].Status != "conflict" {
		t.Fatal("would reinstall over another app")
	}
	if _, err := parseStoreApps(map[string]any{"--force.package": "App"}); err == nil {
		t.Fatal("option as bundle identifier")
	}
	for _, args := range [][]string{{"--apply"}, {"--all", "name"}, {"--all", "--apply", "--apply"}} {
		if _, _, err := selection(args); err == nil {
			t.Fatal(args)
		}
	}
}
