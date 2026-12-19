package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectServiceChecksInputsWithoutStarting(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	paths := userPaths{Home: home}
	dir := filepath.Join(home, "work")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(dir, 0700))
	entry := filepath.Join(dir, "launcher")
	must(os.WriteFile(entry, []byte("#!/bin/sh\nexit 1\n"), 0700))
	profile := filepath.Join(dir, "private.yaml")
	must(os.WriteFile(profile, []byte("PRIVATE-CONTENTS"), 0600))
	attrs := map[string]any{
		"ProgramArguments": []string{entry, "run", "--profile-file", filepath.Base(profile)},
		"WorkingDirectory": dir, "RunAtLoad": true, "KeepAlive": true, "ThrottleInterval": 0, "Umask": 63,
		"EnvironmentVariables": map[string]string{"HOME": home, "PATH": "PRIVATE-VALUE"},
	}
	job := userService{label: "example.worker", program: entry, directory: dir, onLoad: true}
	job.definition, err = json.Marshal(attrs)
	must(err)
	s, err := projectService(paths, lockState{}, job, "")
	must(err)
	raw, err := json.Marshal(s)
	must(err)
	if strings.Contains(string(raw), home) || strings.Contains(string(raw), "PRIVATE") || s.Project.Restart != "always" || *s.Project.Mask != 63 {
		t.Fatalf("unsafe settings: %s", raw)
	}
	restored := make(map[string]any)
	s.Project.attributes(restored, paths, "")
	if restored["ThrottleInterval"] != 0 || restored["ProgramArguments"].([]string)[3] != profile {
		t.Fatalf("changed project settings: %v", restored)
	}
	config, err := parseConfig([]byte("[packages]\n"))
	must(err)
	config, err = s.declare(config, digestBytes(job.definition))
	must(err)
	_, err = config.serviceInputs[job.label].resolve(paths, lockState{}, job)
	must(err)
	must(os.Chmod(profile, 0644))
	if _, err := s.Project.inspect(home, ""); err == nil {
		t.Fatal("accepted exposed profile")
	}
	must(os.Chmod(profile, 0600))
	must(os.WriteFile(entry, []byte("other"), 0700))
	if _, err := s.Project.inspect(home, ""); err == nil {
		t.Fatal("accepted replaced launcher")
	}
	if _, err := config.serviceInputs[job.label].resolve(paths, lockState{}, job); err == nil {
		t.Fatal("re-exported changed launcher")
	}
	attrs["ProgramArguments"] = []string{entry, "--token", "PRIVATE"}
	job.definition, err = json.Marshal(attrs)
	must(err)
	if _, err := projectService(paths, lockState{}, job, ""); err == nil {
		t.Fatal("accepted arbitrary arguments")
	}
	s.Project.Profile = "../outside"
	if s.valid() {
		t.Fatal("accepted profile outside the project")
	}
}

func TestProjectServiceRuntimeChecks(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "app")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.js"), []byte("sample"), 0700); err != nil {
		t.Fatal(err)
	}
	p := projectJob{Directory: "app", Entry: "main.js", SHA256: digestBytes([]byte("sample")), Build: true}
	if _, err := p.inspect(home, "node"); err == nil || !strings.Contains(err.Error(), "node_modules") {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "node_modules"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := p.inspect(home, "node"); err == nil || !strings.Contains(err.Error(), "dist") {
		t.Fatal(err)
	}
	p.Build, p.Python = false, true
	if _, err := p.inspect(home, ""); err == nil || !strings.Contains(err.Error(), ".venv") {
		t.Fatal(err)
	}
	python := filepath.Join(dir, ".venv/bin/python")
	if err := os.MkdirAll(filepath.Dir(python), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "missing"), python); err != nil {
		t.Fatal(err)
	}
	s := userService{directory: dir, state: "spawn scheduled", lastExit: 1}
	if !strings.Contains(s.retryHint(home), ".venv/bin/python") {
		t.Fatal("retry without the broken runtime hint")
	}
	s.state = "running"
	if s.retryHint(home) != "" {
		t.Fatal("old exit reported for running service")
	}
}
