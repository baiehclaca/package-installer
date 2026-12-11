package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func findTool(name string) (string, error) {
	tool, err := exec.LookPath(name)
	if err == nil {
		return tool, nil
	}

	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		switch name {
		case "brew":
			candidates = []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"}
		case "port":
			candidates = []string{"/opt/local/bin/port"}
		}
	case "linux":
		if name == "brew" {
			candidates = []string{"/home/linuxbrew/.linuxbrew/bin/brew"}
		}
	case "windows":
		switch name {
		case "npm", "node":
			candidates = []string{filepath.Join(os.Getenv("ProgramFiles"), "nodejs", name+windowsSuffix(name))}
		case "go":
			candidates = []string{filepath.Join(os.Getenv("ProgramFiles"), "Go", "bin", "go.exe")}
		case "dotnet":
			candidates = []string{filepath.Join(os.Getenv("ProgramFiles"), "dotnet", "dotnet.exe")}
		}
	}
	for _, candidate := range candidates {
		if filepath.IsAbs(candidate) {
			if info, statErr := os.Stat(candidate); statErr == nil && info.Mode().IsRegular() {
				return candidate, nil
			}
		}
	}
	return "", err
}

func windowsSuffix(name string) string {
	if name == "npm" {
		return ".cmd"
	}
	return ".exe"
}

func toolCommand(ctx context.Context, call command) (*exec.Cmd, error) {
	path, err := findTool(call.tool)
	if err != nil {
		return nil, err
	}

	args := call.args
	if runtime.GOOS == "windows" && call.tool == "npm" && strings.EqualFold(filepath.Ext(path), ".cmd") {
		node, err := findTool("node")
		if err != nil {
			return nil, err
		}
		script := filepath.Join(filepath.Dir(path), "node_modules", "npm", "bin", "npm-cli.js")
		path, args = node, append([]string{script}, args...)
	}

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = call.dir
	return cmd, nil
}

func privileged(tool string, args ...string) command {
	if os.Geteuid() == 0 {
		return command{tool: tool, args: args}
	}
	path, err := findTool(tool)
	if err != nil {
		return command{tool: tool, args: args}
	}
	return command{tool: "sudo", args: append([]string{path}, args...)}
}
