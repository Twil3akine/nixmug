package cli

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"nixmug/internal/userdir"
	"nixmug/internal/versions"
)

// candidateMetadata describes only facts that can be tied to the executable
// selected from PATH. Empty package/version fields mean that fact is unknown.
type candidateMetadata struct {
	Owner    string
	Package  string
	Version  string
	Evidence string
}

const (
	ownerMugApp      = "NixMug app"
	ownerUnknown     = "unknown"
	ownerNixMug      = "NixMug"
	ownerNixProfile  = "Nix profile"
	ownerNixDarwin   = "nix-darwin"
	ownerHomeManager = "Home Manager"
	ownerHomebrew    = "Homebrew"
	ownerNPM         = "npm"
	maxPackageJSON   = 1 << 20
)

var (
	darwinSystemProfile = "/run/current-system/sw"
	npmUnscopedName     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	npmScopedName       = regexp.MustCompile(`^@[a-z0-9][a-z0-9._-]*/[a-z0-9][a-z0-9._-]*$`)

	nixStoreHash   = regexp.MustCompile(`^[0123456789abcdfghijklmnpqrsvwxyz]{32}$`)
	nixPackageName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+._-]*$`)
)

// inspectPathCandidate makes a read-only, evidence-based attribution. It never
// executes the candidate or any package manager.
func inspectPathCandidate(paths userPaths, state lockState, candidate pathCandidate) candidateMetadata {
	unknown := candidateMetadata{Owner: ownerUnknown, Evidence: "Could not identify the source"}
	if candidate.state != pathCandidateExecutable || candidate.path == "" || candidate.resolvedPath == "" {
		return unknown
	}
	command := filepath.Base(candidate.path)
	if metadata, ok := nixMugMetadata(paths, state, command, candidate); ok {
		return metadata
	}
	if metadata, ok := localCommandMetadata(paths, candidate); ok {
		return metadata
	}
	if metadata, ok := homebrewMetadata(candidate.resolvedPath); ok {
		return metadata
	}
	if metadata, ok := npmMetadata(command, candidate); ok {
		return metadata
	}
	if metadata, ok := nixProfileMetadata(paths, candidate); ok {
		return metadata
	}
	return unknown
}

// Follow an explicit forwarding link, never infer ownership from a shared
// store output. A Nix profile can expose the same executable independently.
func forwardsToCommand(path, public string) bool {
	target, err := os.Readlink(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return filepath.Clean(target) == public
}

func nixMugMetadata(paths userPaths, state lockState, command string, candidate pathCandidate) (candidateMetadata, bool) {
	public := filepath.Join(paths.BinDir, command)
	if paths.BinDir == "" || (filepath.Clean(candidate.path) != public && !forwardsToCommand(candidate.path, public)) {
		return candidateMetadata{}, false
	}
	var found candidateMetadata
	matched := false
	for name, record := range state.Packages {
		if !slices.Contains(record.Commands, command) || record.Root == "" || filepath.Base(record.Root) != record.Root {
			continue
		}
		root := packageRootForRecord(paths, record)
		link, err := os.Readlink(root)
		if err != nil || link != record.Output {
			continue
		}
		resolved, err := filepath.EvalSymlinks(commandTarget(paths, name, record, command))
		if err != nil || filepath.Clean(resolved) != filepath.Clean(candidate.resolvedPath) {
			continue
		}
		if matched {
			return candidateMetadata{}, false
		}
		metadata := candidateMetadata{Owner: ownerNixMug, Package: name, Evidence: "The NixMug record and public link point to the same executable"}
		metadata.Version = record.displayVersion()
		if metadata.Version == "" {
			metadata.Version = nixOutputVersion(name, resolved)
		}
		found, matched = metadata, true
	}
	return found, matched
}

func nixOutputVersion(name, executable string) string {
	// NixMug has already proven the exact output through its lock and GC root;
	// retain its existing output-name check independently of external profiles.
	for dir := filepath.Dir(executable); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) != "bin" {
			continue
		}
		outputName := trimNixOutputSuffix(filepath.Base(filepath.Dir(dir)))
		prefix := "-" + name + "-"
		if index := strings.LastIndex(outputName, prefix); index >= 0 {
			version := outputName[index+len(prefix):]
			if knownNixVersion(version) {
				return version
			}
		}
	}
	return ""
}

type nixStoreItem struct {
	Root    string
	Name    string
	Package string
	Version string
}

// nixStoreName accepts only canonical Nix store item basenames: a 32-character
// Nix base32 hash, a dash, and the item name.
func nixStoreName(root string) (string, bool) {
	if filepath.Base(filepath.Dir(root)) != "store" || filepath.Base(filepath.Dir(filepath.Dir(root))) != "nix" {
		return "", false
	}
	base := filepath.Base(root)
	if len(base) < 34 || base[32] != '-' || !nixStoreHash.MatchString(base[:32]) {
		return "", false
	}
	return base[33:], true
}

func nixStoreExecutable(executable string) (nixStoreItem, bool) {
	if filepath.Base(filepath.Dir(executable)) != "bin" {
		return nixStoreItem{}, false
	}
	root := filepath.Dir(filepath.Dir(executable))
	name, ok := nixStoreName(root)
	if !ok {
		return nixStoreItem{}, false
	}
	packageName, version, ok := splitNixPackageVersion(name)
	if !ok {
		return nixStoreItem{}, false
	}
	return nixStoreItem{Root: root, Name: name, Package: packageName, Version: version}, true
}

func splitNixPackageVersion(name string) (string, string, bool) {
	name = trimNixOutputSuffix(name)
	var packageName, version string
	matches := 0
	for i := 1; i < len(name); i++ {
		if name[i] != '-' {
			continue
		}
		candidatePackage, candidateVersion := name[:i], name[i+1:]
		if !nixPackageName.MatchString(candidatePackage) || !knownNixVersion(candidateVersion) {
			continue
		}
		packageName, version = candidatePackage, candidateVersion
		matches++
	}
	return packageName, version, matches == 1
}

func knownNixVersion(version string) bool {
	return knownVersion(version) != ""
}

// Homebrew appends _N when a formula is rebuilt without an upstream release.
func splitFormulaVersion(version string) (string, string) {
	if i := strings.LastIndexByte(version, '_'); i > 0 && versions.IsNumeric(version[i+1:]) {
		return version[:i], version[i+1:]
	}
	return version, "0"
}

func homebrewMetadata(executable string) (candidateMetadata, bool) {
	parts := splitPath(executable)
	for i := 0; i+4 < len(parts); i++ {
		if parts[i] != "Cellar" || parts[i+1] == "" || parts[i+3] != "bin" {
			continue
		}
		version := parts[i+2]
		base, _ := splitFormulaVersion(version)
		if knownVersion(base) == "" {
			for _, part := range strings.Split(base, ".") {
				if !versions.IsNumeric(part) {
					version = ""
					break
				}
			}
		}
		return candidateMetadata{
			Owner: ownerHomebrew, Package: parts[i+1], Version: version,
			Evidence: "Executable is inside the Homebrew Cellar formula/version/bin directory",
		}, true
	}
	return candidateMetadata{}, false
}

func splitPath(path string) []string {
	clean := filepath.Clean(path)
	parts := strings.Split(clean, string(filepath.Separator))
	if len(parts) > 0 && parts[0] == "" {
		return parts[1:]
	}
	return parts
}

func npmMetadata(command string, candidate pathCandidate) (candidateMetadata, bool) {
	if command == "" || filepath.Base(command) != command {
		return candidateMetadata{}, false
	}
	binDir := filepath.Dir(candidate.path)
	if filepath.Base(binDir) != "bin" || !filepath.IsAbs(binDir) {
		return candidateMetadata{}, false
	}
	prefix := filepath.Dir(binDir)
	resolved, err := filepath.Abs(candidate.resolvedPath)
	if err != nil {
		return candidateMetadata{}, false
	}
	for _, modules := range []string{filepath.Join(prefix, "lib", "node_modules"), filepath.Join(prefix, "node_modules")} {
		resolvedModules, err := filepath.EvalSymlinks(modules)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(resolvedModules, resolved)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		parts := strings.Split(rel, string(filepath.Separator))
		packageParts := 1
		if strings.HasPrefix(parts[0], "@") {
			packageParts = 2
		}
		if len(parts) <= packageParts || (packageParts == 2 && len(parts[0]) == 1) {
			continue
		}
		packageName := strings.Join(parts[:packageParts], "/")
		if !validNPMName(packageName) {
			continue
		}
		packageRoot := filepath.Join(resolvedModules, filepath.Join(parts[:packageParts]...))
		if filepath.Clean(filepath.Join(packageRoot, filepath.Join(parts[packageParts:]...))) != filepath.Clean(resolved) {
			continue
		}
		metadata, ok := inspectNPMManifest(packageRoot, packageName, command, resolved)
		if ok {
			return metadata, true
		}
	}
	return candidateMetadata{}, false
}

func inspectNPMManifest(root, expectedName, command, executable string) (candidateMetadata, bool) {
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return candidateMetadata{}, false
	}
	manifest := filepath.Join(root, "package.json")
	info, err = os.Lstat(manifest)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxPackageJSON {
		return candidateMetadata{}, false
	}
	file, err := os.OpenFile(manifest, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return candidateMetadata{}, false
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() {
		return candidateMetadata{}, false
	}
	data, err := io.ReadAll(io.LimitReader(file, maxPackageJSON+1))
	if err != nil || len(data) > maxPackageJSON {
		return candidateMetadata{}, false
	}
	var pkg struct {
		Name    string          `json:"name"`
		Version string          `json:"version"`
		Bin     json.RawMessage `json:"bin"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	if decoder.Decode(&pkg) != nil || pkg.Name != expectedName || !validNPMName(pkg.Name) {
		return candidateMetadata{}, false
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return candidateMetadata{}, false
	}
	var target string
	if err := json.Unmarshal(pkg.Bin, &target); err == nil {
		leaf := pkg.Name[strings.LastIndex(pkg.Name, "/")+1:]
		if command != leaf {
			return candidateMetadata{}, false
		}
	} else {
		var bins map[string]string
		if json.Unmarshal(pkg.Bin, &bins) != nil || len(bins) == 0 {
			return candidateMetadata{}, false
		}
		var exists bool
		target, exists = bins[command]
		if !exists {
			return candidateMetadata{}, false
		}
	}
	if target == "" || filepath.IsAbs(target) || filepath.Clean(target) == "." || filepath.IsLocal(target) == false {
		return candidateMetadata{}, false
	}
	targetPath := filepath.Join(root, filepath.Clean(target))
	if !userdir.Within(root, targetPath) {
		return candidateMetadata{}, false
	}
	resolvedTarget, err := filepath.EvalSymlinks(targetPath)
	if err != nil || filepath.Clean(resolvedTarget) != filepath.Clean(executable) {
		return candidateMetadata{}, false
	}
	return candidateMetadata{Owner: ownerNPM, Package: pkg.Name, Version: knownVersion(pkg.Version), Evidence: "The npm global bin link matches package.json name/version/bin"}, true
}

func knownVersion(version string) string {
	if !versions.ValidSemver(version) {
		return ""
	}
	core := strings.SplitN(version, "+", 2)[0]
	parts := strings.SplitN(core, "-", 2)
	if len(parts) == 2 {
		for _, identifier := range strings.Split(parts[1], ".") {
			if len(identifier) > 1 && identifier[0] == '0' {
				numeric := true
				for _, char := range identifier {
					if char < '0' || char > '9' {
						numeric = false
						break
					}
				}
				if numeric {
					return ""
				}
			}
		}
	}
	return version
}

func validNPMName(name string) bool {
	if strings.HasPrefix(name, "@") {
		return npmScopedName.MatchString(name)
	}
	return npmUnscopedName.MatchString(name)
}

func nixProfileMetadata(paths userPaths, candidate pathCandidate) (candidateMetadata, bool) {
	path := filepath.Clean(candidate.path)
	var profileRoot string
	if filepath.Dir(path) == filepath.Join(darwinSystemProfile, "bin") {
		profileRoot = darwinSystemProfile
	} else if paths.Home != "" {
		for _, root := range []string{
			filepath.Join(paths.Home, ".nix-profile"),
			filepath.Join(paths.Home, ".local", "state", "nix", "profiles", "profile"),
		} {
			if path == filepath.Join(root, "bin", filepath.Base(path)) {
				profileRoot = root
				break
			}
		}
	}
	if profileRoot == "" {
		parts := splitPath(path)
		if len(parts) >= 3 && slices.Contains(parts[:len(parts)-2], "profiles") && filepath.Base(filepath.Dir(path)) == "bin" {
			profileRoot = filepath.Dir(filepath.Dir(path))
		}
	}
	if profileRoot == "" || filepath.Dir(path) != filepath.Join(profileRoot, "bin") {
		return candidateMetadata{}, false
	}
	resolvedProfile, err := filepath.EvalSymlinks(profileRoot)
	if err != nil || !isInsideNixStore(resolvedProfile) {
		return candidateMetadata{}, false
	}
	profileInfo, err := os.Stat(resolvedProfile)
	if err != nil || !profileInfo.IsDir() {
		return candidateMetadata{}, false
	}
	owner := ownerNixProfile
	profileName, _ := nixStoreName(resolvedProfile)
	// nix-darwin's per-user profile can link through a Home Manager output.
	link, _ := os.Readlink(path)
	via, _ := nixStoreName(filepath.Dir(filepath.Dir(link)))
	if profileRoot == darwinSystemProfile {
		owner = ownerNixDarwin
	} else if hasHomeManagerProfile(path) || strings.HasPrefix(profileName, "home-manager-path") || strings.HasPrefix(profileName, "home-manager-generation") ||
		(via == "home-manager-path" && filepath.Base(filepath.Dir(link)) == "bin") {
		owner = ownerHomeManager
	}
	metadata := candidateMetadata{Owner: owner, Evidence: "The PATH profile points into the Nix store, and the candidate executable was verified"}
	if item, ok := nixStoreExecutable(candidate.resolvedPath); ok && filepath.Clean(item.Root) != filepath.Clean(resolvedProfile) {
		metadata.Package = item.Package
		metadata.Version = item.Version
	}
	return metadata, true
}

func hasHomeManagerProfile(path string) bool {
	parts := splitPath(path)
	for i, part := range parts {
		if part != "home-manager" && part != "home-manager-path" {
			continue
		}
		if i > 0 && parts[i-1] == "profiles" {
			return true
		}
	}
	return false
}

func isInsideNixStore(path string) bool {
	for dir := filepath.Clean(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) == "store" && filepath.Base(filepath.Dir(dir)) == "nix" {
			return true
		}
	}
	return false
}
