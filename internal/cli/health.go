package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"nixmug/internal/console"
)

// Count records within their own domains. A CLI, an app and a PKG may all
// refer to the same product. Never add them up as unique installations.
type healthReport struct {
	Packages   int      `json:"packages"`
	Commands   int      `json:"commands"`
	Apps       int      `json:"detected_apps"`
	Archives   int      `json:"publisher_archives"`
	Snapshots  int      `json:"local_snapshots"`
	NixCopies  int      `json:"nix_copies"`
	Store      int      `json:"app_store"`
	Installers int      `json:"installers"`
	Services   int      `json:"services"`
	Issues     []string `json:"issues"`
	Review     []string `json:"review"`
}

func doctorAll(asJSON bool) int {
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot inspect this home directory", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	local, _ := inventory(ctx, paths, inventoryOptions{offline: true})
	report := healthReport{Issues: append([]string{}, local.Warnings...), Review: []string{}}
	state, lockErr := loadState(paths)
	cfg, cfgErr := readConfig(paths)
	report.inspectCLI(paths, state, cfg)
	if lockErr == nil {
		if err := checkUnrecordedLinks(paths, state); err != nil {
			report.Issues = append(report.Issues, err.Error())
		}
	}
	if lockErr != nil {
		report.Issues = append(report.Issues, lockErr.Error())
	}
	if cfgErr != nil {
		report.Issues = append(report.Issues, cfgErr.Error())
	}
	report.inspectInventory(local.Items, cfg, asJSON || console.Verbose)
	for _, it := range local.Items {
		if it.Status == "missing" && it.app != nil {
			if err := verifyArchivedInput(*it.app); err != nil {
				report.Issues = append(report.Issues, err.Error())
			}
		}
	}
	report.Issues = append(report.Issues, archiveProblems(paths, cfg)...)
	report.inspectConfigBackup(paths)
	if asJSON {
		if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
			return 1
		}
	} else {
		fmt.Printf("CLI       %d packages, %d commands\n", report.Packages, report.Commands)
		fmt.Printf("Apps      %d detected, %d recovery records", report.Apps, report.Archives+report.Snapshots+report.NixCopies)
		if console.Verbose {
			fmt.Printf(" (%d archives, %d local copies, %d Nix outputs)", report.Archives, report.Snapshots, report.NixCopies)
		}
		fmt.Println()
		fmt.Printf("Tracked   %d App Store apps, %d installers, %d services\n", report.Store, report.Installers, report.Services)
		for _, line := range report.Issues {
			fmt.Println("  Fix     " + line)
		}
		for _, line := range report.Review {
			fmt.Println("  Review  " + line)
		}
		fmt.Printf("\nLocal check: %d issues, %d to review.\n", len(report.Issues), len(report.Review))
		if len(cfg.savedCopies()) > 0 {
			fmt.Println("Check saved copies: mug backup verify")
		}
	}
	return exitCode(len(report.Issues) > 0)
}

func (r *healthReport) inspectConfigBackup(paths userPaths) {
	store := backupStore(paths)
	versions, err := store.History()
	if err != nil {
		r.Issues = append(r.Issues, "Cannot read backup history. Check mug backup list.")
		return
	}
	for _, v := range versions {
		if v.Name != "config" {
			continue
		}
		g, err := store.Load(v.Name, v.ID)
		if err != nil || store.Verify(g) != nil {
			r.Issues = append(r.Issues, "Cannot verify the latest configuration backup. Run mug backup verify config.")
		} else if notice, err := configDifference(paths, g); err != nil {
			r.Issues = append(r.Issues, "Cannot compare current configuration. Run mug backup verify config -v.")
		} else if notice != "" {
			r.Review = append(r.Review, notice)
		}
		return
	}
}

func (r *healthReport) inspectCLI(paths userPaths, state lockState, cfg *userConfig) {
	r.Packages = len(state.Packages)
	for _, name := range sortedNames(state.Packages) {
		rec := state.Packages[name]
		r.Commands += len(rec.Commands)
		if err := cfg.checkRecord(name, rec); err != nil {
			r.Review = append(r.Review, err.Error())
		}
		if repair, err := needsRepair(paths, name, rec); err != nil {
			r.Issues = append(r.Issues, name+" · "+err.Error())
			continue
		} else if repair {
			r.Issues = append(r.Issues, name+" · missing managed link. Run mug sync --dry-run")
			continue
		}
		shadowed := unselectedCommands(paths, state, name)
		if len(shadowed) > 0 {
			r.Review = append(r.Review, fmt.Sprintf("%s · PATH in this session selects another copy or misses %s. Run mug doctor %s", name, strings.Join(shadowed, ", "), shadowed[0]))
		}
	}
	if cfg != nil {
		for _, name := range sortedKeys(cfg.packages) {
			if _, ok := state.Packages[name]; !ok {
				r.Issues = append(r.Issues, name+" · declared but not recorded. Run mug sync --dry-run")
			}
		}
	}
}

func (r *healthReport) inspectInventory(items []inventoryItem, cfg *userConfig, detailed bool) {
	archives := map[string]bool{}
	var refresh []string
	var lastUpdate int
	for _, it := range items {
		if it.Kind == "app" && it.Status != "missing" && it.Path != "" {
			r.Apps++
		}
		switch it.Source {
		case "nixmug-app":
			r.Archives++
			archives[it.Name] = true
		case "nixmug-local":
			if it.Kind == "app" {
				r.Snapshots++
			}
		case "nixmug-output":
			r.NixCopies++
		case "app-store":
			if it.Managed {
				r.Store++
			}
		case "nixmug-pkg":
			r.Installers++
		case "launchd":
			r.Services++
		case "nixmug":
			continue // Report command problems once, above.
		}
		name, detail := it.displayName(detailed), it.nextStep(detailed)
		for _, check := range it.Extensions {
			if check.Bundled == "" {
				r.Issues = append(r.Issues, name+" · "+extensionSummary(check))
			} else if check.NeedsReview() {
				r.Review = append(r.Review, name+" · "+extensionSummary(check))
			}
		}
		if detail == "" {
			detail = strings.Join(it.Notes, ". ")
		}
		if detail == "" {
			detail = "Check mug list --all"
		}
		switch {
		case it.Status == "missing" || it.Status == "conflict" || it.Status == "unknown" && it.Changed:
			r.Issues = append(r.Issues, name+" · "+detail)
		case it.Kind == "installer" && it.Changed && it.Installed != "":
			r.Review = append(r.Review, fmt.Sprintf("%s · installed %s, recovery %s. %s", name, it.Installed, it.Version, detail))
		case it.Changed && it.Kind == "app" && strings.HasPrefix(it.Source, "nixmug-"):
			live, saved := it.Version, it.Recorded
			if live == saved {
				live += " (" + it.Build + ")"
				saved += " (" + it.RecordedBuild + ")"
			}
			refresh = append(refresh, it.Path)
			lastUpdate = len(r.Review)
			r.Review = append(r.Review, fmt.Sprintf("%s · installed %s, recovery %s", name, live, saved))
		case it.Duplicate:
			r.Review = append(r.Review, name+" · multiple sources. Check mug list --all")
		case it.Changed || it.Status == "unknown":
			r.Review = append(r.Review, name+" · "+detail)
		}
	}
	if len(refresh) > 0 {
		r.Review[lastUpdate] += ". Preview with " + appRefreshHint(refresh...)
	}
	if cfg != nil {
		for _, name := range sortedKeys(cfg.apps) {
			if !archives[name] {
				r.Issues = append(r.Issues, name+" · missing app record. Run mug sync --dry-run")
			}
		}
	}
}
