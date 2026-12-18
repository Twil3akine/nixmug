package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"

	"nixmug/internal/userdir"
)

// Transfer a small, reproducible login setting. Never serialize the original
// plist, environment, additional arguments or launchctl output.
type transferService struct {
	Label     string           `json:"label"`
	Command   string           `json:"command"`
	Output    string           `json:"output"`
	RunAtLoad bool             `json:"run_at_load"`
	Script    *scheduledScript `json:"script,omitempty"`
	Project   *projectJob      `json:"project,omitempty"`
}

func simpleAgent(data []byte, program string, args []string) bool {
	if len(args) > 1 || len(args) == 1 && args[0] != program || filepath.Clean(program) != program {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return false
	}
	for k, v := range fields {
		if string(v) == "null" {
			return false
		}
		switch k {
		case "Label", "Program", "ProgramArguments", "RunAtLoad":
		default:
			return false
		}
	}
	return true
}

func (s transferService) valid() bool {
	if !validServiceLabel(s.Label) || strings.HasPrefix(strings.ToLower(s.Label), "com.apple.") {
		return false
	}
	if s.Project != nil {
		if s.Script != nil || !s.Project.valid(s.Command) {
			return false
		}
		if s.Command == "" {
			return s.Output == ""
		}
	}
	if s.Script != nil {
		if !s.Script.valid() {
			return false
		}
		if s.Command == "" {
			return s.Output == ""
		}
	}
	return validCommand(s.Command) && storePathPattern.MatchString(s.Output)
}

// Check both the configured output and the actual link. A command with the
// same name from a new installation cannot stand in for the recorded tool.
func (s transferService) checkCommand(paths userPaths, state lockState) error {
	name, ok := findCommandOwner(state, s.Command)
	rec := state.Packages[name]
	if !ok || !s.valid() || rec.Output != s.Output || verifyPackageRoot(paths, name, rec) != nil {
		return errors.New("requires the original NixMug CLI output")
	}
	for _, dir := range []string{filepath.Join(paths.Home, ".local"), paths.BinDir} {
		if err := userdir.VerifyDirectory(dir, false); err != nil {
			return errors.New("cannot verify the user command directory")
		}
	}
	exe := filepath.Join(paths.BinDir, s.Command)
	link, err := os.Readlink(exe)
	info, statErr := os.Stat(exe)
	if err != nil || link != commandTarget(paths, name, rec, s.Command) || statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New("cannot verify the original NixMug command link")
	}
	return nil
}

func portableService(paths userPaths, state lockState, job userService) (transferService, error) {
	if job.portableCommand == "" {
		return transferService{}, errors.New("only a single NixMug command without extra arguments or settings can travel")
	}
	name, _ := findCommandOwner(state, job.portableCommand)
	s := transferService{Label: job.label, Command: job.portableCommand, Output: state.Packages[name].Output, RunAtLoad: job.onLoad}
	return s, s.checkCommand(paths, state)
}

func (s transferService) plist(paths userPaths) ([]byte, error) {
	attrs := map[string]any{"Label": s.Label, "ProgramArguments": []string{filepath.Join(paths.BinDir, s.Command)}, "RunAtLoad": s.RunAtLoad}
	if s.Script != nil {
		attrs["ProgramArguments"] = []string{systemPython, filepath.Join(paths.Home, s.Script.Files[0].Path)}
		attrs["StartInterval"] = s.Script.Interval
	}
	if s.Project != nil {
		s.Project.attributes(attrs, paths, s.Command)
	}
	data, err := json.Marshal(attrs)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("/usr/bin/plutil", "-convert", "xml1", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(data)
	return cmd.Output()
}

func serviceRestorePlan(paths userPaths, label string) (transferService, error) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || os.Geteuid() == 0 || !validServiceLabel(label) {
		return transferService{}, errors.New("select a user LaunchAgent on Apple Silicon macOS")
	}
	media, err := verifiedRecovery(paths)
	if err != nil {
		return transferService{}, err
	}
	var job transferService
	for _, s := range media.Services {
		if s.Label == label {
			if job.Label != "" || !s.valid() {
				return transferService{}, errors.New("invalid or duplicate service record")
			}
			job = s
		}
	}
	if job.Label == "" {
		return job, errors.New("no portable definition for this service. Review NEXT-STEPS.txt")
	}
	state, err := loadState(paths)
	if err != nil {
		return job, err
	}
	if job.Command != "" {
		if err := job.checkCommand(paths, state); err != nil {
			return job, err
		}
	}
	if job.Script != nil {
		if err := job.Script.checkDestination(paths.Home); err != nil {
			return job, err
		}
	}
	if job.Project != nil {
		if _, err := job.Project.inspect(paths.Home, job.Command); err != nil {
			return job, err
		}
	}
	dir := filepath.Join(paths.Home, "Library", "LaunchAgents")
	library := filepath.Dir(dir)
	if real, err := filepath.EvalSymlinks(library); err != nil || real != library || userdir.VerifyDirectory(library, false) != nil {
		return job, errors.New("cannot verify your Library directory")
	}
	if err := missingDestination(paths.Home, filepath.Join(dir, label+".plist")); err != nil || paths.config.services[label] != "" {
		return job, errors.New("keeping the existing login setting or registration")
	}
	if _, err := exec.Command("/bin/launchctl", "print", serviceDomain()+"/"+label).Output(); !absentService(err) {
		return job, errors.New("cannot confirm this service is unloaded")
	}
	return job, nil
}

func restoreService(paths userPaths, label string, apply bool) error {
	job, err := serviceRestorePlan(paths, label)
	if err != nil {
		return err
	}
	path := filepath.Join(paths.Home, "Library", "LaunchAgents", label+".plist")
	fmt.Printf("Login item  %s\n  File  %s\n  Run at login  %t\n", label, terminalText(path), job.RunAtLoad || job.Project != nil && job.Project.Restart != "")
	if job.Command != "" {
		fmt.Printf("  Command  %s\n  Nix output  %s\n", terminalText(filepath.Join(paths.BinDir, job.Command)), job.Output)
	}
	if job.Script != nil {
		job.Script.describe(os.Stdout)
	}
	if job.Project != nil {
		job.Project.describe(os.Stdout, job.Command)
	}
	if !apply {
		fmt.Println("Preview only. Add --apply to save this setting without starting the service.")
		return nil
	}
	if job.Project != nil && job.Project.Profile != "" {
		fmt.Fprint(os.Stderr, "This program may connect externally at login. Have you checked the profile, credentials and connection and approved this login item? [yes/no] ")
	} else {
		fmt.Fprint(os.Stderr, "This program may run at your next login. Save this login item? [yes/no] ")
	}
	if !confirmMigrationPrompt(bufio.NewReader(os.Stdin)) {
		fmt.Println("Canceled.")
		return nil
	}
	unlock, err := lockUser(paths)
	if err != nil {
		return err
	}
	defer unlock()
	current, err := readConfigFile(paths)
	if err != nil || !bytes.Equal(current, paths.config.raw) {
		return errors.New("configuration changed. Review the plan again")
	}
	if now, err := serviceRestorePlan(paths, label); err != nil || !reflect.DeepEqual(now, job) {
		return errors.New("service or command changed. Review the plan again")
	}
	data, err := job.plist(paths)
	if err != nil {
		return err
	}
	next, err := job.declare(paths.config, digestBytes(data))
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := userdir.EnsureChain(paths.Home, dir, 0700); err != nil {
		return err
	}
	if err := userdir.VerifyDirectory(dir, false); err != nil {
		return err
	}
	var files []scriptFile
	if job.Script != nil {
		for _, f := range job.Script.Files {
			files = append(files, scriptFile{Path: filepath.Join(paths.Home, f.Path), Data: f.Data})
		}
	}
	// Publish the login item last, after all of its inputs.
	files = append(files, scriptFile{Path: path, Data: data})
	if err := saveServiceFiles(paths, files, next); err != nil {
		return err
	}
	fmt.Println("Saved and registered the login item. No service was started.")
	return nil
}
