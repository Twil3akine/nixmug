package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const maxCaskDMGBytes = int64(2 << 30)

var appCaskIndexFetcher = fetchSignedCaskIndex
var appCaskSystemVersion = currentMacOSVersion
var appCaskParser = parseCaskCandidate
var appCaskDownloader = downloadCaskDMG
var appCaskInspector = inspectCaskDMG
var appCaskConfirmer = confirmCaskInstall
var appCaskPinner = pinVerifiedAppDMG
var appCaskPostInstallVerifier = verifiedInstalledCDHash
var developerIDTeamPattern = regexp.MustCompile(`^[A-Z0-9]{10}$`)

func validAppName(name string) bool {
	return validName(name) || caskTokenPattern.MatchString(name)
}

func currentMacOSVersion() (string, error) {
	output, err := exec.Command("/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return "", errors.New("macOS versionを確認できません")
	}
	version := strings.TrimSpace(string(output))
	if _, ok := parseVersionStrict(version); !ok {
		return "", errors.New("macOS versionの形式が不正です")
	}
	return version, nil
}

func confirmCaskInstall(candidate caskCandidate, rec appRecord) bool {
	fmt.Printf("Homebrew Cask token: %s\nCask版: %s\n取得元: %s\nDMG SHA-256: %s (%d bytes)\n.app: %s\nbundle ID: %s\nbundle version/build: %s / %s\n最低macOS: %s\narchitecture: %s\nDeveloper ID Team: %s\n配置先: %s\n", candidate.Token, candidate.Version, candidate.URL, rec.DMGSHA256, rec.DMGSize, rec.BundleName, rec.BundleID, rec.BundleVersion, rec.BundleBuild, rec.MinimumOS, strings.Join(rec.Architectures, ", "), rec.TeamID, rec.InstalledPath)
	fmt.Print("検証済みのこの.appをNixMugの管理先へ新規配置する場合は yes と入力してください: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == "yes"
}

func downloadCaskDMG(candidate caskCandidate) (string, int64, error) {
	if err := appSourceURLValidator(candidate.URL); err != nil {
		return "", 0, errors.New("Homebrew Cask URLが安全なHTTPS URLではありません")
	}
	client := appSourceClientFactory()
	req, err := http.NewRequest(http.MethodGet, candidate.URL, nil)
	if err != nil {
		return "", 0, errors.New("Homebrew Cask DMG要求を作成できません")
	}
	resp, err := client.Do(req)
	if err != nil {
		// Client errors can include a redirect URL with a temporary signed query.
		return "", 0, errors.New("Homebrew Cask DMGを取得できません")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("Homebrew Cask DMGがHTTP %sを返しました", resp.Status)
	}
	f, err := os.CreateTemp("", "nixmug-cask-*.dmg")
	if err != nil {
		return "", 0, errors.New("一時DMGを作成できません")
	}
	path := f.Name()
	cleanup := func() { _ = f.Close(); _ = os.Remove(path) }
	if err := f.Chmod(0600); err != nil {
		cleanup()
		return "", 0, errors.New("一時DMGを保護できません")
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxCaskDMGBytes+1))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || n <= 0 || n > maxCaskDMGBytes {
		_ = os.Remove(path)
		return "", 0, errors.New("Homebrew Cask DMGのサイズを安全に確認できません")
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(candidate.SHA256) {
		_ = os.Remove(path)
		return "", 0, errors.New("Homebrew Cask DMGのSHA-256が署名済みカタログと一致しません")
	}
	return path, n, nil
}

func inspectCaskDMG(path string, candidate caskCandidate, dmgSHA256 string, dmgSize int64) (appRecord, error) {
	var result appRecord
	mount, err := os.MkdirTemp("", "nixmug-cask-mount-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(mount)
	if _, err := runAppTool("hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount, path); err != nil {
		return result, errors.New("Homebrew Cask DMGを読み取り専用で展開できません")
	}
	mounted := true
	defer func() {
		if mounted {
			_, _ = runAppTool("hdiutil", "detach", mount)
		}
	}()
	entries, err := os.ReadDir(mount)
	if err != nil {
		return result, err
	}
	var appPath string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".app") {
			if appPath != "" {
				return result, errors.New("DMGに複数の.appがあるため拒否しました")
			}
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				return result, errors.New("DMG内の.appが通常のディレクトリではありません")
			}
			appPath = filepath.Join(mount, entry.Name())
		}
	}
	if appPath == "" || (candidate.BundleName != "" && filepath.Base(appPath) != candidate.BundleName) {
		return result, errors.New("DMG内の単一.app名がsigned Cask metadataと一致しません")
	}
	if err := rejectEscapingSymlinks(appPath); err != nil {
		return result, errors.New("bundle内にDMG外へ出るsymlinkがあります")
	}
	identity, err := diskBundleIdentity(appPath)
	if err != nil {
		return result, fmt.Errorf("bundle metadataを検証できません: %w", err)
	}
	if candidate.BundleVersion != "" && identity.Build != candidate.BundleVersion {
		return result, errors.New("bundle buildがCask metadataと一致しません")
	}
	if candidate.BundleShortVersion != "" && identity.Version != candidate.BundleShortVersion {
		return result, errors.New("bundle versionがCask metadataと一致しません")
	}
	minimum, ok := parseVersionStrict(identity.MinimumOS)
	if !ok {
		return result, errors.New("bundleのminimum OSが不正です")
	}
	currentVersion, err := appCaskSystemVersion()
	if err != nil {
		return result, err
	}
	current, ok := parseVersionStrict(currentVersion)
	if !ok || !versionAtLeast(current, minimum) {
		return result, errors.New("現在のmacOSがbundleのminimum OSを満たしません")
	}
	if !reverseDNS.MatchString(identity.ID) {
		return result, errors.New("bundle IDが安全なreverse-DNS形式ではありません")
	}
	identityOutput, err := runAppTool("codesign", "-dv", "--verbose=4", appPath)
	if err != nil {
		return result, errors.New("codesign identityを取得できません")
	}
	fields, err := parseCodeSignatureFields(identityOutput)
	if err != nil || !developerIDTeamPattern.MatchString(fields["TeamIdentifier"]) || fields["Signature"] == "adhoc" {
		return result, errors.New("Apple Developer ID Team signatureがありません")
	}
	binary := filepath.Join(appPath, "Contents", "MacOS", bundleExecutable(appPath))
	archOutput, err := runAppTool("lipo", "-archs", binary)
	if err != nil {
		return result, errors.New("bundle architectureを取得できません")
	}
	archs := strings.Fields(archOutput)
	if hasDuplicates(archs) || !contains(archs, "arm64") {
		return result, errors.New("bundleが一意なarm64 architectureを含みません")
	}
	name := candidate.Token
	if name == "" {
		name = directAppManagedName(identity.ID)
	}
	version := candidate.Version
	if version == "" {
		version = identity.Version
	}
	result = appRecord{Name: name, BundleName: filepath.Base(appPath), SourceURL: candidate.URL, Version: version, BundleVersion: identity.Version, BundleID: identity.ID, BundleBuild: identity.Build, TeamID: fields["TeamIdentifier"], SignatureSubject: parseCodeSignatureSubject(identityOutput), MinimumOS: identity.MinimumOS, Architectures: archs, DMGSHA256: dmgSHA256, DMGSize: dmgSize}
	if err := verifyAppBundle(appPath, result); err != nil {
		return appRecord{}, fmt.Errorf("Developer ID bundle検証に失敗しました: %w", err)
	}
	result.BundleCDHash, err = bundleCDHash(appPath)
	if err != nil {
		return appRecord{}, err
	}
	result.BundleDigest, err = appBundleDigest(appPath)
	if err != nil {
		return appRecord{}, err
	}
	if _, err := runAppTool("hdiutil", "detach", mount); err != nil {
		return appRecord{}, errors.New("検証後にDMGを安全にdetachできません")
	}
	mounted = false
	return result, nil
}

func bundleExecutable(path string) string {
	output, err := runAppTool("plutil", "-extract", "CFBundleExecutable", "raw", "-o", "-", filepath.Join(path, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(output)
}

func installCaskApp(token string) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "Homebrew Cask app管理はApple Silicon macOSでのみ利用できます")
		return 1
	}
	index, err := appCaskIndexFetcher()
	if err != nil {
		printError("署名済みHomebrew Caskカタログを確認できません", err)
		return 1
	}
	raw, ok := index[token]
	if !ok {
		fmt.Fprintf(os.Stderr, "%s: 署名済みHomebrew Caskカタログにtokenがありません\n", token)
		return 1
	}
	macOS, err := appCaskSystemVersion()
	if err != nil {
		printError("macOS versionを確認できません", err)
		return 1
	}
	candidate, err := appCaskParser(raw, token, macOS)
	if err != nil {
		printError("安全な単一.app Caskを選べません", err)
		return 1
	}
	if err := appSourceURLValidator(candidate.URL); err != nil {
		fmt.Fprintln(os.Stderr, "Cask DMG URLが安全なHTTPS取得元ではありません。取得しません")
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
	statePath := filepath.Join(dir, "apps.json")
	state, err := readAppState(statePath)
	if err != nil {
		printError("アプリ管理記録を確認できません", err)
		return 1
	}
	if _, ok := state.Apps[token]; ok {
		fmt.Fprintf(os.Stderr, "%s: 既に管理記録があります。上書きせず、`mug app sync %s` を確認してください\n", token, token)
		return 1
	}
	path, size, err := appCaskDownloader(candidate)
	if err != nil {
		printError("署名済みCask DMGの取得に失敗しました", err)
		return 1
	}
	defer os.Remove(path)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != size || size <= 0 || size > maxCaskDMGBytes {
		fmt.Fprintln(os.Stderr, "取得DMGの通常ファイル・サイズ検証に失敗しました")
		return 1
	}
	actualHash, _, err := hashFileSHA256SHA512(path)
	if err != nil || actualHash != strings.ToLower(candidate.SHA256) {
		fmt.Fprintln(os.Stderr, "取得DMGの完全SHA-256が署名済みCask metadataと一致しません")
		return 1
	}
	rec, err := appCaskInspector(path, candidate, actualHash, size)
	if err != nil {
		printError("単一.appまたはDeveloper ID bundleを検証できません", err)
		return 1
	}
	rec.InstalledPath = filepath.Join(dest, rec.BundleName)
	for existingName, existing := range state.Apps {
		if existing.BundleID == rec.BundleID || existing.BundleName == rec.BundleName || filepath.Clean(existing.InstalledPath) == filepath.Clean(rec.InstalledPath) {
			fmt.Fprintf(os.Stderr, "%s: 管理中の%sとbundle ID/nameまたは配置先が重複します。既存記録を維持します\n", token, existingName)
			return 1
		}
	}
	if _, err := os.Lstat(rec.InstalledPath); err == nil {
		fmt.Fprintln(os.Stderr, "管理先に既存項目があるため上書きしません")
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		printError("管理先を確認できません", err)
		return 1
	}
	running, err := appRunningCode(rec.BundleID)
	if err != nil || running.Found {
		if err != nil {
			printError("同じbundle IDの起動状態を確認できないため中止しました", err)
		} else {
			fmt.Fprintf(os.Stderr, "同じbundle IDのアプリが起動中です (PID %d)。終了後に再試行してください\n", running.PID)
		}
		return 1
	}
	metadataHash := sha256.Sum256(raw)
	rec.SourceKind = "homebrew-cask"
	rec.SourceCatalog = "homebrew/cask"
	rec.SourceToken = token
	rec.SourceMetadataSHA256 = hex.EncodeToString(metadataHash[:])
	if !appCaskConfirmer(candidate, rec) {
		fmt.Fprintln(os.Stderr, "確認されなかったため、アプリ管理記録・Nix root・配置先は変更していません")
		return 1
	}
	cachePath := filepath.Join(dir, "downloads", rec.DMGSHA256+".dmg")
	_, cacheStatErr := os.Lstat(cachePath)
	cacheExisted := cacheStatErr == nil
	if err := cacheVerifiedCandidate(dir, path, rec.DMGSHA256); err != nil {
		printError("検証済みDMG cacheを作成できません", err)
		return 1
	}
	cleanupCache := func() {
		if cacheExisted {
			return
		}
		if info, err := os.Lstat(cachePath); err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			if hash, _, err := hashFileSHA256SHA512(cachePath); err == nil && hash == rec.DMGSHA256 {
				_ = os.Remove(cachePath)
			}
		}
	}
	distribution := appDistribution{Name: rec.Name, BundleName: rec.BundleName, Version: rec.Version, DMGURL: rec.SourceURL, DMGSize: rec.DMGSize, DMGSHA256: rec.DMGSHA256, BundleID: rec.BundleID, BundleVersion: rec.BundleVersion, BundleBuild: rec.BundleBuild, Architectures: rec.Architectures, MinimumOS: rec.MinimumOS, SignatureTeamID: rec.TeamID}
	pinned, err := appCaskPinner(dir, roots, distribution, cachePath)
	if err != nil {
		cleanupCache()
		printError("Cask DMGをNix固定できません", err)
		return 1
	}
	pinned.InstalledPath = rec.InstalledPath
	pinned.SourceKind, pinned.SourceCatalog, pinned.SourceToken, pinned.SourceMetadataSHA256 = rec.SourceKind, rec.SourceCatalog, rec.SourceToken, rec.SourceMetadataSHA256
	pinned.BundleCDHash, pinned.BundleDigest = rec.BundleCDHash, rec.BundleDigest
	state.Apps[token] = pinned
	if err := writeAppState(statePath, state); err != nil {
		removeOwnedAppRoot(roots, pinned)
		cleanupCache()
		printError("Cask管理記録を保存できません", err)
		return 1
	}
	if err := materializeApp(pinned, roots, dest); err != nil {
		delete(state.Apps, token)
		if rollbackErr := writeAppState(statePath, state); rollbackErr != nil {
			fmt.Fprintf(os.Stderr, "%s: 配置に失敗し、管理記録の巻き戻しも失敗しました。Nix rootと記録を手動確認してください: %v\n", token, rollbackErr)
			return 1
		}
		removeOwnedAppRoot(roots, pinned)
		cleanupCache()
		printError("アプリを公開できませんでした。記録・Nix rootを巻き戻しました", err)
		return 1
	}
	if _, err := appCaskPostInstallVerifier(pinned); err != nil {
		rollbackErr := rollbackUnverifiedAppInstall(statePath, roots, pinned, writeAppState)
		if rollbackErr == nil {
			printError("配置後のbundle再検証に失敗しました。未確認の管理記録と専用Nix rootを巻き戻しました", err)
		} else {
			printError("配置後のbundle再検証に失敗し、管理記録またはNix rootの巻き戻しを確認できません", rollbackErr)
		}
		reportUnverifiedPublishedApp(pinned)
		fmt.Fprintf(os.Stderr, "検証用DMG cacheは変更せず保全しました: %s\n", cachePath)
		return 1
	}
	fmt.Printf("%s %s (%s build %s) を検証し、%s に配置しました\n", token, pinned.Version, pinned.BundleVersion, pinned.BundleBuild, pinned.InstalledPath)
	return 0
}

func appSourceSummary(rec appRecord) string {
	if rec.SourceKind == "catalog" {
		return fmt.Sprintf("組込み公式配布定義 (%s; DMG SHA-256 %s)", rec.Name, rec.DMGSHA256)
	}
	if rec.SourceKind == "homebrew-cask" && rec.SourceCatalog == "homebrew/cask" && rec.SourceToken != "" {
		return fmt.Sprintf("Homebrew Cask %s (metadata SHA-256 %s; DMG SHA-256 %s)", rec.SourceToken, rec.SourceMetadataSHA256, rec.DMGSHA256)
	}
	if rec.SourceKind == "direct-local" || rec.SourceKind == "direct-https" {
		return fmt.Sprintf("直接指定DMG (%s; DMG SHA-256 %s)", rec.SourceKind, rec.DMGSHA256)
	}
	return ""
}
