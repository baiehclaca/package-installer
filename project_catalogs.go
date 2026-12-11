package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var npmName = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)
var pypiName = regexp.MustCompile(`^[a-zA-Z0-9]+(?:[._-]+[a-zA-Z0-9]+)*$`)
var pypiSeparator = regexp.MustCompile(`[._-]+`)
var crateName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)
var composerName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*/[a-z0-9][a-z0-9._-]*$`)

type project struct {
	catalog string
	file    string
}

func (i installer) projectCatalogs(dir string) ([]catalog, error) {
	home, _ := os.UserHomeDir()
	for dir != home {
		var sources []catalog
		for _, project := range []project{
			{catalog: "npm", file: "package.json"},
			{catalog: "pypi", file: "pyproject.toml"},
			{catalog: "cargo", file: "Cargo.toml"},
			{catalog: "go", file: "go.mod"},
			{catalog: "rubygems", file: "Gemfile"},
			{catalog: "composer", file: "composer.json"},
		} {
			info, err := os.Stat(filepath.Join(dir, project.file))
			switch {
			case err == nil && info.Mode().IsRegular():
				sources = append(sources, catalog{name: project.catalog, find: i.projectFinder(project.catalog, dir, nil)})
			case err != nil && !errors.Is(err, os.ErrNotExist):
				return nil, err
			}
		}

		dotnetProjects, err := filepath.Glob(filepath.Join(dir, "*.csproj"))
		if err != nil {
			return nil, err
		}
		if len(dotnetProjects) > 0 {
			sources = append(sources, catalog{name: "nuget", find: i.projectFinder("nuget", dir, dotnetProjects)})
		}
		parent := filepath.Dir(dir)
		if len(sources) > 0 || parent == dir {
			return sources, nil
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return nil, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		dir = parent
	}
	return nil, nil
}

func (i installer) projectFinder(source, dir string, projects []string) func(context.Context, string) (candidate, error) {
	return func(ctx context.Context, name string) (candidate, error) {
		match := candidate{source: source, label: name, install: command{dir: dir}}
		var endpoint string
		switch source {
		case "npm":
			if !npmName.MatchString(name) {
				return candidate{}, errMissing
			}
			manager, err := javascriptManager(dir)
			if err != nil {
				return candidate{}, err
			}
			if manager == "npm" {
				match.install.tool, match.install.args = "npm", []string{"install", "--fetch-retries=3", "--", name}
				match.bootstrap = platformTool("node", "npm", "OpenJS.NodeJS.LTS")
				if i.available("npm") {
					return match, i.npmLookup(ctx, dir, name)
				}
			} else {
				match.install.tool, match.install.args = manager, []string{"add", name}
			}
			endpoint = "https://registry.npmjs.org/" + url.PathEscape(name)
		case "pypi":
			if !pypiName.MatchString(name) {
				return candidate{}, errMissing
			}
			normalized := pypiSeparator.ReplaceAllString(strings.ToLower(name), "-")
			endpoint = "https://pypi.org/simple/" + normalized + "/"
			match.install.tool, match.install.args = "uv", []string{"add", "--", name}
			match.bootstrap = platformTool("uv", "uv", "astral-sh.uv")
		case "cargo":
			if !crateName.MatchString(name) {
				return candidate{}, errMissing
			}
			endpoint = "https://crates.io/api/v1/crates/" + name
			match.install.tool, match.install.args = "cargo", []string{"add", "--", name}
			match.bootstrap = platformTool("rust", "cargo", "")
		case "go":
			first, _, path := strings.Cut(name, "/")
			if !path || !strings.Contains(first, ".") || strings.ContainsAny(name, "@+") {
				return candidate{}, errMissing
			}
			endpoint = "https://proxy.golang.org/" + escapeModule(name) + "/@latest"
			match.install.tool, match.install.args = "go", []string{"get", name}
			match.bootstrap = platformTool("go", "golang", "GoLang.Go")
		case "rubygems":
			if !pypiName.MatchString(name) {
				return candidate{}, errMissing
			}
			endpoint = "https://rubygems.org/api/v1/gems/" + name + ".json"
			match.install.tool, match.install.args = "bundle", []string{"add", name}
			match.bootstrap = platformTool("ruby", "ruby-bundler", "")
		case "composer":
			if !composerName.MatchString(name) {
				return candidate{}, errMissing
			}
			endpoint = "https://packagist.org/packages/" + name + ".json"
			match.install.tool, match.install.args = "composer", []string{"require", "--no-interaction", name}
			match.bootstrap = platformTool("composer", "composer", "")
		case "nuget":
			if !pypiName.MatchString(name) {
				return candidate{}, errMissing
			}
			endpoint = "https://api.nuget.org/v3-flatcontainer/" + strings.ToLower(name) + "/index.json"
			match.install.tool = "dotnet"
		}

		if err := i.registryLookup(ctx, endpoint); err != nil {
			return candidate{}, err
		}
		if source == "nuget" {
			if len(projects) != 1 {
				return candidate{}, errors.New("multiple .csproj files in this directory")
			}
			match.install.args = []string{"add", projects[0], "package", name}
		}
		return match, nil
	}
}

func (i installer) npmLookup(ctx context.Context, dir, name string) error {
	out, err := i.output(ctx, command{tool: "npm", args: []string{
		"view", "--json", "--fetch-retries=1", "--fetch-retry-mintimeout=300", "--", name, "name",
	}, dir: dir})
	if err != nil {
		var failure struct {
			Error struct{ Code string }
		}
		if json.Unmarshal(out, &failure) == nil && failure.Error.Code == "E404" {
			return errMissing
		}
		return fmt.Errorf("npm lookup failed: %w", err)
	}
	var actual string
	if json.Unmarshal(out, &actual) != nil || actual != name {
		return errMissing
	}
	return nil
}

func javascriptManager(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "", err
	}
	var manifest struct {
		PackageManager string
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("read package.json: %w", err)
	}
	if manifest.PackageManager != "" {
		manager, _, _ := strings.Cut(manifest.PackageManager, "@")
		switch manager {
		case "npm", "pnpm", "yarn", "bun":
			return manager, nil
		default:
			return "", fmt.Errorf("unsupported JavaScript package manager %q", manager)
		}
	}
	var detected string
	for _, lock := range []struct{ file, manager string }{
		{"package-lock.json", "npm"}, {"npm-shrinkwrap.json", "npm"}, {"pnpm-lock.yaml", "pnpm"},
		{"yarn.lock", "yarn"}, {"bun.lock", "bun"}, {"bun.lockb", "bun"},
	} {
		_, err := os.Stat(filepath.Join(dir, lock.file))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if detected != "" && detected != lock.manager {
			return "", errors.New("multiple JavaScript lockfiles. Set packageManager in package.json")
		}
		detected = lock.manager
	}
	if detected != "" {
		return detected, nil
	}
	return "npm", nil
}

func platformTool(mac, linux, windows string) string {
	switch runtime.GOOS {
	case "darwin":
		return mac
	case "linux":
		return linux
	case "windows":
		return windows
	default:
		return ""
	}
}

func escapeModule(name string) string {
	var escaped strings.Builder
	for _, letter := range name {
		if letter >= 'A' && letter <= 'Z' {
			escaped.WriteByte('!')
			letter += 'a' - 'A'
		}
		escaped.WriteRune(letter)
	}
	return escaped.String()
}
