package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nixmug/internal/console"
)

func diagnosePath(paths userPaths, commands []string) error {
	if paths.project != nil {
		return nil // The project bin directory only enters PATH during use.
	}
	var messages []string
	for _, command := range commands {
		inPath, other := pathStatus(paths, command)
		if other != "" {
			if console.Verbose {
				messages = append(messages, fmt.Sprintf("%s: another command is selected first on PATH (%s). Check PATH order", command, other))
			} else {
				messages = append(messages, fmt.Sprintf("%s: this terminal selects a different copy. Check mug doctor %s -v.", command, command))
			}
		} else if !inPath {
			messages = append(messages, fmt.Sprintf("%s: add %s to PATH to use this command.", command, paths.BinDir))
		}
	}
	if len(messages) == 0 {
		return nil
	}
	return errors.New(strings.Join(messages, "\n"))
}

func pathConflict(paths userPaths, command string) string {
	if paths.project != nil {
		return ""
	}
	return firstPathCandidate(paths, command)
}

func pathStatus(paths userPaths, command string) (bool, string) {
	pathDirs := filepath.SplitList(os.Getenv("PATH"))
	binIndex := -1
	for i, dir := range pathDirs {
		if filepath.Clean(dir) == paths.BinDir {
			binIndex = i
			break
		}
	}
	if binIndex < 0 {
		return false, firstPathCandidate(paths, command)
	}
	for _, dir := range pathDirs[:binIndex] {
		if candidate := executableAt(dir, command); candidate != "" {
			return true, candidate
		}
	}
	return true, ""
}

func firstPathCandidate(paths userPaths, command string) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.Clean(dir) == paths.BinDir {
			continue
		}
		if candidate := executableAt(dir, command); candidate != "" {
			return candidate
		}
	}
	return ""
}

func executableAt(dir, command string) string {
	if dir == "" {
		dir = "."
	}
	path := filepath.Join(dir, command)
	info, err := os.Stat(path)
	if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
		return path
	}
	return ""
}

type pathCandidateState uint8

const (
	pathCandidateUnknown pathCandidateState = iota
	pathCandidateNonExecutable
	pathCandidateExecutable
)

type pathCandidate struct {
	path         string
	resolvedPath string
	state        pathCandidateState
	sameAs       int
	selected     bool
	fileInfo     os.FileInfo
}

func pathCandidates(command string) []pathCandidate {
	candidates := make([]pathCandidate, 0)
	selected := false
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		path := filepath.Join(dir, command)
		_, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		candidate := pathCandidate{path: path, state: pathCandidateUnknown, sameAs: -1}
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}

		absolutePath, err := filepath.Abs(path)
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}
		resolvedPath, err := filepath.EvalSymlinks(absolutePath)
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}
		resolvedInfo, err := os.Stat(resolvedPath)
		if err != nil {
			candidates = append(candidates, candidate)
			continue
		}
		candidate.resolvedPath = resolvedPath
		candidate.fileInfo = resolvedInfo
		if !resolvedInfo.Mode().IsRegular() || resolvedInfo.Mode().Perm()&0o111 == 0 {
			candidate.state = pathCandidateNonExecutable
			candidates = append(candidates, candidate)
			continue
		}

		candidate.state = pathCandidateExecutable
		if !selected {
			candidate.selected = true
			selected = true
		}
		for previous := range candidates {
			if candidates[previous].fileInfo != nil && os.SameFile(candidates[previous].fileInfo, resolvedInfo) {
				candidate.sameAs = previous
				break
			}
		}
		candidates = append(candidates, candidate)
	}
	return candidates
}
