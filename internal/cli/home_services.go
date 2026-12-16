package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Retain resolved program paths only, never arguments or environment values.
// Look at loaded definitions as well as the next-login files. They may differ.
func noteProfilePrograms(programs map[string]string, home, label, text string) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "${HOME}", home), "$HOME", home)
	for _, token := range strings.FieldsFunc(text, func(c rune) bool { return strings.ContainsRune(" \t\n\r\"'();|&=", c) }) {
		token = strings.ReplaceAll(token, "~/", home+"/")
		if !filepath.IsAbs(token) || !strings.Contains(token, "/bin/") || strings.HasPrefix(token, filepath.Join(home, ".local/bin")+"/") || strings.HasPrefix(token, "/nix/store/") {
			continue
		}
		if target, err := filepath.EvalSymlinks(token); err == nil && strings.HasPrefix(target, "/nix/store/") {
			programs[target] = label
		}
	}
}

func servicePrograms(paths userPaths) (map[string]string, error) {
	programs := map[string]string{}
	if runtime.GOOS != "darwin" {
		return programs, nil
	}
	dir := filepath.Join(paths.Home, "Library/LaunchAgents")
	files, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	labels := map[string]bool{}
	for _, f := range files {
		label, ok := strings.CutSuffix(f.Name(), ".plist")
		if !ok || !validServiceLabel(label) {
			continue
		}
		path := filepath.Join(dir, f.Name())
		real, err := filepath.EvalSymlinks(path)
		if err != nil || real != path && !strings.HasPrefix(real, "/nix/store/") {
			return nil, fmt.Errorf("cannot check LaunchAgent %s", label)
		}
		st, err := os.Stat(real)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
			return nil, fmt.Errorf("cannot inspect LaunchAgent %s", label)
		}
		raw, err := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", real).Output()
		var job struct {
			Label, Program   string
			ProgramArguments []string
		}
		if err != nil || json.Unmarshal(raw, &job) != nil {
			return nil, fmt.Errorf("cannot parse LaunchAgent %s", label)
		}
		if validServiceLabel(job.Label) {
			label = job.Label
		}
		labels[label] = true
		for _, arg := range append(job.ProgramArguments, job.Program) {
			noteProfilePrograms(programs, paths.Home, label, arg)
		}
	}
	list, err := exec.Command("/bin/launchctl", "list").Output()
	if err != nil {
		return nil, errors.New("cannot check loaded Home Manager services")
	}
	for _, line := range strings.Split(string(list), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && strings.HasPrefix(fields[2], "org.nix-community.home.") && validServiceLabel(fields[2]) {
			labels[fields[2]] = true
		}
	}
	for label := range labels {
		out, err := exec.Command("/bin/launchctl", "print", serviceDomain()+"/"+label).Output()
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 113 && bytes.Contains(exit.Stderr, []byte("Could not find service")) {
				continue
			}
			return nil, fmt.Errorf("cannot check loaded service %s", label)
		}
		args := false
		for _, line := range strings.Split(string(out), "\n") {
			if line == "\targuments = {" {
				args = true
				continue
			}
			if line == "\t}" {
				args = false
			}
			if args || strings.HasPrefix(line, "\tprogram = ") {
				noteProfilePrograms(programs, paths.Home, label, line)
			}
		}
	}
	return programs, nil
}
