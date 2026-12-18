package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"nixmug/internal/console"
	"nixmug/internal/macapp"
	"nixmug/internal/nix"
	"nixmug/internal/userdir"
)

const defaultChannel = "nixpkgs-unstable"

type packageSpec struct {
	installRequest
	channel string
	source  string
}

type userConfig struct {
	raw                  []byte
	env                  map[string]string // non-nil only for a project
	channel              string
	refreshAppsOnUpgrade bool
	packages             map[string]packageSpec
	apps                 map[string]string
	installers           map[string]macapp.Installer
	providers            map[string]providerTarget
	recovery             map[string]string
	archived             map[string]string
	transferApps         map[string]string
	storeApps            map[string]string
	services             map[string]string
	serviceInputs        map[string]serviceConsent
}

func configPath(paths userPaths) string {
	return filepath.Join(paths.Home, ".config", "nixmug", "config.toml")
}

func configCommand(args []string) int {
	if len(args) > 1 || len(args) == 1 && args[0] != "path" && args[0] != "init" && args[0] != "check" {
		return console.UsageError("usage: mug config [path | init | check]")
	}
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot locate configuration", err)
		return 1
	}
	if len(args) == 0 || args[0] == "path" {
		fmt.Println(configPath(paths))
		return 0
	}
	if args[0] == "check" {
		return previewSync(true)
	}
	unlock, err := lockUser(paths)
	if err == nil {
		defer unlock()
		err = initConfig(paths)
		if errors.Is(err, os.ErrExist) {
			fmt.Fprintf(os.Stderr, "Configuration already exists. Nothing was overwritten.\nEdit %s and preview with mug sync --dry-run.\n", configPath(paths))
			console.Debugf("%v\n", err)
			return 1
		}
	}
	if err != nil {
		console.Error("Could not initialize config.toml", err)
		return 1
	}
	fmt.Printf("Created %s\nReview your choices with mug sync --dry-run.\n", configPath(paths))
	return 0
}

func fromRecord(name string, record packageRecord) packageSpec {
	// loadState has already checked the constraint and alias.
	condition, _ := packageRecordCondition(name, record)
	spec := packageSpec{installRequest{Condition: condition, Alias: record.Alias}, packageNixpkgsRef(record), record.Source}
	if record.Source != "" {
		spec.channel = ""
	}
	return spec
}

func (spec packageSpec) line(channel string) string {
	if spec.source != "" {
		kind := "flake"
		if storePathPattern.MatchString(spec.source) {
			kind = "store"
		}
		return fmt.Sprintf("%s = { %s = %q }", toml.Key{spec.Condition.Name}.String(), kind, spec.source)
	}
	value := strings.TrimPrefix(spec.Condition.Requested, "@")
	key := "version"
	if spec.Alias != "" {
		value = spec.Condition.Name + spec.Condition.Requested
		key = "package"
	} else if value == "" {
		value = "*"
	}
	rhs := strconv.Quote(value)
	if spec.channel != channel {
		if value == "*" {
			rhs = fmt.Sprintf("{ channel = %q }", spec.channel)
		} else {
			rhs = fmt.Sprintf("{ %s = %q, channel = %q }", key, value, spec.channel)
		}
	}
	return toml.Key{installIdentity(spec.installRequest)}.String() + " = " + rhs
}

func initConfig(paths userPaths) error {
	state, err := loadState(paths)
	if err != nil {
		return err
	}
	apps, err := recordedApps()
	if err != nil {
		return err
	}
	data, err := configFromRecords(state, apps, defaultChannel)
	if err != nil {
		return err
	}
	return writeConfig(paths, nil, data)
}

func configFromRecords(state lockState, apps map[string]string, channel string) ([]byte, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "# Preview edits with mug sync --dry-run, then run mug sync.\n[settings]\nchannel = %q\n", channel)
	for _, section := range []string{"packages", "aliases"} {
		fmt.Fprintf(&b, "\n[%s]\n", section)
		for _, name := range sortedNames(state.Packages) {
			spec := fromRecord(name, state.Packages[name])
			if (spec.Alias != "") == (section == "aliases") {
				fmt.Fprintln(&b, spec.line(channel))
			}
		}
	}
	fmt.Fprintln(&b, "\n[apps]")
	for _, name := range sortedKeys(apps) {
		fmt.Fprintf(&b, "%s = %q\n", toml.Key{name}.String(), apps[name])
	}
	data := []byte(b.String())
	_, err := parseConfig(data)
	return data, err
}

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func parseConfig(data []byte) (*userConfig, error) {
	return parseScopedConfig(data, false)
}

func parseScopedConfig(data []byte, project bool) (*userConfig, error) {
	var tables map[string]map[string]any
	if _, err := toml.Decode(string(data), &tables); err != nil {
		return nil, err
	}
	cfg := &userConfig{raw: data, channel: defaultChannel, packages: make(map[string]packageSpec), apps: make(map[string]string)}
	if project {
		env, err := projectEnvironment(tables["env"])
		if err != nil {
			return nil, err
		}
		cfg.env = env
	}
	for section := range tables {
		switch section {
		case "settings", "packages", "aliases":
		case "env":
			if !project {
				return nil, errors.New("[env] is only available in a project")
			}
		case "apps", "providers", "installers", "recovery", "archived", "transfer_apps", "app_store", "services":
			if project {
				return nil, fmt.Errorf("[%s] belongs to the user configuration", section)
			}
		default:
			return nil, fmt.Errorf("unknown config section %q", section)
		}
	}
	for key, value := range tables["settings"] {
		if key == "refresh_apps_on_upgrade" {
			enabled, ok := value.(bool)
			if !ok || project {
				return nil, errors.New("settings.refresh_apps_on_upgrade must be true or false in the user config only")
			}
			cfg.refreshAppsOnUpgrade = enabled
			continue
		}
		if key != "channel" {
			return nil, fmt.Errorf("unknown setting %q", key)
		}
		channel, ok := value.(string)
		if !ok || channel == "" || !nix.ValidRef(channel) {
			return nil, errors.New("settings.channel must be nixpkgs-unstable or master")
		}
		cfg.channel = channel
	}
	for _, section := range []string{"packages", "aliases"} {
		for _, name := range sortedKeys(tables[section]) {
			if _, exists := cfg.packages[name]; exists {
				return nil, fmt.Errorf("both a package and an alias are named %q", name)
			}
			spec, err := parseConfigPackage(name, tables[section][name], section == "aliases", cfg.channel)
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", section, name, err)
			}
			if project && spec.source != "" {
				return nil, errors.New("projects support nixpkgs packages and aliases only")
			}
			cfg.packages[name] = spec
		}
	}
	for name, value := range tables["apps"] {
		source, ok := value.(string)
		if !ok || !validAppSource(name, source) {
			return nil, fmt.Errorf("invalid app or source in apps.%s", name)
		}
		cfg.apps[name] = source
	}
	installers, err := parseInstallers(tables["installers"])
	if err != nil {
		return nil, err
	}
	cfg.installers = installers
	cfg.recovery, err = parseRecovery(tables["recovery"])
	if err != nil {
		return nil, err
	}
	cfg.archived, err = parseRecovery(tables["archived"])
	if err != nil {
		return nil, err
	}
	for name := range cfg.archived {
		if cfg.recovery[name] != "" {
			return nil, fmt.Errorf("both active and archived recovery records for %s", name)
		}
	}
	cfg.transferApps = make(map[string]string)
	for name, value := range tables["transfer_apps"] {
		mode, ok := value.(string)
		if !ok || !validAppSource(name, "dmg") || (mode != "archive" && mode != "include") {
			return nil, fmt.Errorf("invalid transfer app choice for %q", name)
		}
		cfg.transferApps[name] = mode
	}
	cfg.storeApps, err = parseStoreApps(tables["app_store"])
	if err != nil {
		return nil, err
	}
	cfg.serviceInputs = make(map[string]serviceConsent)
	cfg.services, err = parseServices(tables["services"], cfg.serviceInputs)
	if err != nil {
		return nil, err
	}
	if err := parseProviders(tables["providers"], cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func parseConfigPackage(name string, value any, alias bool, channel string) (packageSpec, error) {
	var spec packageSpec
	if !validPackageName(name) || (alias && !userdir.ValidName(name)) || name == "mug" || name == "nixmug" {
		return spec, errors.New("invalid or reserved name")
	}
	field := "version"
	if alias {
		field = "package"
		spec.Alias = name
	}
	var target string
	switch v := value.(type) {
	case string:
		target = v
	case map[string]any:
		if len(v) == 0 {
			return spec, errors.New("empty package specification")
		}
		target = "*"
		for k, val := range v {
			s, ok := val.(string)
			if !ok || s == "" {
				return spec, fmt.Errorf("expected a string for %q", k)
			}
			switch k {
			case "store", "flake":
				if alias || len(v) != 1 || !validPackageSource(k, s) {
					return spec, errors.New("expected a single custom store path or flake reference")
				}
				spec.Condition.Name = name
				spec.source = s
				return spec, nil
			case "channel":
				channel = s
			case field:
				target = s
			default:
				return spec, fmt.Errorf("unknown option %q", k)
			}
		}
	default:
		return spec, errors.New("expected a version string or options table")
	}
	if !nix.ValidRef(channel) || channel == "" {
		return spec, errors.New("unknown nixpkgs channel")
	}
	if !alias {
		if target == "*" {
			target = name
		} else {
			target = name + "@" + target
		}
	}
	condition, err := parsePackageVersionCondition(target)
	if err != nil {
		return spec, err
	}
	if !validNixAttribute(condition.Name) {
		return spec, errors.New("invalid nixpkgs attribute")
	}
	if alias && condition.Kind == versionConditionNone {
		return spec, errors.New("aliases require a version such as nodejs@22")
	}
	spec.Condition = condition
	spec.channel = channel
	return spec, nil
}

func (cfg *userConfig) requested(req installRequest) packageSpec {
	defaultRef := defaultChannel
	if cfg != nil {
		if spec, ok := cfg.packages[installIdentity(req)]; ok {
			return spec
		}
		defaultRef = cfg.channel
	}
	return packageSpec{req, defaultRef, ""}
}

func (cfg *userConfig) checkRecord(name string, record packageRecord) error {
	if cfg == nil {
		return nil
	}
	if spec, ok := cfg.packages[name]; ok && spec != fromRecord(name, record) {
		return fmt.Errorf("%s differs from its locked request. Review mug sync --dry-run before changing it", name)
	}
	return nil
}

// History stores changes to versions and channels, while the package
// identity, custom source and public alias belong to the whole record.
func (spec packageSpec) canReplace(old packageSpec) bool {
	return spec != old && spec.source == "" && old.source == "" &&
		spec.Condition.Name == old.Condition.Name && spec.Alias == old.Alias
}

func readConfig(paths userPaths) (*userConfig, error) {
	data, err := readConfigFile(paths)
	if err != nil || data == nil {
		return nil, err
	}
	return parseConfig(data)
}

func ensureConfigDirectory(paths userPaths) error {
	for _, path := range []string{filepath.Join(paths.Home, ".config"), filepath.Dir(configPath(paths))} {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := userdir.VerifyDirectory(path, false); err != nil {
			return err
		}
	}
	return nil
}
