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
	}, cfg.storeApps, true)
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
	apps = storeInventory([]inventoryItem{{Kind: "app", Name: "Example", BundleID: "com.other.app", Source: "mac-app", Path: "/Applications/Example.app"}}, cfg.storeApps, true)
	if apps[1].Status != "conflict" {
		t.Fatal("would reinstall over another app")
	}
	dupes := storeInventory([]inventoryItem{
		{Kind: "app", Name: "Example", BundleID: "com.example.App", Source: "app-store", Version: "1.0"},
		{Kind: "app", Name: "Copy", BundleID: "com.example.App", Source: "mac-app", Version: "1.0"},
	}, cfg.storeApps, true)
	if dupes[0].Status != "conflict" || dupes[1].Status != "conflict" {
		t.Fatal("ambiguous App Store match was accepted")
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

func TestStoreConflictsRespectManagementScope(t *testing.T) {
	for _, includeUnmanaged := range []bool{false, true} {
		apps := storeInventory([]inventoryItem{
			{Kind: "app", Source: "app-store", Status: "unknown"},
			{Kind: "app", Source: "app-store", BundleID: "com.example.Free", Version: "1.0"},
			{Kind: "app", Source: "mac-app", BundleID: "com.example.Free", Version: "1.0"},
			{Kind: "app", Source: "app-store", BundleID: "com.example.Managed", Status: "unknown"},
		}, map[string]string{"com.example.Managed": "Managed"}, includeUnmanaged)
		if !apps[3].Managed || apps[3].Status != "conflict" {
			t.Fatal("missing declared app conflict", apps[3])
		}
		if includeUnmanaged {
			if apps[0].Status != "conflict" || apps[1].Status != "conflict" {
				t.Fatal("unsafe App Store import candidates", apps)
			}
		} else if apps[0].Status != "unknown" || apps[1].Status != "" {
			t.Fatal("unmanaged app status changed during general inventory", apps)
		}
	}
}
