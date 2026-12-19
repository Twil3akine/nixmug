package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"nixmug/internal/backup"
	"nixmug/internal/userdir"
)

// A reference to a project prepared separately. Only reconstruct supported
// launch shapes, without retaining arbitrary arguments or environment values.
type projectJob struct {
	Directory   string `json:"directory"`
	Entry       string `json:"entry"`
	SHA256      string `json:"sha256"`
	Profile     string `json:"profile,omitempty"`
	Python      bool   `json:"python,omitempty"`
	Build       bool   `json:"build,omitempty"`
	Aqua        bool   `json:"aqua,omitempty"`
	Environment bool   `json:"environment,omitempty"`
	Restart     string `json:"restart,omitempty"`
	Throttle    *int   `json:"throttle,omitempty"`
	Mask        *int   `json:"mask,omitempty"`
}

func localPart(name string) bool {
	return name != "." && filepath.IsLocal(name) && filepath.Clean(name) == name && safeInventoryText(name) && utf8.ValidString(name)
}

func (p projectJob) valid(command string) bool {
	if !localPart(p.Directory) || !localPart(p.Entry) || !backup.ValidID(p.SHA256) ||
		p.Throttle != nil && (*p.Throttle < 0 || *p.Throttle > 2147483647) || p.Mask != nil && (*p.Mask < 0 || *p.Mask > 0777) ||
		p.Restart != "" && p.Restart != "always" && p.Restart != "failure" {
		return false
	}
	if command != "" {
		return command == "node" && filepath.Ext(p.Entry) == ".js" && p.Profile == "" && !p.Python
	}
	return !p.Build && (p.Profile == "" || !p.Python && localPart(p.Profile) && !strings.EqualFold(p.Entry, p.Profile))
}

func (p projectJob) hash() string {
	raw, _ := json.Marshal(p)
	return digestBytes(raw)
}

func (p projectJob) describe(out io.Writer, command string) {
	fmt.Fprintf(out, "  Prepare and review ~/%s separately. Check the launcher %s and its dependencies.\n", p.Directory, p.Entry)
	if p.Restart != "" {
		fmt.Fprintf(out, "  Keep alive: %s. The job can run at login even without RunAtLoad.\n", p.Restart)
	}
	if command == "node" {
		fmt.Fprintln(out, "  Install Node dependencies in the project. The launcher runs with the serve argument.")
		if p.Build {
			fmt.Fprintln(out, "  Rebuild dist before restoring this item.")
		}
	}
	if p.Python {
		fmt.Fprintln(out, "  Recreate the Python environment in .venv.")
	}
	if p.Profile != "" {
		fmt.Fprintf(out, "  Prepare private %s and credentials separately. Confirm the connection before enabling login.\n", p.Profile)
	}
	fmt.Fprintln(out, "  Launch settings only. Project files, original environment values, credentials and log destinations stay behind.")
}

func (p projectJob) attributes(attrs map[string]any, paths userPaths, command string) {
	dir := filepath.Join(paths.Home, p.Directory)
	entry := filepath.Join(dir, p.Entry)
	args := []string{entry}
	if command == "node" {
		args = []string{filepath.Join(paths.BinDir, command), entry, "serve"}
	}
	if p.Profile != "" {
		args = append(args, "run", "--profile-file", filepath.Join(dir, p.Profile))
	}
	attrs["WorkingDirectory"] = dir
	attrs["ProgramArguments"] = args
	if p.Restart == "always" {
		attrs["KeepAlive"] = true
	}
	if p.Restart == "failure" {
		attrs["KeepAlive"] = map[string]bool{"SuccessfulExit": false}
	}
	if p.Aqua {
		attrs["LimitLoadToSessionType"] = "Aqua"
	}
	if p.Environment {
		attrs["EnvironmentVariables"] = map[string]string{"HOME": paths.Home, "PATH": paths.BinDir + ":/usr/bin:/bin:/usr/sbin:/sbin", "SHELL": "/bin/zsh"}
	}
	if p.Mask != nil {
		attrs["Umask"] = *p.Mask
	}
	if p.Throttle != nil {
		attrs["ThrottleInterval"] = *p.Throttle
	}
}

func projectFile(dir, rel string) (os.FileInfo, error) {
	if !localPart(rel) {
		return nil, errors.New("expected a project-relative path")
	}
	path := filepath.Join(dir, rel)
	for parent := filepath.Dir(path); parent != dir; parent = filepath.Dir(parent) {
		if userdir.VerifyDirectory(parent, false) != nil {
			return nil, errors.New("check the project subdirectory permissions")
		}
	}
	st, err := os.Lstat(path)
	real, resolve := filepath.EvalSymlinks(path)
	if err != nil || resolve != nil || real != path || st.Mode().Perm()&0022 != 0 || userdir.VerifyFileOwner(st, path) != nil {
		return nil, fmt.Errorf("restore %s and check ownership and permissions", terminalText(rel))
	}
	return st, nil
}

func (p projectJob) inspect(home, command string) (string, error) {
	dir := filepath.Join(home, p.Directory)
	if st, err := projectFile(home, p.Directory); err != nil || !st.IsDir() {
		return "", fmt.Errorf("prepare the project in ~/%s first", terminalText(p.Directory))
	}
	st, err := projectFile(dir, p.Entry)
	if err != nil || !st.Mode().IsRegular() || command == "" && st.Mode()&0111 == 0 {
		return "", fmt.Errorf("prepare the project launcher %s", terminalText(p.Entry))
	}
	content, err := readServiceFile(home, filepath.Join(p.Directory, p.Entry), 64<<20)
	if err != nil {
		return "", errors.New("cannot verify project launcher (limit 64 MiB)")
	}
	hash := digestBytes(content)
	if p.SHA256 != "" && p.SHA256 != hash {
		return "", errors.New("restore the reviewed version of the project launcher")
	}
	if p.Profile != "" {
		file, err := projectFile(dir, p.Profile)
		if err != nil || !file.Mode().IsRegular() || file.Size() == 0 || file.Mode().Perm()&0077 != 0 {
			return "", fmt.Errorf("prepare private %s (0600) and check credentials separately", terminalText(p.Profile))
		}
	}
	if command == "node" {
		if deps, err := projectFile(dir, "node_modules"); err != nil || !deps.IsDir() {
			return "", errors.New("install dependencies in node_modules first")
		}
		if p.Build {
			if build, err := projectFile(dir, "dist"); err != nil || !build.IsDir() {
				return "", errors.New("build the project in dist first")
			}
		}
	}
	if p.Python {
		py, err := os.Stat(filepath.Join(dir, ".venv/bin/python"))
		if err != nil || !py.Mode().IsRegular() || py.Mode()&0111 == 0 || py.Mode().Perm()&0022 != 0 || userdir.VerifyDirectory(filepath.Join(dir, ".venv"), false) != nil || userdir.VerifyDirectory(filepath.Join(dir, ".venv/bin"), false) != nil {
			return "", errors.New("recreate the Python environment in .venv first")
		}
	}
	return hash, nil
}

func projectService(paths userPaths, state lockState, job userService, approved string) (transferService, error) {
	p := &projectJob{}
	s := transferService{Label: job.label, RunAtLoad: job.onLoad, Project: p}
	var def struct {
		Label, Program, StandardErrorPath, StandardOutPath, WorkingDirectory, LimitLoadToSessionType string
		ProgramArguments                                                                             []string
		EnvironmentVariables                                                                         map[string]string
		RunAtLoad                                                                                    bool
		KeepAlive                                                                                    json.RawMessage
		ThrottleInterval                                                                             *int
		Umask                                                                                        *int
	}
	invalid := errors.New("unsupported project command or login settings. Review the original definition")
	if decodeTransfer(job.definition, &def) != nil || !filepath.IsAbs(job.directory) || filepath.Clean(job.directory) != job.directory {
		return s, invalid
	}
	if def.LimitLoadToSessionType != "" && def.LimitLoadToSessionType != "Aqua" {
		return s, invalid
	}
	p.Aqua, p.Mask, p.Throttle = def.LimitLoadToSessionType == "Aqua", def.Umask, def.ThrottleInterval
	for name := range def.EnvironmentVariables {
		if name != "HOME" && name != "PATH" && name != "SHELL" {
			return s, invalid
		}
		p.Environment = true
	}
	switch string(def.KeepAlive) {
	case "true":
		p.Restart = "always"
	case "", "false":
	default:
		var ka map[string]bool
		if json.Unmarshal(def.KeepAlive, &ka) != nil || len(ka) != 1 {
			return s, invalid
		}
		if success, ok := ka["SuccessfulExit"]; !ok || success {
			return s, invalid
		}
		p.Restart = "failure"
	}
	rel := func(base, file string) string {
		if filepath.Clean(file) != file {
			return ""
		}
		if !filepath.IsAbs(file) && localPart(file) {
			return file
		}
		v, err := filepath.Rel(base, file)
		if err != nil || !localPart(v) {
			return ""
		}
		return v
	}
	p.Directory = rel(paths.Home, job.directory)
	a := def.ProgramArguments
	if len(a) == 0 || a[0] != job.program {
		return s, invalid
	}
	switch {
	case len(a) == 3 && a[0] == filepath.Join(paths.BinDir, "node") && a[2] == "serve":
		s.Command = "node"
		name, _ := findCommandOwner(state, s.Command)
		s.Output = state.Packages[name].Output
		p.Entry = rel(job.directory, a[1])
		_, err := os.Lstat(filepath.Join(job.directory, "dist"))
		p.Build = !os.IsNotExist(err)
	case len(a) == 1:
		p.Entry = rel(job.directory, a[0])
		for _, name := range []string{".venv", "pyproject.toml"} {
			if _, err := os.Lstat(filepath.Join(job.directory, name)); !os.IsNotExist(err) {
				p.Python = true
			}
		}
	case len(a) == 4 && a[1] == "run" && a[2] == "--profile-file":
		p.Entry = rel(job.directory, a[0])
		p.Profile = rel(job.directory, a[3])
		if p.Profile == "" {
			return s, invalid
		}
	default:
		return s, invalid
	}
	if p.Directory == "" || p.Entry == "" || strings.EqualFold(p.Entry, p.Profile) {
		return s, invalid
	}
	var err error
	p.SHA256, err = p.inspect(paths.Home, s.Command)
	if err != nil {
		return s, err
	}
	if !s.valid() {
		return s, invalid
	}
	if s.Command != "" {
		if err := s.checkCommand(paths, state); err != nil {
			return s, err
		}
	}
	if approved != "" && approved != p.hash() {
		return s, errors.New("project launcher or runtime requirements changed")
	}
	return s, nil
}
