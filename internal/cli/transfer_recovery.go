package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"
	"nixmug/internal/backup"
	"nixmug/internal/macapp"
	"nixmug/internal/userdir"
)

// Both archive and include reserve the name until the user forgets the
// copy or restores it from the verified transfer.
func (cfg *userConfig) transferredNames() []macapp.SavedApp {
	var saved []macapp.SavedApp
	if cfg != nil {
		for name := range cfg.transferApps {
			saved = append(saved, macapp.SavedApp{Name: name, Transferred: true})
		}
	}
	return saved
}

func (cfg *userConfig) checkTransferName(name string) error {
	return macapp.CheckSavedApps(cfg.transferredNames(), name, "", "")
}

func (cfg *userConfig) registerApp(section, name, line string) (*userConfig, error) {
	if err := cfg.checkTransferName(name); err != nil {
		return nil, err
	}
	return cfg.edit(section, name, line)
}

// Only a verified restore can replace the transfer choice in the same write.
func (cfg *userConfig) recordRestoredApp(section, name, line string) (*userConfig, error) {
	if cfg.transferApps[name] != "" {
		var err error
		cfg, err = cfg.edit("transfer_apps", name, "")
		if err != nil {
			return nil, err
		}
	}
	return cfg.registerApp(section, name, line)
}

func stagedCopyError(name string, err error) error {
	return fmt.Errorf("cannot verify %s in ~/%s. Recover its files from the original transfer or review mug app recovery %s forget: %w", name, recoveryFolder, name, err)
}

// Only the separately verified manifest identifies the files for a name.
// A config entry alone, or a loose file in the recovery folder, is insufficient.
func stagedRecords(paths userPaths, names []string) (string, map[string]transferredApp, error) {
	if len(names) == 0 {
		return "", nil, nil
	}
	m, err := verifiedRecovery(paths)
	if err != nil {
		return "", nil, stagedCopyError(names[0], err)
	}
	home, err := filepath.EvalSymlinks(paths.Home)
	if err != nil {
		return "", nil, err
	}
	root := filepath.Join(home, recoveryFolder)
	if err := userdir.VerifyDirectory(root, true); err != nil {
		return "", nil, stagedCopyError(names[0], err)
	}
	apps, err := m.applications(root, names...)
	if err != nil {
		return "", nil, err
	}
	for _, name := range names {
		if !slices.Contains(m.ArchiveOnly, name) {
			// A stale choice must not hide other records in the listing.
			delete(apps, name)
		}
	}
	return root, apps, nil
}

func stagedCopies(paths userPaths, names []string) (string, map[string]transferredApp, error) {
	root, apps, err := stagedRecords(paths, names)
	if err != nil {
		return "", nil, err
	}
	for _, name := range names {
		if _, ok := apps[name]; !ok {
			return "", nil, stagedCopyError(name, errors.New("no verified archive-only record"))
		}
		if err := apps[name].files().copyFiles(root, ""); err != nil {
			return "", nil, stagedCopyError(name, err)
		}
	}
	return root, apps, nil
}

func (a transferredApp) files() transferMedia {
	if a.archive != nil {
		return transferMedia{Archives: []transferArchive{*a.archive}}
	}
	return transferMedia{Copies: []backup.Generation{*a.group}}
}

func (m *transferMedia) collectStaged(paths userPaths, registered map[string]appChange) error {
	cfg := paths.config
	// Never silently drop a transferred copy if records conflict on disk.
	reserved := cfg.transferredNames()
	for name := range registered {
		if err := macapp.CheckSavedApps(reserved, name, "", ""); err != nil {
			return err
		}
	}
	names := sortedKeys(cfg.transferApps)
	root, apps, err := stagedCopies(paths, names)
	if err != nil || len(names) == 0 {
		return err
	}
	m.staged = make(map[string]string)
	for _, name := range names {
		a := apps[name]
		if a.archive != nil {
			record := *a.archive
			record.label = name
			m.staged[record.File] = root
			m.Archives = append(m.Archives, record)
		} else {
			if cfg.recovery[name] != "" || cfg.archived[name] != "" {
				return fmt.Errorf("recovery group %s conflicts with a transferred app", name)
			}
			for _, it := range a.group.Items {
				n, err := backup.MaterializedSize(filepath.Join(root, name, it.Path))
				if err != nil {
					return stagedCopyError(name, err)
				}
				m.localBytes += n
			}
			m.staged[name] = root
			m.Copies = append(m.Copies, *a.group)
		}
		if cfg.transferApps[name] == "archive" {
			m.ArchiveOnly = append(m.ArchiveOnly, name)
		}
	}
	return nil
}

func changeStagedRecovery(paths userPaths, name, action string, apply, unlink bool) error {
	if unlink {
		return errors.New("a staged copy has no installed command links")
	}
	cfg := paths.config
	if action == "" {
		fmt.Printf("%s  ·  %s  ·  ~/%s\n%s\n", name, recoveryMode(cfg.transferApps[name] == "archive"), recoveryFolder, appRecoveryHelp)
		return nil
	}
	line := ""
	if action != "forget" {
		if _, _, err := stagedCopies(paths, []string{name}); err != nil {
			return err
		}
		line = fmt.Sprintf("%s = %q", toml.Key{name}.String(), action)
	}
	next, err := cfg.edit("transfer_apps", name, line)
	if err != nil {
		return err
	}
	fmt.Println("Transferred copy ", name)
	printRecoveryChoice(action)
	if !apply {
		fmt.Println("Preview only. Add --apply to save this choice.")
		return nil
	}
	if err := writeConfig(paths, cfg.raw, next.raw); err != nil {
		return err
	}
	fmt.Println("Recovery choice saved. No app or saved copy was deleted.")
	return nil
}
