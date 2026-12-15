package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

const latestNixpkgsRef = "github:NixOS/nixpkgs/nixpkgs-unstable"

func latestRevision() (string, error) {
	cmd := exec.Command("nix", "flake", "metadata", "--json", "--refresh", latestNixpkgsRef)
	cmd.Stderr = os.Stderr
	output, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("nix コマンドが見つかりません: %w", err)
		}
		return "", fmt.Errorf("nix flake metadata に失敗しました: %w", err)
	}

	var metadata struct {
		Locked struct {
			Rev string `json:"rev"`
		} `json:"locked"`
	}
	if err := json.Unmarshal(output, &metadata); err != nil {
		return "", fmt.Errorf("nix flake metadata の JSON を読み取れません: %w", err)
	}
	if !validRevision(metadata.Locked.Rev) {
		return "", fmt.Errorf("nix flake metadata が有効な revision を返しませんでした")
	}
	return metadata.Locked.Rev, nil
}

func buildPackage(name, rev string) error {
	outLink := filepath.Join(".nixbrew", name+"-"+rev)
	cmd := exec.Command("nix", "build", "--out-link", outLink, "github:NixOS/nixpkgs/"+rev+"#"+name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("nix コマンドが見つかりません: %w", err)
		}
		return fmt.Errorf("nix build に失敗しました: %w", err)
	}
	return nil
}

func forgetRoot(name, rev string) error {
	root := filepath.Join(".nixbrew", name+"-"+rev)
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("GC root を確認できません: %w", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("GC root がシンボリックリンクではありません")
	}
	if err := os.Remove(root); err != nil {
		return fmt.Errorf("GC root を削除できません: %w", err)
	}
	return nil
}

func runPackage(name, rev string, args []string) error {
	cmdArgs := []string{"run", "github:NixOS/nixpkgs/" + rev + "#" + name, "--"}
	cmdArgs = append(cmdArgs, args...)
	cmd := exec.Command("nix", cmdArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr
		}
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("nix コマンドが見つかりません: %w", err)
		}
		return fmt.Errorf("nix run に失敗しました: %w", err)
	}
	return nil
}
