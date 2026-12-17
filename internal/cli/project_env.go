package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"nixmug/internal/console"
)

var envKey = regexp.MustCompile("^[A-Z][A-Z0-9_]*$")

func projectEnvironment(input map[string]any) (map[string]string, error) {
	env := make(map[string]string, len(input))
	for name, v := range input {
		value, ok := v.(string)
		if !ok || !envKey.MatchString(name) || !safeInventoryText(value) {
			return nil, fmt.Errorf("invalid project environment variable %q. Use uppercase names and single-line strings", name)
		}
		switch name {
		case "PATH", "HOME", "PWD", "OLDPWD", "SHELL", "SHLVL", "USER", "LOGNAME", "IFS", "CDPATH", "ENV", "ZDOTDIR", "FPATH", "PS1", "PS2", "PS3", "PS4", "RANDOM", "SECONDS", "LINENO", "UID", "EUID", "PPID", "GID", "EGID", "OPTIND", "HISTFILE", "GLOBIGNORE":
			return nil, fmt.Errorf("reserved environment variable %s", name)
		}
		for _, prefix := range []string{"NIXMUG_", "NIX_", "DYLD_", "LD_", "BASH", "ZSH_", "PROMPT", "RPROMPT"} {
			if strings.HasPrefix(name, prefix) {
				return nil, fmt.Errorf("reserved environment variable %s", name)
			}
		}
		env[name] = value
	}
	return env, nil
}

func runProject(paths userPaths, state lockState, args []string) int {
	external := len(args) > 0 && args[0] == "--"
	if external {
		args = args[1:]
	}
	if len(args) == 0 || args[0] == "" {
		return console.UsageError(projectHelp)
	}
	name := args[0]
	if _, ok := findCommandOwner(state, name); !ok {
		if r, ok := state.Packages[name]; ok && !external {
			switch {
			case len(r.Commands) == 1:
				name = r.Commands[0]
			case slices.Contains(r.Commands, r.MainProgram):
				name = r.MainProgram
			default:
				console.Error("Select a project command", errors.New(strings.Join(r.Commands, ", ")))
				return 1
			}
		} else if !external {
			fmt.Fprintf(os.Stderr, "Unknown project command %s. Use run -- COMMAND to run a different program.\n", name)
			return 1
		}
	}
	if _, ok := findCommandOwner(state, name); ok {
		name = filepath.Join(paths.BinDir, name)
	}
	cmd := exec.Command(name, args[1:]...)
	console.Debugf("Project: %s\nCommand: %s\n", paths.project.dir, cmd.Path)
	cmd.Dir = paths.project.dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	path := paths.BinDir
	if inherited := os.Getenv("PATH"); inherited != "" {
		path += string(os.PathListSeparator) + inherited
	}
	cmd.Env = append(cmd.Environ(), "PATH="+path)
	for _, key := range sortedKeys(paths.config.env) {
		cmd.Env = append(cmd.Env, key+"="+paths.config.env[key])
	}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		console.Error("Could not run project command", err)
		return 1
	}
	return 0
}

const projectTrust = "approved"

func (p *project) approval() string {
	return digestBytes([]byte(p.dir + "\x00" + digestBytes(p.configData) + digestBytes(p.lockData)))
}

func setProjectTrust(paths userPaths, trust bool) int {
	file := filepath.Join(paths.StateDir, projectTrust)
	if !trust {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			console.Error("Cannot revoke project approval", err)
			return 1
		}
		fmt.Println("Shell switching disabled here. Leave the directory to clear any active environment.")
		return 0
	}
	old, err := readTransferFile(paths.StateDir, projectTrust, 64)
	if err != nil && !os.IsNotExist(err) {
		console.Error("Cannot read the previous approval", err)
		return 1
	}
	if err := writeCheckedFile(file, old, []byte(paths.project.approval()), func() ([]byte, error) {
		return readTransferFile(paths.StateDir, projectTrust, 64)
	}); err != nil {
		console.Error("Cannot approve project", err)
		return 1
	}
	fmt.Printf("Approved shell switching in %s for the current project files.\n", paths.project.dir)
	return 0
}
