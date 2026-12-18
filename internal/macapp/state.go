package macapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"nixmug/internal/nix"
	"nixmug/internal/userdir"
)

// Record describes an installed app and its verified restore input.
type Record struct {
	Name                     string                     `json:"name"`
	BundleName               string                     `json:"bundle_name"`
	SourceURL                string                     `json:"source_url"`
	Version                  string                     `json:"version"`
	BundleVersion            string                     `json:"bundle_version"`
	BundleID                 string                     `json:"bundle_id"`
	BundleBuild              string                     `json:"bundle_build"`
	TeamID                   string                     `json:"team_id,omitempty"`
	SignatureSubject         string                     `json:"signature_subject,omitempty"`
	AdHoc                    bool                       `json:"ad_hoc,omitempty"`
	MinimumOS                string                     `json:"minimum_os"`
	Architectures            []string                   `json:"architectures"`
	DMGSHA256                string                     `json:"dmg_sha256"`
	DMGSHA512                string                     `json:"dmg_sha512,omitempty"`
	SparklePublicKey         string                     `json:"sparkle_public_key,omitempty"`
	SparkleEd25519           string                     `json:"sparkle_ed25519,omitempty"`
	SparkleRequireSignedFeed *bool                      `json:"sparkle_require_signed_feed,omitempty"`
	DMGSize                  int64                      `json:"dmg_size"`
	StorePath                string                     `json:"store_path"`
	InstalledPath            string                     `json:"installed_path"`
	Placement                string                     `json:"placement,omitempty"`
	BundleCDHash             string                     `json:"bundle_cdhash,omitempty"`
	BundleDigest             string                     `json:"bundle_digest,omitempty"`
	InstalledDigest          string                     `json:"installed_digest,omitempty"`
	SourceKind               string                     `json:"source_kind,omitempty"`
	SourceCatalog            string                     `json:"source_catalog,omitempty"`
	SourceToken              string                     `json:"source_token,omitempty"`
	SourceMetadataSHA256     string                     `json:"source_metadata_sha256,omitempty"`
	Previous                 *Record                    `json:"previous,omitempty"`
	extraFields              map[string]json.RawMessage `json:"-"`
}
type appState struct {
	Version     int                        `json:"version"`
	Apps        map[string]Record          `json:"apps"`
	Archived    map[string]Record          `json:"archived,omitempty"`
	History     []Record                   `json:"unmanaged_history,omitempty"`
	extraFields map[string]json.RawMessage `json:"-"`
}

func (r *Record) UnmarshalJSON(data []byte) error {
	type plain Record
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = Record(decoded)
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	var known map[string]json.RawMessage
	encoded, _ := json.Marshal(plain(*r))
	_ = json.Unmarshal(encoded, &known)
	for key := range known {
		delete(all, key)
	}
	r.extraFields = all
	return nil
}

func (r Record) MarshalJSON() ([]byte, error) {
	type plain Record
	data, err := json.Marshal(plain(r))
	if err != nil {
		return nil, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	for key, value := range r.extraFields {
		if _, exists := all[key]; !exists {
			all[key] = value
		}
	}
	return json.Marshal(all)
}

func (s *appState) UnmarshalJSON(data []byte) error {
	type plain appState
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*s = appState(decoded)
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	delete(all, "version")
	delete(all, "apps")
	delete(all, "archived")
	delete(all, "unmanaged_history")
	s.extraFields = all
	return nil
}

func (s appState) MarshalJSON() ([]byte, error) {
	type plain appState
	data, err := json.Marshal(plain(s))
	if err != nil {
		return nil, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	for key, value := range s.extraFields {
		if _, exists := all[key]; !exists {
			all[key] = value
		}
	}
	return json.Marshal(all)
}

func appStatePaths() (string, string, string, error) {
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) || home == string(filepath.Separator) {
		return "", "", "", errors.New("HOME is invalid")
	}
	homeInfo, err := os.Lstat(home)
	if err != nil || !homeInfo.IsDir() || homeInfo.Mode()&os.ModeSymlink != 0 {
		return "", "", "", errors.New("HOME must be a regular directory")
	}
	dir := filepath.Join(home, ".local", "share", "nixmug", "apps")
	root := filepath.Join(dir, "roots")
	destination := filepath.Join(home, "Applications", "NixMug")
	return dir, root, destination, nil
}
func lockApps(dir string) (func(), error) {
	if err := nix.CheckInstallRecord(); err != nil {
		return nil, err
	}
	home := os.Getenv("HOME")
	if err := userdir.EnsureChain(home, dir, 0700); err != nil {
		return nil, err
	}
	if err := userdir.VerifyDirectory(dir, true); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("app management directory is not a regular directory")
	}
	lockPath := filepath.Join(dir, "lock")
	if info, err := os.Lstat(lockPath); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("app operation lock is not a safe regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another app operation is running")
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}
func readAppState(path string) (appState, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return appState{Version: 1, Apps: map[string]Record{}}, nil
	}
	if err != nil {
		return appState{}, err
	}
	var s appState
	if err := json.Unmarshal(data, &s); err != nil || s.Version != 1 || s.Apps == nil {
		return appState{}, errors.New("app management record is corrupted or unsupported")
	}
	return s, nil
}

// SavedApp holds only the identity needed to check a registration against
// existing publisher archives and local copies. It grants no install rights.
type SavedApp struct {
	Name, Path, BundleID string
	Archived             bool
	Transferred          bool
}

// CheckConflict accepts partial identities before a download. The verified
// identity is checked again before confirmation or a change to the store.
func (saved SavedApp) CheckConflict(name, path, id string) error {
	if name != "" && strings.EqualFold(name, saved.Name) ||
		path != "" && path == saved.Path || id != "" && strings.EqualFold(id, saved.BundleID) {
		if saved.Transferred {
			return fmt.Errorf("a transferred copy named %s already exists. Review mug app recovery %s", saved.Name, saved.Name)
		}
		if saved.Archived {
			return fmt.Errorf("a saved copy already exists. Review mug app recovery %s", saved.Name)
		}
		return fmt.Errorf("already managed as %s. Check mug doctor %s", saved.Name, saved.Name)
	}
	return nil
}

func (s appState) checkSavedApps(name, path, id string, local []SavedApp) error {
	for key, rec := range s.Archived {
		saved := SavedApp{Name: key, Path: rec.InstalledPath, BundleID: rec.BundleID, Archived: true}
		if err := saved.CheckConflict(name, path, id); err != nil {
			return err
		}
	}
	return CheckSavedApps(local, name, path, id)
}

// CheckSavedApps lets previews and imports use the same identity checks.
func CheckSavedApps(copies []SavedApp, name, path, id string) error {
	for _, saved := range copies {
		if err := saved.CheckConflict(name, path, id); err != nil {
			return err
		}
	}
	return nil
}

func writeAppState(path string, s appState) error {
	for key, app := range s.Apps {
		if err := s.checkSavedApps(key, app.InstalledPath, app.BundleID, nil); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".apps-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (rec Record) diskDigest() string {
	if rec.Placement == "external" && rec.InstalledDigest != "" {
		return rec.InstalledDigest
	}
	return rec.BundleDigest
}

// Keep a record of the two most recent alternatives, excluding the archive
// being restored. Copy entries so an aborted operation leaves state intact.
func (rec Record) historyExcept(digest string) *Record {
	head := rec
	head.Previous = nil
	for older := rec.Previous; older != nil; older = older.Previous {
		if older.DMGSHA256 != digest {
			second := *older
			second.Previous = nil
			head.Previous = &second
			break
		}
	}
	return &head
}

func (rec Record) archive(digest string) *Record {
	for r := &rec; r != nil; r = r.Previous {
		if r.DMGSHA256 == digest {
			return r
		}
	}
	return nil
}

func validateAppRecord(rec Record, roots, dest string) error {
	seen := map[string]bool{}
	for r := &rec; r != nil; r = r.Previous {
		if len(seen) >= 3 || seen[r.DMGSHA256] || r.Name != rec.Name || r.BundleName != rec.BundleName ||
			r.BundleID != rec.BundleID || r.InstalledPath != rec.InstalledPath || r.TeamID != rec.TeamID ||
			(r.Placement == "external") != (rec.Placement == "external") {
			return errors.New("inconsistent app recovery history")
		}
		seen[r.DMGSHA256] = true
		if err := validateAppRelease(*r, dest); err != nil {
			return err
		}
	}
	return nil
}

func validateAppRelease(rec Record, dest string) error {
	if rec.InstalledDigest != "" && (rec.Placement != "external" || rec.AdHoc || !sha256Hex.MatchString(rec.InstalledDigest) || !sha256Hex.MatchString(rec.BundleDigest)) {
		return errors.New("invalid installed Cask digest")
	}
	validSource := strings.HasPrefix(rec.SourceURL, "https://") && rec.SourceKind != "direct-local"
	if rec.SourceKind == "direct-local" {
		validSource = validateLocalDMGOrigin(rec.SourceURL) == nil
	} else if rec.SourceKind == "direct-https" || rec.SourceKind == "sparkle-update" || rec.SourceKind == "electron-update" {
		validSource = appSourceURLValidator(rec.SourceURL) == nil
	}
	if !validAppName(rec.Name) || rec.BundleName == "" || filepath.Base(rec.BundleName) != rec.BundleName || !strings.HasSuffix(rec.BundleName, ".app") || rec.Version == "" || rec.BundleVersion == "" || rec.BundleID == "" || !sha256Hex.MatchString(rec.DMGSHA256) || rec.DMGSize <= 0 || !validSource {
		return errors.New("required Nix record fields are invalid")
	}
	if !filepath.IsAbs(rec.StorePath) || !strings.HasPrefix(filepath.Clean(rec.StorePath), "/nix/store/") {
		return errors.New("pinned DMG store path is invalid")
	}
	want := filepath.Join(dest, rec.BundleName)
	switch rec.Placement {
	case "", "managed":
		if filepath.Clean(rec.InstalledPath) != want {
			return errors.New("install path is outside the managed directory")
		}
	case "external":
		if !filepath.IsAbs(rec.InstalledPath) || filepath.Clean(rec.InstalledPath) != rec.InstalledPath || filepath.Base(rec.InstalledPath) != rec.BundleName || filepath.Clean(rec.InstalledPath) == filepath.Clean(want) {
			return errors.New("external install path is invalid")
		}
	default:
		return errors.New("app placement type is invalid")
	}
	return nil
}
