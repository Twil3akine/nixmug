package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

//go:embed apps/catalog.json
var embeddedAppCatalog embed.FS
var appCatalogFile string
var appCommand = exec.Command
var appToolRunner = func(name string, args ...string) (string, error) {
	var out, stderr bytes.Buffer
	cmd := appCommand(name, args...)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s に失敗しました: %w: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	if name == "codesign" {
		return out.String() + stderr.String(), nil
	}
	return out.String(), nil
}
var appQuarantine = quarantineApp
var appOS = runtime.GOOS
var appArch = runtime.GOARCH
var appRunningCode = runningAppCode
var appDiskInspector = inspectDiskApp
var appManagedAppAuditor = auditManagedApps
var appRestoreConfirm = confirmAppRestore
var appBundleSwap = swapAppBundles
var appAppPublisher = publishAppNoReplace
var appRestoreMaterializer = materializeAppAt
var appRestoreStateWriter = writeAppState

const kagaminaHostDMGURL = "https://github.com/Twil3akine/Kagamina/releases/download/v1.2.0/KagaminaHost-v1.2.0-arm64.dmg"
const githubReleaseAssetsHost = "release-assets.githubusercontent.com"

var appHTTPClient = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: checkAppDMGRedirect}
var appSourceClientFactory = newAppSourceHTTPClient
var appSourceURLValidator = validateAppSourceURL

type appRecord struct {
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
	SourceKind               string                     `json:"source_kind,omitempty"`
	SourceCatalog            string                     `json:"source_catalog,omitempty"`
	SourceToken              string                     `json:"source_token,omitempty"`
	SourceMetadataSHA256     string                     `json:"source_metadata_sha256,omitempty"`
	Previous                 *appRecord                 `json:"previous,omitempty"`
	extraFields              map[string]json.RawMessage `json:"-"`
}
type appState struct {
	Version     int                        `json:"version"`
	Apps        map[string]appRecord       `json:"apps"`
	extraFields map[string]json.RawMessage `json:"-"`
}

func (r *appRecord) UnmarshalJSON(data []byte) error {
	type plain appRecord
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = appRecord(decoded)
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

func (r appRecord) MarshalJSON() ([]byte, error) {
	type plain appRecord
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

func runAppCommand(args []string) int {
	if len(args) == 0 || args[0] == "help" {
		fmt.Println("使い方:\n  mug app list\n  mug app install NAME\n  mug app install ./Example.dmg\n  mug app install https://example.com/Example.dmg\n  mug app import /Applications/Example.app [--from cask:TOKEN|catalog:NAME|DMG]\n  mug app adopt NAME\n  mug app sync [NAME]\n  mug app restore NAME [--previous]\n\nimportは一意な配布元を探し、既存.appを動かさず配布DMGとの署名・版・内容の一致を確認して復元用DMGを管理します。adoptは管理記録が必要です。Nani/Pacoは組み込みfeed、他の管理済みアプリは記録済みNix固定版にある対応済みSparkle/Electron設定から自己更新版を検証します。非対応の更新形式は拒否します。")
		return 0
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return usageError("app list に引数は指定できません")
		}
		return listApps()
	case "install":
		if len(args) != 2 || (!validAppName(args[1]) && !isDirectAppSource(args[1])) {
			return usageError("app install にはアプリ名、DMG path、またはHTTPS URLを1つ指定してください")
		}
		return installApp(args[1])
	case "adopt":
		if len(args) != 2 || !validAppName(args[1]) {
			return usageError("app adopt にはアプリ名を1つ指定してください")
		}
		return adoptApp(args[1])
	case "import":
		if (len(args) != 2 && len(args) != 4) || (len(args) == 4 && args[2] != "--from") || !filepath.IsAbs(args[1]) || (len(args) == 4 && args[3] == "") {
			return usageError("app import には絶対.app path と任意の --from 配布元を指定してください")
		}
		source := ""
		if len(args) == 4 {
			source = args[3]
		}
		return importApp(args[1], source)
	case "restore":
		if (len(args) != 2 && len(args) != 3) || !validAppName(args[1]) || (len(args) == 3 && args[2] != "--previous") {
			return usageError("app restore にはアプリ名と任意の--previousを指定してください")
		}
		return restoreApp(args[1], len(args) == 3)
	case "sync":
		if len(args) > 2 || len(args) == 2 && !validAppName(args[1]) {
			return usageError("app sync の対象は省略またはアプリ名1つです")
		}
		name := ""
		if len(args) == 2 {
			name = args[1]
		}
		return syncApps(name)
	default:
		return usageError("app のサブコマンドが分かりません: " + args[0])
	}
}

func loadAppCatalog() (map[string]appDistribution, error) {
	var data []byte
	var err error
	if appCatalogFile == "" {
		data, err = embeddedAppCatalog.ReadFile("apps/catalog.json")
	} else {
		data, err = os.ReadFile(appCatalogFile)
	}
	if err != nil {
		return nil, fmt.Errorf("アプリ配布定義を読み込めません: %w", err)
	}
	var entries []appDistribution
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("アプリ配布定義を解析できません: %w", err)
	}
	out := make(map[string]appDistribution, len(entries))
	for _, entry := range entries {
		if _, ok := out[entry.Name]; ok {
			return nil, fmt.Errorf("アプリ定義が重複しています: %s", entry.Name)
		}
		out[entry.Name] = entry
	}
	return out, nil
}
func listApps() int {
	catalog, err := loadAppCatalog()
	if err != nil {
		printError("アプリ定義を確認できません", err)
		return 1
	}
	names := make([]string, 0, len(catalog))
	for n := range catalog {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Println("管理アプリの状態:")
	appManagedAppAuditor()
	if len(names) == 0 {
		fmt.Println("利用可能なアプリ定義はありません。公式配布元と取得物を確認後、apps/catalog.json に追加してください。")
		return 0
	}
	for _, n := range names {
		d := catalog[n]
		if err := d.validate(); err != nil {
			fmt.Printf("%s: 未検証 (%v)\n", n, err)
		} else {
			fmt.Printf("%s %s: DMG SHA-256定義あり。bundle/署名照合はインストール時に実施します\n", n, d.Version)
		}
	}
	return 0
}

func appStatePaths() (string, string, string, error) {
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) || home == string(filepath.Separator) {
		return "", "", "", errors.New("HOMEが不正です")
	}
	homeInfo, err := os.Lstat(home)
	if err != nil || !homeInfo.IsDir() || homeInfo.Mode()&os.ModeSymlink != 0 {
		return "", "", "", errors.New("HOMEは通常のディレクトリである必要があります")
	}
	dir := filepath.Join(home, ".local", "share", "nixmug", "apps")
	root := filepath.Join(dir, "roots")
	destination := filepath.Join(home, "Applications", "NixMug")
	return dir, root, destination, nil
}
func lockApps(dir string) (func(), error) {
	home := os.Getenv("HOME")
	if err := ensureDirectoryChain(home, dir, 0700); err != nil {
		return nil, err
	}
	if err := verifyManagedDirectory(dir, true); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("app管理領域が通常のディレクトリではありません")
	}
	lockPath := filepath.Join(dir, "lock")
	if info, err := os.Lstat(lockPath); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("app操作ロックが安全な通常ファイルではありません")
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
		return nil, errors.New("別のapp操作が実行中です")
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}
func readAppState(path string) (appState, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return appState{Version: 1, Apps: map[string]appRecord{}}, nil
	}
	if err != nil {
		return appState{}, err
	}
	var s appState
	if err := json.Unmarshal(data, &s); err != nil || s.Version != 1 || s.Apps == nil {
		return appState{}, errors.New("アプリ管理記録が壊れているか非対応です")
	}
	return s, nil
}
func writeAppState(path string, s appState) error {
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
func installApp(name string) int { return mutateApp(name) }
func syncApps(name string) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "app管理はApple Silicon macOSでのみ利用できます")
		return 1
	}
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		printError("アプリ領域を確認できません", err)
		return 1
	}
	unlock, err := lockApps(dir)
	if err != nil {
		printError("アプリ操作を開始できません", err)
		return 1
	}
	defer unlock()
	if err := refusePendingAppRestore(dir); err != nil {
		printError("未完了のアプリ復元があるため同期を止めました", err)
		return 1
	}
	state, err := readAppState(filepath.Join(dir, "apps.json"))
	if err != nil {
		printError("アプリ記録を確認できません", err)
		return 1
	}
	names := make([]string, 0)
	if name != "" {
		names = append(names, name)
	} else {
		for n := range state.Apps {
			names = append(names, n)
		}
		sort.Strings(names)
	}
	if len(names) == 0 {
		fmt.Println("復元対象のアプリはありません")
		return 0
	}
	fmt.Println("管理アプリの状態（読み取り専用。syncでは置き換えません）:")
	appManagedAppAuditor()
	failed := false
	for _, n := range names {
		record, ok := state.Apps[n]
		if !ok {
			fmt.Fprintf(os.Stderr, "%s: 管理記録がありません\n", n)
			failed = true
			continue
		}
		if err := validateAppRecord(record, roots, dest); err != nil {
			fmt.Fprintf(os.Stderr, "%s: 管理記録を検証できません: %v\n", n, err)
			failed = true
			continue
		}
		if source := appSourceSummary(record); source != "" {
			fmt.Printf("%s: 配布元記録: %s\n", n, source)
		}
		if record.Placement == "external" {
			if _, err := os.Lstat(record.InstalledPath); err == nil {
				_, status := appDiskInspector(record.InstalledPath, record)
				running, runErr := appRunningCode(record.BundleID)
				if strings.HasPrefix(status, "Nix記録と一致") && runErr == nil && (!running.Found || runningMatchesRecord(running, record)) {
					fmt.Printf("%s: 外部.appは記録済み版と一致しています。配置先は変更しません\n", n)
				} else {
					fmt.Fprintf(os.Stderr, "%s: 外部.appは変更しません (%s)。復元用DMG: %s\n", n, status, record.StorePath)
					failed = true
				}
			} else if errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "%s: 外部.appが見つかりません。自動配置はせず、復元用DMGを保持しています: %s\n", n, record.StorePath)
				failed = true
			} else {
				fmt.Fprintf(os.Stderr, "%s: 外部.appを確認できません。復元用DMG: %s (%v)\n", n, record.StorePath, err)
				failed = true
			}
			continue
		}
		if _, err := os.Lstat(record.InstalledPath); err == nil {
			_, diskStatus := appDiskInspector(record.InstalledPath, record)
			running, runErr := appRunningCode(record.BundleID)
			switch {
			case strings.HasPrefix(diskStatus, "Nix記録と一致") && runErr == nil && (!running.Found || runningMatchesRecord(running, record)):
				fmt.Printf("%s: 記録済み復元版と一致しています。変更はありません\n", n)
			case runErr != nil:
				fmt.Fprintf(os.Stderr, "%s: 起動状態を確認できないため既存アプリを保ちました: %v\n", n, runErr)
				failed = true
			case running.Found:
				fmt.Fprintf(os.Stderr, "%s: 起動中コードを復元版と確認できないため既存アプリを保ちました (PID %d)\n", n, running.PID)
				failed = true
			default:
				fmt.Fprintf(os.Stderr, "%s: %s。syncでは既存アプリを置き換えません\n", n, diskStatus)
				if strings.Contains(diskStatus, "未検証の差分あり") && (n == "nani" || n == "paco") {
					fmt.Fprintf(os.Stderr, "\t対処: 検証済みの自己更新版を取り込む場合は `mug app adopt %s`、以前の版へ戻す場合は確認後に `mug app restore %s --previous` を実行してください\n", n, n)
				} else {
					fmt.Fprintln(os.Stderr, "\t対処: 既存アプリと記録を維持しました。状態を確認してから明示的な復元を実行してください")
				}
				failed = true
			}
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "%s: 配置先を確認できません: %v\n", n, err)
			failed = true
			continue
		}
		running, runErr := appRunningCode(record.BundleID)
		if runErr != nil || running.Found {
			if runErr != nil {
				fmt.Fprintf(os.Stderr, "%s: 起動状態を確認できないため復元を保留します: %v\n", n, runErr)
			} else {
				fmt.Fprintf(os.Stderr, "%s: 実行中プロセスがあるため復元を保留します (PID %d)\n", n, running.PID)
			}
			failed = true
			continue
		}
		pinned, err := ensureAppPinned(dir, roots, record)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: 固定DMGを再取得できません: %v\n", n, err)
			failed = true
			continue
		}
		if pinned.StorePath != record.StorePath {
			record = pinned
			state.Apps[n] = record
			if err := writeAppState(filepath.Join(dir, "apps.json"), state); err != nil {
				fmt.Fprintf(os.Stderr, "%s: 復元記録を更新できません: %v\n", n, err)
				failed = true
				continue
			}
		}
		if err := materializeApp(record, roots, dest); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", n, err)
			failed = true
		} else if hash, hashErr := verifiedInstalledCDHash(record); hashErr != nil {
			fmt.Fprintf(os.Stderr, "%s: 配置しましたが実行版照合用CDHashを記録できません。状態は未検証です: %v\n", n, hashErr)
			failed = true
		} else {
			record.BundleCDHash = hash
			state.Apps[n] = record
			if err := writeAppState(filepath.Join(dir, "apps.json"), state); err != nil {
				fmt.Fprintf(os.Stderr, "%s: CDHash記録を保存できません: %v\n", n, err)
				failed = true
				continue
			}
			fmt.Printf("%s: 記録済みDMGから復元しました\n", n)
		}
	}
	if failed {
		return 1
	}
	return 0
}
func mutateApp(name string) int {
	if isDirectAppSource(name) {
		return installDirectApp(name)
	}
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "app管理はApple Silicon macOSでのみ利用できます")
		return 1
	}
	catalog, err := loadAppCatalog()
	if err != nil {
		printError("アプリ定義を確認できません", err)
		return 1
	}
	d, ok := catalog[name]
	if !ok {
		return installCaskApp(name)
	}
	if err := d.validate(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: 未検証のため配置しません: %v\n", name, err)
		return 1
	}
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		printError("アプリ領域を確認できません", err)
		return 1
	}
	unlock, err := lockApps(dir)
	if err != nil {
		printError("アプリ操作を開始できません", err)
		return 1
	}
	defer unlock()
	if err := refusePendingAppRestore(dir); err != nil {
		printError("未完了のアプリ復元があるため操作を止めました", err)
		return 1
	}
	state, err := readAppState(filepath.Join(dir, "apps.json"))
	if err != nil {
		printError("アプリ記録を確認できません", err)
		return 1
	}
	if rec, exists := state.Apps[name]; exists {
		if _, err := os.Lstat(rec.InstalledPath); err == nil {
			fmt.Fprintf(os.Stderr, "%s: 管理対象が既に配置されています。自動上書きはしません\n", name)
			return 1
		}
		if errors.Is(err, os.ErrNotExist) {
			if err := validateAppRecord(rec, roots, dest); err != nil {
				printError("管理記録を検証できません", err)
				return 1
			}
			pinned, err := ensureAppPinned(dir, roots, rec)
			if err != nil {
				printError("固定DMGを再取得できません", err)
				return 1
			}
			if pinned.StorePath != rec.StorePath {
				rec = pinned
				state.Apps[name] = rec
				if err := writeAppState(filepath.Join(dir, "apps.json"), state); err != nil {
					printError("復元記録を更新できません", err)
					return 1
				}
			}
			if code := syncOne(rec, roots, dest); code != 0 {
				return code
			}
			hash, err := verifiedInstalledCDHash(rec)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s: 復元しましたがCDHashを記録できません。状態は未検証です: %v\n", name, err)
				return 1
			}
			rec.BundleCDHash = hash
			state.Apps[name] = rec
			if err := writeAppState(filepath.Join(dir, "apps.json"), state); err != nil {
				printError("CDHash記録を保存できません", err)
				return 1
			}
			return 0
		}
		return 1
	}
	if _, err := os.Lstat(filepath.Join(dest, d.BundleName)); err == nil {
		fmt.Fprintln(os.Stderr, "配置先に既存項目があるため上書きしません")
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		printError("配置先を確認できません", err)
		return 1
	}
	rec, err := fetchAndPinApp(dir, roots, d)
	if err != nil {
		printError("アプリDMGを検証・固定できませんでした", err)
		return 1
	}
	rec.InstalledPath = filepath.Join(dest, d.BundleName)
	state.Apps[name] = rec
	if err := writeAppState(filepath.Join(dir, "apps.json"), state); err != nil {
		removeOwnedAppRoot(roots, rec)
		printError("復元記録を保存できませんでした", err)
		return 1
	}
	if err := materializeApp(rec, roots, dest); err != nil {
		printError("アプリを配置できませんでした", err)
		return 1
	}
	hash, err := verifiedInstalledCDHash(rec)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: アプリは配置されましたがCDHashを記録できず、復元版は未検証です: %v\n", rec.Name, err)
		return 1
	}
	rec.BundleCDHash = hash
	state.Apps[rec.Name] = rec
	if err := writeAppState(filepath.Join(dir, "apps.json"), state); err != nil {
		printError("CDHash記録を保存できませんでした", err)
		return 1
	}
	fmt.Printf("%s %s を %s に配置しました\n", name, d.Version, rec.InstalledPath)
	return 0
}
func syncOne(rec appRecord, roots, dest string) int {
	if err := materializeApp(rec, roots, dest); err != nil {
		printError("欠損した管理アプリを復元できませんでした", err)
		return 1
	}
	fmt.Printf("%s: 欠損したアプリを復元しました\n", rec.Name)
	return 0
}
func fetchAndPinApp(dir, roots string, d appDistribution) (appRecord, error) {
	downloads := filepath.Join(dir, "downloads")
	if err := ensureDirectoryChain(os.Getenv("HOME"), downloads, 0700); err != nil {
		return appRecord{}, err
	}
	if err := verifyManagedDirectory(downloads, true); err != nil {
		return appRecord{}, err
	}
	download := filepath.Join(dir, "downloads", d.DMGSHA256+".dmg")
	if _, err := os.Lstat(download); errors.Is(err, os.ErrNotExist) {
		if err := downloadAppDMG(download, d); err != nil {
			return appRecord{}, err
		}
	} else if err != nil {
		return appRecord{}, err
	}
	return pinVerifiedAppDMG(dir, roots, d, download)
}

// pinVerifiedAppDMG turns an already verified local DMG into a GC-rooted Nix
// input. The caller owns the download and chooses when it is persisted.
func pinVerifiedAppDMG(dir, roots string, d appDistribution, download string) (appRecord, error) {
	if err := verifyDMGIdentity(download, d); err != nil {
		return appRecord{}, err
	}
	storePath, err := runAppTool("nix-store", "--add-fixed", "sha256", download)
	if err != nil {
		return appRecord{}, err
	}
	storePath = strings.TrimSpace(storePath)
	if !filepath.IsAbs(storePath) || strings.ContainsAny(storePath, "\r\n\t ") || !strings.HasPrefix(filepath.Clean(storePath), "/nix/store/") {
		return appRecord{}, errors.New("nix-store が不正なstore pathを返しました")
	}
	rootPath := filepath.Join(roots, d.Name+"-"+d.DMGSHA256)
	rootCommitted := false
	defer func() {
		if !rootCommitted {
			if target, err := os.Readlink(rootPath); err == nil && target == storePath {
				_ = os.Remove(rootPath)
			}
		}
	}()
	if err := ensureDirectoryChain(os.Getenv("HOME"), roots, 0700); err != nil {
		return appRecord{}, err
	}
	if err := verifyManagedDirectory(roots, true); err != nil {
		return appRecord{}, err
	}
	if _, err := os.Lstat(rootPath); err == nil {
		return appRecord{}, errors.New("既存GC rootを確認できないため上書きしません")
	}
	if _, err := runAppTool("nix-store", "--add-root", rootPath, "--indirect", "--realise", storePath); err != nil {
		return appRecord{}, err
	}
	rootInfo, err := os.Lstat(rootPath)
	if err != nil || rootInfo.Mode()&os.ModeSymlink == 0 {
		return appRecord{}, errors.New("Nix GC rootを確認できません")
	}
	target, err := os.Readlink(rootPath)
	if err != nil || target != storePath {
		return appRecord{}, errors.New("Nix GC rootが固定DMGと一致しません")
	}
	rootCommitted = true
	return appRecord{Name: d.Name, BundleName: d.BundleName, SourceURL: d.DMGURL, Version: d.Version, BundleVersion: d.BundleVersion, BundleID: d.BundleID, BundleBuild: d.BundleBuild, TeamID: d.SignatureTeamID, AdHoc: d.AdHocSignature, MinimumOS: d.MinimumOS, Architectures: append([]string(nil), d.Architectures...), DMGSHA256: d.DMGSHA256, DMGSHA512: d.DMGSHA512, SparklePublicKey: d.SparklePublicKey, SparkleEd25519: d.SparkleEd25519, DMGSize: d.DMGSize, StorePath: storePath, SourceKind: d.SourceKind}, nil
}
func checkAppDMGRedirect(req *http.Request, via []*http.Request) error {
	if len(via) != 1 || via[0].URL == nil || via[0].URL.String() != kagaminaHostDMGURL {
		return errors.New("このDMGのリダイレクトは許可されていません")
	}
	target := req.URL
	if target == nil || target.Scheme != "https" || target.Hostname() != githubReleaseAssetsHost || target.User != nil || target.Fragment != "" || target.Opaque != "" || (target.Port() != "" && target.Port() != "443") {
		return errors.New("GitHub release-assets以外へのリダイレクトは許可されていません")
	}
	if target.Host != githubReleaseAssetsHost && target.Host != githubReleaseAssetsHost+":443" {
		return errors.New("GitHub release-assets以外へのリダイレクトは許可されていません")
	}
	return nil
}

func downloadAppDMG(path string, d appDistribution) error {
	if err := appSourceURLValidator(d.DMGURL); err != nil {
		return errors.New("公式DMG URLが安全なHTTPS取得元ではありません")
	}
	req, err := http.NewRequest(http.MethodGet, d.DMGURL, nil)
	if err != nil {
		return err
	}
	resp, err := appSourceClientFactory().Do(req)
	if err != nil {
		// Client errors can include a signed redirect URL. Never print it.
		return errors.New("公式DMG配布元への要求に失敗しました")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("公式配布元がHTTP %sを返しました", resp.Status)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".dmg-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	h, h512 := sha256.New(), sha512.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h, h512), io.LimitReader(resp.Body, d.DMGSize+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != d.DMGSize || hex.EncodeToString(h.Sum(nil)) != d.DMGSHA256 {
		return errors.New("取得したDMGのサイズまたはSHA-256が一致しません")
	}
	if d.DMGSHA512 != "" && hex.EncodeToString(h512.Sum(nil)) != d.DMGSHA512 {
		return errors.New("取得したDMGの公表SHA-512と一致しません")
	}
	return os.Rename(tmp, path)
}

func runAppTool(name string, args ...string) (string, error) { return appToolRunner(name, args...) }

func materializeApp(rec appRecord, roots, dest string) (resultErr error) {
	return materializeAppAt(rec, roots, dest, filepath.Join(dest, rec.BundleName))
}

func materializeAppAt(rec appRecord, roots, dest, target string) (resultErr error) {
	if appOS != "darwin" || appArch != "arm64" {
		return errors.New("隔離属性を維持できるmacOS+cgo環境が必要です")
	}
	if !pathWithin(dest, target) || filepath.Base(target) != rec.BundleName {
		return errors.New("アプリ配置先が管理領域内の期待された.appではありません")
	}
	src := rec.StorePath
	if !filepath.IsAbs(src) {
		return errors.New("DMG store pathが不正です")
	}
	home := os.Getenv("HOME")
	if err := ensureDirectoryChain(home, dest, 0700); err != nil {
		return err
	}
	if err := verifyManagedDirectory(dest, false); err != nil {
		return err
	}
	mount, err := os.MkdirTemp("", "nixmug-app-mount-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(mount)
	if _, err := runAppTool("hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount, src); err != nil {
		return err
	}
	mounted := true
	defer func() {
		if mounted {
			if _, err := runAppTool("hdiutil", "detach", mount); err != nil && resultErr == nil {
				resultErr = fmt.Errorf("DMGをdetachできません: %w", err)
			}
		}
	}()
	entries, err := os.ReadDir(mount)
	if err != nil {
		return err
	}
	var appSource string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".app") {
			if appSource != "" {
				return errors.New("DMGに複数の.appがあり対象を一意に選べません")
			}
			appSource = filepath.Join(mount, entry.Name())
		}
	}
	if appSource == "" {
		return errors.New("DMG直下に.appがありません")
	}
	if filepath.Base(appSource) != rec.BundleName {
		return fmt.Errorf("配布.app名が定義と一致しません: expected=%s actual=%s", rec.BundleName, filepath.Base(appSource))
	}
	if err := verifyAppBundle(appSource, rec); err != nil {
		return err
	}
	if err := rejectEscapingSymlinks(appSource); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(dest, ".nixmug-app-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	tempApp := filepath.Join(staging, rec.BundleName)
	if _, err := runAppTool("ditto", appSource, tempApp); err != nil {
		return err
	}
	if err := appQuarantine(tempApp, rec.SourceURL); err != nil {
		return fmt.Errorf("quarantineを設定できないため配置しません: %w", err)
	}
	if rec.BundleCDHash != "" || rec.BundleDigest != "" {
		if err := verifyAppBundle(tempApp, rec); err != nil {
			return fmt.Errorf("公開前のコピー検証に失敗しました: %w", err)
		}
	}
	if _, err := runAppTool("hdiutil", "detach", mount); err != nil {
		return fmt.Errorf("DMGをdetachできないため配置しません: %w", err)
	}
	mounted = false
	if err := appAppPublisher(tempApp, target); err != nil {
		return fmt.Errorf("アプリを既存項目を置き換えずに公開できません: %w", err)
	}
	return nil
}
func rejectEscapingSymlinks(root string) error {
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return errors.New(".app自体が通常のディレクトリではありません")
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	return filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return nil
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("アプリ外を指すsymlinkを拒否します: %s", path)
		}
		return nil
	})
}

func verifyAppBundle(appPath string, rec appRecord) error {
	infoPath := filepath.Join(appPath, "Contents", "Info.plist")
	jsonText, err := runAppTool("plutil", "-convert", "json", "-o", "-", infoPath)
	if err != nil {
		return fmt.Errorf("Info.plistを確認できません: %w", err)
	}
	var info map[string]any
	if err := json.Unmarshal([]byte(jsonText), &info); err != nil {
		return fmt.Errorf("Info.plistのJSONが不正です: %w", err)
	}
	str := func(key string) string { value, _ := info[key].(string); return value }
	if str("CFBundlePackageType") != "APPL" || str("CFBundleIdentifier") != rec.BundleID || str("CFBundleShortVersionString") != rec.BundleVersion || str("CFBundleVersion") != rec.BundleBuild || str("LSMinimumSystemVersion") != rec.MinimumOS {
		return fmt.Errorf("bundle identity不一致: expected id=%s version=%s build=%s", rec.BundleID, rec.Version, rec.BundleBuild)
	}
	binaryName := str("CFBundleExecutable")
	if binaryName == "" {
		return errors.New("CFBundleExecutableを確認できません")
	}
	archs, err := runAppTool("lipo", "-archs", filepath.Join(appPath, "Contents", "MacOS", binaryName))
	if err != nil {
		return fmt.Errorf("アーキテクチャを確認できません: %w", err)
	}
	actualArchs := strings.Fields(archs)
	expectedArchs := append([]string(nil), rec.Architectures...)
	if hasDuplicates(actualArchs) || hasDuplicates(expectedArchs) {
		return errors.New("アーキテクチャ表示が重複しているため拒否します")
	}
	sort.Strings(actualArchs)
	sort.Strings(expectedArchs)
	if strings.Join(actualArchs, " ") != strings.Join(expectedArchs, " ") {
		return fmt.Errorf("アーキテクチャ不一致: expected=%v actual=%v", expectedArchs, actualArchs)
	}
	if !contains(actualArchs, appArch) {
		return fmt.Errorf("必要なアーキテクチャ %s がありません", appArch)
	}
	if _, err := runAppTool("codesign", "--verify", "--deep", "--strict", appPath); err != nil {
		return fmt.Errorf("コード署名を検証できません: %w", err)
	}
	identity, err := runAppTool("codesign", "-dv", "--verbose=4", appPath)
	if err != nil {
		return fmt.Errorf("署名情報を読み取れません: %w", err)
	}
	fields, err := parseCodeSignatureFields(identity)
	if err != nil {
		return err
	}
	if fields["Identifier"] != rec.BundleID {
		return errors.New("codesign bundle identifierが定義と一致しません")
	}
	if rec.TeamID != "" {
		if rec.AdHoc {
			return errors.New("署名定義にTeam IDとad-hocの両方があります")
		}
		if fields["TeamIdentifier"] != rec.TeamID || fields["Signature"] == "adhoc" {
			return errors.New("署名Team IDが定義と一致しません")
		}
		requirement := fmt.Sprintf(`anchor apple generic and identifier %q and certificate leaf[subject.OU] = %q and certificate leaf[field.1.2.840.113635.100.6.1.13] exists`, rec.BundleID, rec.TeamID)
		// Scope the Developer ID requirement to the outer app; deep verification
		// above validates nested code without imposing this same signer identity.
		if _, err := runAppTool("codesign", "--verify", "--strict", "-R="+requirement, appPath); err != nil {
			return fmt.Errorf("Developer ID署名要件を満たしません: %w", err)
		}
	} else if rec.AdHoc {
		if fields["Signature"] != "adhoc" || fields["TeamIdentifier"] != "not set" {
			return errors.New("定義はad-hoc署名ですが実物が一致しません")
		}
	} else {
		return errors.New("署名定義にTeam IDもad-hoc指定もありません")
	}
	if rec.BundleCDHash != "" {
		actual, err := bundleCDHash(appPath)
		if err != nil {
			return fmt.Errorf("CDHashを確認できません: %w", err)
		}
		if !strings.EqualFold(actual, rec.BundleCDHash) {
			return errors.New("署名済みbundleのCDHashがNix記録と一致しません")
		}
	}
	if rec.BundleDigest != "" {
		actual, err := appBundleDigest(appPath)
		if err != nil || actual != rec.BundleDigest {
			return errors.New("bundle内容digestがNix記録と一致しません")
		}
	}
	if rec.SparklePublicKey != "" {
		requireSignedFeed, _ := info["SURequireSignedFeed"].(bool)
		if str("SUPublicEDKey") != rec.SparklePublicKey || (rec.SparkleRequireSignedFeed == nil && !requireSignedFeed) || (rec.SparkleRequireSignedFeed != nil && requireSignedFeed != *rec.SparkleRequireSignedFeed) {
			return errors.New("アプリ内Sparkle公開鍵または署名済み更新フィードが定義と一致しません")
		}
	}
	return nil
}

func verifiedInstalledCDHash(rec appRecord) (string, error) {
	if err := verifyAppBundle(rec.InstalledPath, rec); err != nil {
		return "", err
	}
	return bundleCDHash(rec.InstalledPath)
}

func parseCodeSignatureFields(output string) (map[string]string, error) {
	wanted := map[string]bool{"Identifier": true, "TeamIdentifier": true, "Signature": true}
	values := make(map[string]string, len(wanted))
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		key, value, ok := strings.Cut(line, "=")
		if !ok || !wanted[key] {
			continue
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("codesign出力の%sが重複しているため拒否します", key)
		}
		values[key] = value
	}
	for _, key := range []string{"Identifier", "TeamIdentifier"} {
		if values[key] == "" {
			return nil, fmt.Errorf("codesign出力に一意な%sがありません", key)
		}
	}
	return values, nil
}

func parseCodeSignatureSubject(output string) string {
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if subject, ok := strings.CutPrefix(line, "Authority="); ok && strings.TrimSpace(subject) != "" {
			return strings.TrimSpace(subject)
		}
	}
	return ""
}

func hasDuplicates(values []string) bool {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			return true
		}
		seen[value] = true
	}
	return false
}

func validateAppRecord(rec appRecord, roots, dest string) error {
	validSource := strings.HasPrefix(rec.SourceURL, "https://") && rec.SourceKind != "direct-local"
	if rec.SourceKind == "direct-local" {
		validSource = validateLocalDMGOrigin(rec.SourceURL) == nil
	} else if rec.SourceKind == "direct-https" || rec.SourceKind == "sparkle-update" || rec.SourceKind == "electron-update" {
		validSource = appSourceURLValidator(rec.SourceURL) == nil
	}
	if !validAppName(rec.Name) || rec.BundleName == "" || filepath.Base(rec.BundleName) != rec.BundleName || !strings.HasSuffix(rec.BundleName, ".app") || rec.Version == "" || rec.BundleVersion == "" || rec.BundleID == "" || !sha256Hex.MatchString(rec.DMGSHA256) || rec.DMGSize <= 0 || !validSource {
		return errors.New("記録の必須値が不正です")
	}
	if !filepath.IsAbs(rec.StorePath) || !strings.HasPrefix(filepath.Clean(rec.StorePath), "/nix/store/") {
		return errors.New("固定DMGのstore pathが不正です")
	}
	want := filepath.Join(dest, rec.BundleName)
	switch rec.Placement {
	case "", "managed":
		if filepath.Clean(rec.InstalledPath) != want {
			return errors.New("配置先が管理領域外です")
		}
	case "external":
		if !filepath.IsAbs(rec.InstalledPath) || filepath.Clean(rec.InstalledPath) != rec.InstalledPath || filepath.Base(rec.InstalledPath) != rec.BundleName || filepath.Clean(rec.InstalledPath) == filepath.Clean(want) {
			return errors.New("外部配置先が不正です")
		}
	default:
		return errors.New("アプリ配置方式が不正です")
	}
	return nil
}

func ensureAppPinned(dir, roots string, rec appRecord) (appRecord, error) {
	root := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	link, err := os.Readlink(root)
	if err == nil && link == rec.StorePath {
		if _, statErr := os.Stat(rec.StorePath); statErr == nil {
			return rec, nil
		}
		if rec.SourceKind == "direct-local" {
			return appRecord{}, errors.New("ローカルDMGのNix store入力がありません。既存GC rootを維持しました")
		}
		if removeErr := os.Remove(root); removeErr != nil {
			return appRecord{}, removeErr
		}
	}
	if err == nil && link != rec.StorePath {
		return appRecord{}, errors.New("GC rootが管理記録と異なります")
	}
	if !errors.Is(err, os.ErrNotExist) && err != nil {
		return appRecord{}, fmt.Errorf("GC rootを確認できません: %w", err)
	}
	d := appDistributionFromRecord(rec)
	if _, statErr := os.Stat(rec.StorePath); statErr == nil {
		if err := verifyDMGIdentity(rec.StorePath, d); err != nil {
			return appRecord{}, fmt.Errorf("既存のNix固定入力を照合できません: %w", err)
		}
		if err := addExistingAppRoot(roots, root, rec.StorePath); err != nil {
			return appRecord{}, err
		}
		return rec, nil
	}
	if rec.SourceKind == "direct-local" {
		return appRecord{}, errors.New("ローカルDMGのNix store入力がありません。元のDMGから明示的に再登録してください")
	}
	pinned, err := fetchAndPinApp(dir, roots, d)
	if err != nil {
		return appRecord{}, err
	}
	pinned.InstalledPath = rec.InstalledPath
	pinned.SourceKind, pinned.SourceCatalog, pinned.SourceToken, pinned.SourceMetadataSHA256 = rec.SourceKind, rec.SourceCatalog, rec.SourceToken, rec.SourceMetadataSHA256
	pinned.SignatureSubject = rec.SignatureSubject
	pinned.BundleCDHash, pinned.BundleDigest = rec.BundleCDHash, rec.BundleDigest
	pinned.Previous, pinned.extraFields = rec.Previous, rec.extraFields
	return pinned, nil
}

func appDistributionFromRecord(rec appRecord) appDistribution {
	return appDistribution{Name: rec.Name, BundleName: rec.BundleName, Version: rec.Version, DMGURL: rec.SourceURL, DMGSize: rec.DMGSize, DMGSHA256: rec.DMGSHA256, DMGSHA512: rec.DMGSHA512, SparklePublicKey: rec.SparklePublicKey, SparkleEd25519: rec.SparkleEd25519, BundleID: rec.BundleID, BundleVersion: rec.BundleVersion, BundleBuild: rec.BundleBuild, Architectures: append([]string(nil), rec.Architectures...), MinimumOS: rec.MinimumOS, SignatureTeamID: rec.TeamID, AdHocSignature: rec.AdHoc, SourceKind: rec.SourceKind}
}

func addExistingAppRoot(roots, root, storePath string) error {
	if err := ensureDirectoryChain(os.Getenv("HOME"), roots, 0700); err != nil {
		return err
	}
	if err := verifyManagedDirectory(roots, true); err != nil {
		return err
	}
	if _, err := os.Lstat(root); err == nil {
		return errors.New("既存GC rootを上書きしません")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := runAppTool("nix-store", "--add-root", root, "--indirect", "--realise", storePath); err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return errors.New("既存Nix store pathからGC rootを再構成できません")
	}
	target, err := os.Readlink(root)
	if err != nil || target != storePath {
		return errors.New("再構成GC rootが記録済みstore pathと一致しません")
	}
	return nil
}

func removeOwnedAppRoot(roots string, rec appRecord) {
	path := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	if target, err := os.Readlink(path); err == nil && target == rec.StorePath {
		_ = os.Remove(path)
	}
}

func rollbackUnverifiedAppInstall(statePath, roots string, rec appRecord, writeState func(string, appState) error) error {
	state, err := readAppState(statePath)
	if err != nil {
		return fmt.Errorf("管理記録を再読込できません: %w", err)
	}
	current, exists := state.Apps[rec.Name]
	currentJSON, currentErr := json.Marshal(current)
	expectedJSON, expectedErr := json.Marshal(rec)
	if !exists || currentErr != nil || expectedErr != nil || !bytes.Equal(currentJSON, expectedJSON) {
		return errors.New("公開後に管理記録が変化したか一致しません。記録を上書きしません")
	}
	delete(state.Apps, rec.Name)
	if err := writeState(statePath, state); err != nil {
		return fmt.Errorf("未確認の新規記録を巻き戻せません: %w", err)
	}
	if err := removeOwnedAppRootChecked(roots, rec); err != nil {
		return fmt.Errorf("管理記録は巻き戻しましたが専用Nix rootを確認できません: %w", err)
	}
	return nil
}

func removeOwnedAppRootChecked(roots string, rec appRecord) error {
	path := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return errors.New("Nix rootが通常のsymlinkではありません")
	}
	target, err := os.Readlink(path)
	if err != nil {
		return err
	}
	if target != rec.StorePath {
		return errors.New("Nix rootが今回の固定入力と一致しないため保持しました")
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return errors.New("専用Nix rootの削除を確認できません")
	}
	return nil
}

func reportUnverifiedPublishedApp(rec appRecord) {
	status := "現在の配置bundleを記録版と照合できません"
	if digest, err := appBundleDigest(rec.InstalledPath); err == nil && digest == rec.BundleDigest {
		status = "配置bundleの内容はDMG内の検証済み内容と一致します"
	}
	fmt.Fprintf(os.Stderr, "配置後の再検証に失敗しました。公開先は削除・移動せず保全しました: %s（%s）。Finderで現物を確認し、必要なら codesign --verify --deep --strict %s を手動実行してください\n", rec.InstalledPath, status, shellQuote(rec.InstalledPath))
}
