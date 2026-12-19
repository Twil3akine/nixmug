package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/versions"
)

const storeHelp = `mug store list
mug store import  (--all | NAME...) [--apply]
mug store upgrade (--all | NAME...) [--apply]
mug store sync    (--all | NAME...) [--apply]

Use an app name or bundle ID. Import records installed apps locally.
Run mug config init before saving an import if you have no config.toml.
Upgrade and sync preview changes first. Applying them requires confirmation,
a signed-in App Store account and mas. Sync only reinstalls missing purchases.
`

func parseStoreApps(table map[string]any) (map[string]string, error) {
	apps := make(map[string]string)
	for id, raw := range table {
		name, ok := raw.(string)
		if !ok || !macapp.ValidBundleID(id) || strings.HasPrefix(id, "-") || len(id) > 255 || strings.TrimSpace(name) == "" || !safeInventoryText(name) || strings.Contains(name, "/") || strings.HasPrefix(name, "-") {
			return nil, fmt.Errorf("invalid app_store entry %q", id)
		}
		apps[id] = name
	}
	return apps, nil
}

// A receipt identifies a candidate for Store management. Entitlement is
// checked by Apple, never inferred from a local file.
// Only Store commands screen undeclared apps for possible import.
func storeInventory(items []inventoryItem, declared map[string]string, includeUnmanaged bool) []inventoryItem {
	counts := map[string]int{}
	for _, it := range items {
		if it.Kind == "app" && it.BundleID != "" {
			counts[it.BundleID]++
		}
	}
	for i := range items {
		it := &items[i]
		if it.Kind != "app" {
			continue
		}
		name, declaredApp := declared[it.BundleID]
		if !declaredApp && (!includeUnmanaged || it.Source != "app-store") {
			continue
		}
		it.Managed = declaredApp
		if it.Source != "app-store" || counts[it.BundleID] != 1 || it.Status == "unknown" || it.Version == "" {
			it.Status, it.Next = "conflict", "Check the App Store installation and any other copies"
			it.Duplicate = it.Source != "app-store" || counts[it.BundleID] > 1
		} else if declaredApp {
			it.Next = "Preview with mug store upgrade " + it.BundleID
		}
		if declaredApp && name != it.Name {
			it.Aliases = append(it.Aliases, name)
		}
	}
	for _, id := range sortedKeys(declared) {
		if counts[id] == 0 {
			missing := inventoryItem{Kind: "app", Source: "app-store", Name: declared[id], BundleID: id, Status: "missing", Managed: true, Next: "Preview with mug store sync " + id}
			for _, it := range items {
				if it.Kind == "app" && strings.EqualFold(filepath.Base(it.Path), declared[id]+".app") {
					missing.Status, missing.Next = "conflict", "Check the existing app before reinstalling"
				}
			}
			items = append(items, missing)
		}
	}
	return items
}

func storeApps(paths userPaths) ([]inventoryItem, error) {
	return storeAppsContext(context.Background(), paths)
}

func storeAppsContext(ctx context.Context, paths userPaths) ([]inventoryItem, error) {
	items, warnings := collectInstalledApps(ctx, paths, nil)
	if len(warnings) > 0 {
		return nil, errors.New(strings.Join(warnings, ", "))
	}
	items = storeInventory(items, paths.config.storeApps, true)
	var apps []inventoryItem
	for _, it := range items {
		if it.Kind == "app" && (it.Source == "app-store" || paths.config.storeApps[it.BundleID] != "") {
			apps = append(apps, it)
		}
	}
	return apps, nil
}

func storeCommand(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Print(storeHelp)
		return 0
	}
	action := args[0]
	names, apply, err := selection(args[1:])
	if action == "list" && len(args) == 1 {
		err = nil
	} else if !slices.Contains([]string{"import", "sync", "upgrade"}, action) {
		return console.UsageError(storeHelp)
	}
	if err != nil {
		return console.UsageError(storeHelp)
	}
	paths, err := declarationPaths(!apply)
	if err == nil {
		err = manageStore(paths, action, names, apply)
	}
	if err != nil {
		console.Error("App Store", err)
		return 1
	}
	return 0
}

func selectStoreApps(apps []inventoryItem, action string, names []string) ([]inventoryItem, error) {
	if len(names) == 0 {
		return slices.DeleteFunc(apps, func(it inventoryItem) bool {
			if action == "import" {
				return it.Managed
			}
			return action != "list" && !it.Managed
		}), nil
	}
	var selected []inventoryItem
	seen := map[string]bool{}
	for _, name := range names {
		found, _ := selectInventory(apps, []string{name})
		if len(found) != 1 || action != "import" && !found[0].Managed {
			return nil, fmt.Errorf("no unique %s target for %q, check mug store list", action, name)
		}
		if !seen[found[0].BundleID] {
			selected = append(selected, found[0])
			seen[found[0].BundleID] = true
		}
	}
	return selected, nil
}

func manageStore(paths userPaths, action string, names []string, apply bool) error {
	items, err := storeApps(paths)
	if err != nil {
		return err
	}
	items, err = selectStoreApps(items, action, names)
	if err != nil {
		return err
	}
	if action == "upgrade" && len(items) > 0 {
		for _, it := range items {
			if it.Status == "conflict" {
				return fmt.Errorf("conflicting installation for %s", it.Name)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		if warnings := checkInventory(ctx, items, false); len(warnings) > 0 {
			return errors.New(strings.Join(warnings, ", "))
		}
	}
	add := map[string]string{}
	var plan []inventoryItem
	incomplete := false
	for _, it := range items {
		status := "unmanaged"
		if it.Managed {
			status = "managed"
		}
		if it.Status != "" {
			status = it.Status
		} else if action == "upgrade" {
			status = "unknown"
		}
		if console.Verbose || it.Status == "conflict" {
			fmt.Printf("  %-12s %-24s %-14s %s\n", status, terminalText(it.Name), it.Version, it.BundleID)
		} else {
			fmt.Printf("  %-12s %-24s %s\n", status, terminalText(it.Name), it.Version)
		}
		if action == "list" {
			continue
		}
		if it.Status == "conflict" {
			return fmt.Errorf("unrecognized or duplicate Store app %s", it.Name)
		}
		switch action {
		case "import":
			if !it.Managed {
				add[it.BundleID] = it.Name
			}
		case "sync":
			if it.Status == "missing" {
				plan = append(plan, it)
			}
		case "upgrade":
			switch it.Status {
			case "available":
				fmt.Println("    Update to", it.Latest)
				plan = append(plan, it)
			case "current", "ahead":
			default:
				incomplete = true
				fmt.Println("    Skipped. Check availability, installation and macOS requirements in the App Store.")
			}
		}
	}
	if action == "list" {
		return nil
	}
	if action == "import" {
		if !apply {
			fmt.Printf("Preview: %d new declarations. Add --apply to record them locally.\n", len(add))
			return nil
		}
		if err := saveDeclarations(paths, "app_store", add); err != nil {
			return err
		}
		fmt.Printf("Recorded %d App Store apps.\n", len(add))
		return nil
	}
	if len(plan) > 0 {
		if err := runStorePlan(paths, plan, action, apply); err != nil {
			return err
		}
	} else {
		fmt.Println("No eligible App Store changes.")
	}
	if incomplete {
		return errors.New("some apps could not be checked or updated")
	}
	return nil
}

func runStorePlan(paths userPaths, plan []inventoryItem, action string, apply bool) error {
	args := []string{"update", "--inaccurate", "--bundle"}
	if action == "sync" {
		args = []string{"install", "--bundle"}
	}
	var names []string
	for _, it := range plan {
		args = append(args, it.BundleID)
		names = append(names, terminalText(it.Name))
	}
	fmt.Printf("App Store apps to %s: %s\n", args[0], strings.Join(names, ", "))
	console.Debugf("  mas %s\n", strings.Join(args, " "))
	if !apply {
		fmt.Println("Preview only. Add --apply to confirm.")
		return nil
	}
	state, err := loadState(paths)
	if err != nil {
		return err
	}
	rec, ok := state.Packages["mas"]
	if !ok || !slices.Contains(rec.Commands, "mas") || rec.Alias != "" || filepath.Dir(rec.Output) != "/nix/store" || filepath.Clean(rec.Output) != rec.Output {
		return errors.New("install mas with mug install mas")
	}
	if needs, err := needsRepair(paths, "mas", rec); err != nil || needs {
		return errors.New("repair mas with mug sync first")
	}
	bin := filepath.Join(rec.Output, "bin", "mas")
	fmt.Fprint(os.Stderr, "Apple may request administrator access or Apple Account sign-in. Continue? [yes/no] ")
	if !confirmMigrationPrompt(bufio.NewReader(os.Stdin)) {
		fmt.Println("Canceled.")
		return nil
	}
	raw, err := readConfigFile(paths)
	if err != nil || !bytes.Equal(raw, paths.config.raw) {
		return errors.New("configuration changed, review the plan again")
	}
	all, err := storeApps(paths)
	if err != nil {
		return err
	}
	for _, old := range plan {
		current, _ := selectInventory(all, []string{old.BundleID})
		if len(current) != 1 || !current[0].Managed || current[0].Status == "conflict" || current[0].Version != old.Version || current[0].Build != old.Build || current[0].Path != old.Path {
			return errors.New("installation changed, review the plan again")
		}
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "MAS_NO_AUTO_INDEX=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	all, err = storeApps(paths)
	if err != nil {
		return err
	}
	for _, old := range plan {
		current, _ := selectInventory(all, []string{old.BundleID})
		if len(current) != 1 || !current[0].Managed || current[0].Version == "" || current[0].Status == "conflict" || action == "upgrade" && versions.UpdateStatus(old.Version, old.Build, current[0].Version, current[0].Build) != "available" {
			return fmt.Errorf("cannot confirm %s changed. Check the App Store and Spotlight indexing", old.Name)
		}
	}
	return nil
}
