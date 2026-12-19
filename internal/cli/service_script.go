package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"nixmug/internal/backup"
	"nixmug/internal/console"
	"nixmug/internal/userdir"
)

const systemPython = "/usr/bin/python3"
const maxScriptSize = 256 << 10

// The configuration records approval of specific bytes, never the source.
type serviceConsent struct {
	Digest  string `json:"digest"`
	Script  string `json:"script"`
	Project string `json:"project"`
	Hook    string `json:"hook"`
	Require string `json:"require"`
}

type scriptFile struct {
	Path string `json:"path"`
	Data []byte `json:"data"`
}

type scheduledScript struct {
	Interval int          `json:"interval"`
	Files    []scriptFile `json:"files"`
}

func scriptPath(path string) bool {
	return filepath.IsLocal(path) && filepath.Clean(path) == path && safeInventoryText(path) && filepath.Ext(path) == ".py" && utf8.ValidString(path)
}

func (c serviceConsent) valid() bool {
	if c.Project != "" {
		return backup.ValidID(c.Digest) && backup.ValidID(c.Project) && c.Script == "" && c.Hook == "" && c.Require == ""
	}
	return backup.ValidID(c.Digest) && backup.ValidID(c.Script) && (c.Hook == "" || scriptPath(c.Hook)) && (c.Require == "" || validCommand(c.Require))
}

func (s scheduledScript) valid() bool {
	if s.Interval < 1 || s.Interval > 2147483647 || len(s.Files) < 1 || len(s.Files) > 2 {
		return false
	}
	for i, f := range s.Files {
		if !scriptPath(f.Path) || len(f.Data) == 0 || len(f.Data) > maxScriptSize || !utf8.Valid(f.Data) || bytes.ContainsRune(f.Data, 0) || i > 0 && strings.EqualFold(f.Path, s.Files[0].Path) {
			return false
		}
	}
	return true
}

func (s scheduledScript) describe(out io.Writer) {
	fmt.Fprintf(out, "  %s every %d seconds. Original log paths excluded.\n", systemPython, s.Interval)
	for _, f := range s.Files {
		fmt.Fprintln(out, "    ~/"+terminalText(f.Path))
	}
	fmt.Fprintln(out, "  Review the code for secrets before sharing. Check Python and other dependencies before login.")
}

func (s scheduledScript) hash() string {
	data, _ := json.Marshal(s)
	return digestBytes(data)
}

func (s transferService) declare(cfg *userConfig, digest string) (*userConfig, error) {
	line := fmt.Sprintf("%s = %q", toml.Key{s.Label}.String(), digest)
	if s.Project != nil {
		line = fmt.Sprintf("%s = { digest = %q, project = %q }", toml.Key{s.Label}.String(), digest, s.Project.hash())
	}
	if s.Script != nil {
		hook := ""
		if len(s.Script.Files) == 2 {
			hook = s.Script.Files[1].Path
		}
		line = fmt.Sprintf("%s = { digest = %q, script = %q, hook = %q, require = %q }", toml.Key{s.Label}.String(), digest, s.Script.hash(), hook, s.Command)
	}
	return cfg.edit("services", s.Label, line)
}

func (s scheduledScript) checkDestination(home string) error {
	if info, err := os.Stat(systemPython); err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return errors.New("prepare /usr/bin/python3 first")
	}
	for _, f := range s.Files {
		if err := missingDestination(home, filepath.Join(home, f.Path)); err != nil {
			return err
		}
	}
	return nil
}

func scriptService(paths userPaths, state lockState, job userService, consent serviceConsent) (transferService, error) {
	s := transferService{Label: job.label, RunAtLoad: job.onLoad, Command: consent.Require}
	var def struct {
		Label, Program, StandardErrorPath, StandardOutPath string
		ProgramArguments                                   []string
		RunAtLoad                                          bool
		StartInterval                                      int
	}
	if decodeTransfer(job.definition, &def) != nil || job.program != systemPython || len(def.ProgramArguments) != 2 || def.ProgramArguments[0] != systemPython || !filepath.IsAbs(job.script) || filepath.Clean(job.script) != job.script || def.StartInterval <= 0 {
		return s, errors.New("select a scheduled /usr/bin/python3 script without extra arguments or settings")
	}
	main, err := filepath.Rel(paths.Home, job.script)
	if err != nil {
		return s, err
	}
	s.Script = &scheduledScript{Interval: def.StartInterval}
	for _, rel := range []string{main, consent.Hook} {
		if rel == "" {
			continue
		}
		if !scriptPath(rel) {
			return s, errors.New("select a .py file inside your home directory")
		}
		data, err := readServiceFile(paths.Home, rel, maxScriptSize)
		if err != nil {
			return s, fmt.Errorf("check ~/%s: %w", terminalText(rel), err)
		}
		s.Script.Files = append(s.Script.Files, scriptFile{rel, data})
	}
	if !s.Script.valid() {
		return s, errors.New("expected distinct UTF-8 Python files and a valid schedule")
	}
	if s.Command != "" {
		name, _ := findCommandOwner(state, s.Command)
		s.Output = state.Packages[name].Output
		if err := s.checkCommand(paths, state); err != nil {
			return s, fmt.Errorf("check %s with mug doctor: %w", s.Command, err)
		}
	}
	if !s.valid() {
		return s, errors.New("expected distinct UTF-8 Python files and a valid schedule")
	}
	if consent.Script != "" && s.Script.hash() != consent.Script {
		return s, errors.New("script contents changed")
	}
	return s, nil
}

func importServiceInputs(args []string) int {
	var label string
	var c serviceConsent
	var script, project, apply bool
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--script" && !script:
			script = true
		case a == "--project-job" && !project:
			project = true
		case a == "--apply" && !apply:
			apply = true
		case a == "--hook" && c.Hook == "" && i+1 < len(args) && filepath.IsAbs(args[i+1]):
			i++
			c.Hook = args[i]
		case a == "--require" && c.Require == "" && i+1 < len(args) && validCommand(args[i+1]):
			i++
			c.Require = args[i]
		case label == "" && validServiceLabel(a) && !strings.HasPrefix(a, "-"):
			label = a
		default:
			return console.UsageError(serviceHelp)
		}
	}
	if label == "" || script == project || project && (c.Hook != "" || c.Require != "") {
		return console.UsageError(serviceHelp)
	}
	if err := selectServiceInputs(label, c, project, apply); err != nil {
		console.Error("LaunchAgent", err)
		return 1
	}
	return 0
}

func selectServiceInputs(label string, c serviceConsent, project, apply bool) error {
	paths, err := declarationPaths(!apply)
	if err != nil {
		return err
	}
	if c.Hook != "" {
		c.Hook, err = filepath.Rel(paths.Home, c.Hook)
		if err != nil {
			return err
		}
	}
	job, err := inspectService(paths.Home, label)
	if err != nil {
		return err
	}
	state, err := loadState(paths)
	if err != nil {
		return err
	}
	var s transferService
	if project {
		s, err = projectService(paths, state, job, "")
	} else {
		s, err = scriptService(paths, state, job, c)
	}
	if err != nil {
		return err
	}
	fmt.Println("Include with --include-services:", label)
	if project {
		s.Project.describe(os.Stdout, s.Command)
	} else {
		s.Script.describe(os.Stdout)
	}
	if s.Command != "" {
		fmt.Println("  Required command:", s.Command)
	}
	if !apply {
		fmt.Println("Preview only. Add --apply to record this selection.")
		return nil
	}
	next, err := s.declare(paths.config, job.digest)
	if err != nil {
		return err
	}
	unlock, err := lockUser(paths)
	if err != nil {
		return err
	}
	defer unlock()
	return writeConfig(paths, paths.config.raw, next.raw)
}

// Each publication is exclusive. On failure keep any user-edited files.
func saveServiceFiles(paths userPaths, files []scriptFile, next *userConfig) error {
	var err error
	saved := 0
	for _, f := range files {
		if err = userdir.EnsureChain(paths.Home, filepath.Dir(f.Path), 0700); err != nil {
			break
		}
		// Check ownership and write permissions again after directory creation.
		if err = missingDestination(paths.Home, f.Path); err != nil {
			break
		}
		if err = publishTransferFile(f.Path, f.Data); err != nil {
			break
		}
		saved++
	}
	if err == nil {
		err = writeConfig(paths, paths.config.raw, next.raw)
	}
	if err != nil {
		for i := saved - 1; i >= 0; i-- {
			err = errors.Join(err, removeNewFile(files[i].Path, files[i].Data))
		}
	}
	return err
}

func (c serviceConsent) resolve(paths userPaths, state lockState, job userService) (transferService, error) {
	var s transferService
	var err error
	if c.Project != "" {
		s, err = projectService(paths, state, job, c.Project)
	} else {
		s, err = scriptService(paths, state, job, c)
	}
	if err != nil {
		return s, fmt.Errorf("%w. Review %s", err, c.review(job.label))
	}
	return s, nil
}

// Verify ancestors from the home down, and inspect the descriptor we read.
func readServiceFile(home, rel string, limit int64) ([]byte, error) {
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return nil, errors.New("expected a file in your home")
	}
	dir := home
	parts := strings.Split(rel, "/")
	for _, name := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, name)
		if userdir.VerifyDirectory(dir, false) != nil {
			return nil, errors.New("restore the containing directory and check ownership and permissions")
		}
	}
	path := filepath.Join(home, rel)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.New("restore the missing file or check its permissions")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || userdir.VerifyFileOwner(st, path) != nil {
		return nil, errors.New("check file ownership and permissions")
	}
	if st.Size() > limit {
		return nil, errors.New("file exceeds the transfer limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != st.Size() {
		return nil, errors.New("file changed or could not be read")
	}
	return data, nil
}

func serviceInputCheck(paths userPaths, cfg *userConfig) func(userService) string {
	var state lockState
	var stateErr error
	if len(cfg.serviceInputs) > 0 {
		state, stateErr = loadState(paths)
	}
	return func(job userService) string {
		c, selected := cfg.serviceInputs[job.label]
		if cfg.services[job.label] != job.digest {
			return "Review with " + c.review(job.label)
		}
		if job.missingProgram {
			return job.retryHint(paths.Home)
		}
		if !selected {
			return ""
		}
		if stateErr != nil {
			return "Cannot verify required commands. Check mug doctor."
		}
		if _, err := c.resolve(paths, state, job); err != nil {
			return err.Error()
		}
		return ""
	}
}

func (c serviceConsent) review(label string) string {
	command := "mug service import " + label
	if c.Project != "" {
		return command + " --project-job"
	}
	if c.Script != "" {
		command += " --script"
		if c.Hook != "" {
			command += " --hook \"$HOME\"/'" + strings.ReplaceAll(c.Hook, "'", "'\"'\"'") + "'"
		}
		if c.Require != "" {
			command += " --require " + c.Require
		}
	}
	return command
}
