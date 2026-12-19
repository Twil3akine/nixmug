package cli

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nixmug/internal/backup"
	"nixmug/internal/console"
	"nixmug/internal/userdir"
)

const serviceHelp = `mug service list
mug service import (--all | LABEL...) [--apply]
mug service import LABEL --script [--hook FILE] [--require COMMAND] [--apply]
mug service import LABEL --project-job [--apply]
mug service start|stop|restart LABEL [--apply]
mug service restore LABEL [--apply]

Manage existing LaunchAgents in your own GUI login session. Import saves
the label and a digest. Use --script to review a scheduled Python file for
transfer with --include-services. Use --project-job for a project launch recipe.
Run mug config init before saving an import if you have no config.toml.
Start and stop leave login settings unchanged.
Restore previews one verified login item. Applying it never starts the service.
`

type userService struct {
	label, path, digest, state, loadedPath string
	loaded, onLoad, missingProgram         bool
	lastExit                               int
	lastSignal                             string
	portableCommand                        string
	program, directory, script, profile    string
	definition                             []byte
}

func validServiceLabel(name string) bool {
	return len(name) <= 255 && validCommand(name) && !strings.HasPrefix(name, "com.apple.")
}

func parseServices(table map[string]any, serviceInputs map[string]serviceConsent) (map[string]string, error) {
	out := map[string]string{}
	for label, raw := range table {
		digest, ok := raw.(string)
		if fields, inline := raw.(map[string]any); inline {
			var consent serviceConsent
			data, err := json.Marshal(fields)
			if err != nil || decodeTransfer(data, &consent) != nil || !consent.valid() {
				return nil, fmt.Errorf("invalid service selection for %q", label)
			}
			serviceInputs[label] = consent
			digest, ok = consent.Digest, true
		}
		if !ok || !validServiceLabel(label) || !backup.ValidID(digest) {
			return nil, fmt.Errorf("invalid LaunchAgent %q", label)
		}
		out[label] = digest
	}
	return out, nil
}

func serviceDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func inspectService(home, label string) (userService, error) {
	s, err := readService(home, label)
	if err == nil && s.missingProgram {
		err = errors.New("requires an existing absolute executable")
	}
	return s, err
}

// The definition and launchd identity still need to match when a missing
// executable leaves a job in a restart loop. Only reads and stop allow this.
func readService(home, label string) (userService, error) {
	var s userService
	if runtime.GOOS != "darwin" || !validServiceLabel(label) || os.Geteuid() == 0 {
		return s, errors.New("expected an unprivileged macOS user agent")
	}
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir || userdir.VerifyDirectory(dir, false) != nil {
		return s, errors.New("cannot verify LaunchAgents directory")
	}
	s.label, s.path = label, filepath.Join(dir, label+".plist")
	f, err := os.OpenFile(s.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return s, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || userdir.VerifyFileOwner(st, s.path) != nil {
		return s, errors.New("unsafe plist ownership or permissions")
	}
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return s, errors.New("cannot read plist up to 1 MiB")
	}
	cmd := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(data)
	b, err := cmd.Output()
	var job struct {
		Label, Program   string
		ProgramArguments []string
		RunAtLoad        bool
		WorkingDirectory string
	}
	if err != nil || json.Unmarshal(b, &job) != nil || job.Label != label {
		return s, errors.New("no matching LaunchAgent label")
	}
	program := job.Program
	if program == "" && len(job.ProgramArguments) > 0 {
		program = job.ProgramArguments[0]
	}
	if !filepath.IsAbs(program) {
		return s, errors.New("requires an absolute executable")
	}
	info, err := os.Stat(program)
	s.missingProgram = err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0
	s.digest = fmt.Sprintf("%x", sha256.Sum256(data))
	s.definition = b
	s.onLoad = job.RunAtLoad
	s.program, s.directory = program, job.WorkingDirectory
	if args := job.ProgramArguments; len(args) > 1 {
		switch filepath.Ext(args[1]) {
		case ".py", ".js", ".mjs", ".cjs", ".sh", ".rb", ".zsh", ".fish":
			s.script = args[1]
		}
		for i, arg := range args[:len(args)-1] {
			if arg == "--profile-file" || arg == "--config" {
				s.profile = args[i+1]
			}
		}
	}
	if simpleAgent(b, program, job.ProgramArguments) && filepath.Dir(program) == filepath.Join(home, ".local", "bin") {
		s.portableCommand = filepath.Base(program)
	}
	// launchctl print includes environment variables. Do not log or save it.
	output, err := exec.Command("/bin/launchctl", "print", serviceDomain()+"/"+label).Output()
	if err != nil {
		if absentService(err) {
			s.state = "unloaded"
			return s, nil
		}
		return s, errors.New("cannot determine the GUI session state")
	}
	s.loaded = true
	for _, line := range strings.Split(string(output), "\n") {
		if v, ok := strings.CutPrefix(line, "\tpath = "); ok {
			s.loadedPath = v
		}
		if v, ok := strings.CutPrefix(line, "\tstate = "); ok && safeInventoryText(v) {
			s.state = v
		}
		s.readExit(line)
	}
	if s.loadedPath == "" || s.state == "" {
		return s, errors.New("cannot verify loaded LaunchAgent")
	}
	if s.loadedPath != s.path {
		return s, errors.New("loaded from another definition")
	}
	return s, nil
}

func absentService(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 113 && bytes.Contains(exit.Stderr, []byte("Could not find service"))
}

func serviceCommand(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Print(serviceHelp)
		return 0
	}
	action := args[0]
	if action == "import" && (slices.Contains(args[1:], "--script") || slices.Contains(args[1:], "--project-job")) {
		return importServiceInputs(args[1:])
	}
	names, apply, err := selection(args[1:])
	switch action {
	case "list":
		if len(args) != 1 {
			return console.UsageError(serviceHelp)
		}
		err = nil
	case "import":
	case "start", "stop", "restart", "restore":
		if len(names) != 1 {
			return console.UsageError(serviceHelp)
		}
	default:
		return console.UsageError(serviceHelp)
	}
	if err != nil {
		return console.UsageError(serviceHelp)
	}
	paths, err := declarationPaths(!apply && (action == "list" || action == "import"))
	if err == nil {
		if action == "list" || action == "import" {
			err = discoverServices(paths, names, action, apply)
		} else if action == "restore" {
			err = restoreService(paths, names[0], apply)
		} else {
			err = controlService(paths, names[0], action, apply)
		}
	}
	if err != nil {
		console.Error("LaunchAgent", err)
		return 1
	}
	return 0
}

func discoverServices(paths userPaths, names []string, action string, apply bool) error {
	all := len(names) == 0
	if all {
		files, err := os.ReadDir(filepath.Join(paths.Home, "Library/LaunchAgents"))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		found := map[string]bool{}
		for _, f := range files {
			label, ok := strings.CutSuffix(f.Name(), ".plist")
			if ok && validServiceLabel(label) {
				found[label] = true
			}
		}
		for label := range paths.config.services {
			found[label] = true
		}
		names = sortedKeys(found)
	}
	checkInputs := serviceInputCheck(paths, paths.config)
	add := map[string]string{}
	inspect := inspectService
	if action == "list" {
		inspect = readService
		if len(names) == 0 {
			fmt.Println("No user LaunchAgents found.")
		}
	}
	for _, label := range names {
		s, err := inspect(paths.Home, label)
		if err != nil {
			if !all {
				return err
			}
			fmt.Printf("  %-41s skipped (%s)\n", label, err)
			continue
		}
		status := "available"
		old := paths.config.services[label]
		switch {
		case old == s.digest:
			status = "managed"
		case old != "":
			status = "changed"
		}
		var hint string
		if old != "" {
			hint = checkInputs(s)
			if hint != "" {
				status = "changed"
			}
		}
		fmt.Printf("  %-41s %-13s %s\n", label, s.state, status)
		if hint != "" {
			fmt.Println("    " + hint)
		}
		if retry := s.retryHint(paths.Home); retry != "" && hint == "" {
			fmt.Println("    " + retry)
		}
		if action == "import" && !all && paths.config.serviceInputs[label].Digest != "" {
			fmt.Println("    Return to tracking the definition only. File and project transfer will be disabled.")
			add[label] = s.digest
		} else if action == "import" && old != s.digest && (!all || old == "") {
			add[label] = s.digest
		}
	}
	if action == "list" {
		return nil
	}
	if !apply {
		fmt.Printf("Preview: %d LaunchAgents. Add --apply to record their definitions.\n", len(add))
		return nil
	}
	if err := saveDeclarations(paths, "services", add); err != nil {
		return err
	}
	fmt.Printf("Recorded %d LaunchAgents. No jobs were started or stopped.\n", len(add))
	return nil
}

func serviceSteps(s userService, action string) [][]string {
	domain := serviceDomain()
	target := domain + "/" + s.label
	var steps [][]string
	if s.loaded && action != "start" {
		steps = append(steps, []string{"bootout", target})
	}
	if action != "stop" {
		if !s.loaded || action == "restart" {
			steps = append(steps, []string{"bootstrap", domain, s.path})
			if s.onLoad {
				return steps
			}
		} else if s.state == "running" {
			return nil
		}
		steps = append(steps, []string{"kickstart", target})
	}
	return steps
}

func serviceInventory(paths userPaths, cfg *userConfig) []inventoryItem {
	checkInputs := serviceInputCheck(paths, cfg)
	var items []inventoryItem
	for _, label := range sortedKeys(cfg.services) {
		s, err := readService(paths.Home, label)
		it := inventoryItem{Kind: "service", Source: "launchd", Name: label, Path: s.path, Managed: true, Status: "reference", Via: "launchctl", Next: "Check with mug service list", Version: s.state}
		if err != nil {
			it.Status, it.Changed, it.Next = "unknown", true, err.Error()
		} else if hint := checkInputs(s); hint != "" {
			it.Status, it.Changed, it.Next = "changed", true, hint
		} else if hint := s.retryHint(paths.Home); hint != "" {
			it.Status, it.Changed, it.Next = "changed", true, hint
		}
		items = append(items, it)
	}
	return items
}

func (s *userService) readExit(line string) {
	if value, ok := strings.CutPrefix(line, "\tlast exit code = "); ok {
		code, _, _ := strings.Cut(value, ":")
		if n, err := strconv.Atoi(strings.TrimSpace(code)); err == nil {
			s.lastExit = n
		}
	}
	if value, ok := strings.CutPrefix(line, "\tlast terminating signal = "); ok {
		v := strings.TrimSpace(value)
		if v != "" && v != "0" && v != "(never exited)" && v != "(none)" && safeInventoryText(v) {
			s.lastSignal = v
		}
	}
}

func (s userService) retryHint(home string) string {
	retrying := s.state == "spawn scheduled" && (s.lastExit != 0 || s.lastSignal != "")
	if !retrying && !s.missingProgram {
		return ""
	}
	prefix := ""
	if retrying {
		prefix = fmt.Sprintf("Exit %d. Restart pending. ", s.lastExit)
		if s.lastSignal != "" {
			prefix = "Terminated by signal (" + terminalText(s.lastSignal) + "). Restart pending. "
		}
	}
	if filepath.IsAbs(s.directory) && userdir.Within(home, s.directory) {
		python := filepath.Join(s.directory, ".venv/bin/python")
		if _, err := os.Lstat(python); err == nil {
			if info, err := os.Stat(python); err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
				return prefix + "Check the broken .venv/bin/python in the project and recreate the environment."
			}
		}
	}
	if s.missingProgram {
		return prefix + "Program missing or not executable. Check " + terminalText(s.program)
	}
	return prefix + "Check the service logs and runtime."
}

func controlService(paths userPaths, label, action string, apply bool) error {
	inspect := inspectService
	if action == "stop" {
		inspect = readService
	}
	s, err := inspect(paths.Home, label)
	if err != nil {
		return err
	}
	if paths.config.services[label] != s.digest {
		return errors.New("review this definition with " + paths.config.serviceInputs[label].review(label))
	}
	checkInputs := func(cfg *userConfig) error {
		if c, ok := cfg.serviceInputs[label]; ok && action != "stop" {
			if c != paths.config.serviceInputs[label] {
				return errors.New("service selection changed")
			}
			state, err := loadState(paths)
			if err != nil {
				return err
			}
			if _, err := c.resolve(paths, state, s); err != nil {
				return err
			}
		}
		return nil
	}
	if err := checkInputs(paths.config); err != nil {
		return err
	}
	steps := serviceSteps(s, action)
	if len(steps) == 0 {
		fmt.Println("No session changes needed.")
		return nil
	}
	for _, step := range steps {
		fmt.Println("  launchctl", strings.Join(step, " "))
	}
	if !apply {
		fmt.Println("Preview only. Add --apply to confirm.")
		return nil
	}
	if s.profile != "" && action != "stop" {
		fmt.Fprintln(os.Stderr, "Check the profile and credentials. Starting this program may open an external connection.")
	}
	fmt.Fprint(os.Stderr, "This may interrupt a job or run the registered program. Continue? [yes/no] ")
	if !confirmMigrationPrompt(bufio.NewReader(os.Stdin)) {
		fmt.Println("Canceled.")
		return nil
	}
	for i, step := range steps {
		cfg, err := readConfig(paths)
		if err != nil || cfg == nil || cfg.services[label] != s.digest || cfg.serviceInputs[label] != paths.config.serviceInputs[label] {
			return errors.New("service declaration changed")
		}
		if err := checkInputs(cfg); err != nil {
			return err
		}
		current, err := inspect(paths.Home, label)
		if err != nil || current.digest != s.digest || i == 0 && current.loaded != s.loaded || (step[0] == "bootstrap") == current.loaded {
			return errors.New("service changed, check mug service list")
		}
		if step[0] == "kickstart" && current.state == "running" {
			continue
		}
		if err := exec.Command("/bin/launchctl", step...).Run(); err != nil {
			return fmt.Errorf("launchctl %s failed: %w. Check mug service list", step[0], err)
		}
		if step[0] == "bootout" {
			if err := waitForBootout(paths.Home, s); err != nil {
				return err
			}
		}
	}
	current, err := inspect(paths.Home, label)
	if err != nil || current.loaded != (action != "stop") || current.digest != s.digest {
		return errors.New("cannot confirm the new session state")
	}
	fmt.Println(label, current.state)
	return nil
}

// launchctl can acknowledge bootout before a long-running process has
// exited. Wait for deregistration before reporting success or restarting.
func waitForBootout(home string, old userService) error {
	deadline := time.Now().Add(12 * time.Second)
	for {
		current, err := readService(home, old.label)
		if err != nil {
			return err
		}
		if current.digest != old.digest {
			return errors.New("definition changed during shutdown")
		}
		if !current.loaded {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("launchd has not finished unloading the job. Check mug service list")
		}
		time.Sleep(150 * time.Millisecond)
	}
}
