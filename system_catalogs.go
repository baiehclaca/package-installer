package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
)

var simpleName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
var brewName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*(?:@[0-9][A-Za-z0-9._-]*)?$`)

func (i installer) systemCatalogs(platform string) []catalog {
	var sources []catalog
	add := func(tool, name string, find func(context.Context, string) (candidate, error)) {
		if i.available(tool) {
			sources = append(sources, catalog{name: name, find: find})
		}
	}
	switch platform {
	case "darwin":
		add("brew", "brew", i.brewCatalog("brew", "formula"))
		add("brew", "cask", i.brewCatalog("cask", "cask"))
		add("port", "macports", i.macPortsPackage)
	case "windows":
		add("winget", "winget", i.wingetCatalog("winget"))
		add("winget", "msstore", i.wingetCatalog("msstore"))
		add("choco", "choco", i.chocolateyPackage)
	case "linux":
		if i.available("apt-get") {
			add("apt-cache", "apt", i.aptPackage)
		}
		add("dnf", "dnf", i.listedPackage("dnf", []string{"-q", "repoquery", "--queryformat", "%{name}"}, []string{"-y", "install"}))
		add("pacman", "pacman", i.statusPackage("pacman", []string{"-Si", "--"}, []string{"-S", "--needed", "--noconfirm", "--"}, "was not found"))
		add("zypper", "zypper", i.statusPackage("zypper", []string{"--non-interactive", "search", "--match-exact", "--type", "package", "--"}, []string{"--non-interactive", "install", "--name", "--"}, "no matching items found"))
		add("apk", "apk", i.listedPackage("apk", []string{"--no-cache", "search", "-x", "-q", "--"}, []string{"--no-cache", "add", "--"}))
		add("flatpak", "flatpak", i.flatpakPackage)
		add("snap", "snap", i.statusPackage("snap", []string{"info"}, []string{"install"}, "no snap found"))
		add("brew", "brew", i.brewCatalog("brew", "formula"))
	}
	return sources
}

func (i installer) brewCatalog(source, kind string) func(context.Context, string) (candidate, error) {
	return func(ctx context.Context, name string) (candidate, error) {
		token := strings.Join(strings.Fields(strings.ToLower(name)), "-")
		err := errMissing
		if brewName.MatchString(token) {
			err = i.registryLookup(ctx, "https://formulae.brew.sh/api/"+kind+"/"+url.PathEscape(token)+".json")
		}
		if kind == "cask" && errors.Is(err, errMissing) && displayName.MatchString(name) {
			token, err = i.brewDisplayName(ctx, name)
		}
		if err != nil {
			return candidate{}, err
		}
		return candidate{
			source: source, label: token,
			install:   command{tool: "brew", args: []string{"install", "--" + kind, token}},
			installed: &command{tool: "brew", args: []string{"list", "--" + kind, "--versions", token}},
		}, nil
	}
}

func (i installer) macPortsPackage(ctx context.Context, name string) (candidate, error) {
	if !simpleName.MatchString(name) {
		return candidate{}, errMissing
	}
	out, err := i.output(ctx, command{tool: "port", args: []string{"search", "--name", "--exact", "--line", name}})
	if err != nil {
		return candidate{}, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[0] == name {
			return candidate{source: "macports", label: name, install: privileged("port", "install", name)}, nil
		}
	}
	return candidate{}, errMissing
}

func (i installer) chocolateyPackage(ctx context.Context, name string) (candidate, error) {
	if !simpleName.MatchString(name) || strings.HasSuffix(strings.ToLower(name), ".config") {
		return candidate{}, errMissing
	}
	out, err := i.output(ctx, command{tool: "choco", args: []string{"search", "--exact", "--limit-output", name}})
	if exitCode(err) == 2 {
		return candidate{}, errMissing
	}
	if err != nil {
		return candidate{}, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		id, _, ok := strings.Cut(line, "|")
		if ok && strings.EqualFold(name, id) {
			return candidate{source: "choco", label: name, install: command{
				tool: "choco", args: []string{"install", "--yes", name},
			}}, nil
		}
	}
	return candidate{}, errMissing
}

const wingetNoMatch = 0x8A150014
const wingetMultipleMatches = 0x8A150016

func (i installer) wingetCatalog(source string) func(context.Context, string) (candidate, error) {
	return func(ctx context.Context, name string) (candidate, error) {
		if !displayName.MatchString(name) {
			return candidate{}, errMissing
		}
		fields := []string{"--name"}
		if simpleName.MatchString(name) {
			fields = []string{"--id", "--moniker", "--name"}
		}
		for _, field := range fields {
			selector := []string{"--source", source, "--exact", field, name}
			query := append([]string{"show", "--disable-interactivity"}, selector...)
			_, err := i.output(ctx, command{tool: "winget", args: query})
			switch {
			case err == nil:
				args := append([]string{"install", "--silent", "--no-upgrade"}, selector...)
				return candidate{source: source, label: name, install: command{tool: "winget", args: args}}, nil
			case uint32(exitCode(err)) == wingetNoMatch:
				continue
			case uint32(exitCode(err)) == wingetMultipleMatches:
				return candidate{}, fmt.Errorf("%w for %q. Use the WinGet package ID", errAmbiguous, name)
			default:
				return candidate{}, fmt.Errorf("WinGet lookup failed: %w", err)
			}
		}
		return candidate{}, errMissing
	}
}

func (i installer) aptPackage(ctx context.Context, name string) (candidate, error) {
	if !simpleName.MatchString(name) {
		return candidate{}, errMissing
	}
	query := command{tool: "apt-cache", args: []string{"policy", "--", name}}
	out, err := i.output(ctx, query)
	if err != nil {
		return candidate{}, err
	}
	version := aptCandidateVersion(out, name)
	if version == "" {
		refreshed, err := i.prepareAptIndexes(ctx)
		if err != nil {
			return candidate{}, err
		}
		if !refreshed {
			return candidate{}, errMissing
		}
		out, err = i.output(ctx, query)
		if err != nil {
			return candidate{}, err
		}
		version = aptCandidateVersion(out, name)
		if version == "" {
			return candidate{}, errMissing
		}
	}
	return candidate{source: "apt", label: name, install: privileged(
		"apt-get", "-o", "Acquire::Retries=3", "install", "--yes", "--", name+"="+version,
	)}, nil
}

func (i installer) prepareAptIndexes(ctx context.Context) (bool, error) {
	indexes, err := i.output(ctx, command{
		tool: "apt-get", args: []string{"indextargets", "--format", "$(FILENAME)", "Created-By: Packages"},
	})
	if err != nil || len(bytes.TrimSpace(indexes)) != 0 {
		return false, err
	}
	fmt.Fprintln(i.progress, "Refreshing APT package metadata.")
	if err := i.execute(ctx, privileged("apt-get", "-o", "Acquire::Retries=3", "update")); err != nil {
		return false, fmt.Errorf("refresh package metadata: %w", err)
	}
	return true, nil
}

func aptCandidateVersion(out []byte, name string) string {
	header, details, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if header != name+":" {
		return ""
	}
	for _, line := range strings.Split(details, "\n") {
		version, ok := strings.CutPrefix(strings.TrimSpace(line), "Candidate: ")
		if ok && version != "(none)" && len(strings.Fields(version)) == 1 {
			return version
		}
	}
	return ""
}

func (i installer) listedPackage(tool string, query, install []string) func(context.Context, string) (candidate, error) {
	return func(ctx context.Context, name string) (candidate, error) {
		if !simpleName.MatchString(name) {
			return candidate{}, errMissing
		}
		out, err := i.output(ctx, command{tool: tool, args: withName(query, name)})
		if tool == "apk" && exitCode(err) == 1 && len(bytes.TrimSpace(out)) == 0 {
			return candidate{}, errMissing
		}
		if err != nil {
			return candidate{}, err
		}
		for _, line := range bytes.Split(out, []byte("\n")) {
			if string(bytes.TrimSpace(line)) == name {
				return candidate{source: tool, label: name, install: privileged(tool, withName(install, name)...)}, nil
			}
		}
		return candidate{}, errMissing
	}
}

func (i installer) statusPackage(tool string, query, install []string, absent string) func(context.Context, string) (candidate, error) {
	return func(ctx context.Context, name string) (candidate, error) {
		if !simpleName.MatchString(name) {
			return candidate{}, errMissing
		}
		out, err := i.output(ctx, command{tool: tool, args: withName(query, name)})
		var message string
		if failure, ok := err.(*exec.ExitError); ok {
			message = string(failure.Stderr)
		}
		if strings.Contains(strings.ToLower(message+string(out)), absent) {
			return candidate{}, errMissing
		}
		if err != nil {
			return candidate{}, err
		}
		return candidate{source: tool, label: name, install: privileged(tool, withName(install, name)...)}, nil
	}
}

func (i installer) flatpakPackage(ctx context.Context, name string) (candidate, error) {
	if !displayName.MatchString(name) {
		return candidate{}, errMissing
	}
	for _, scope := range []string{"--user", "--system"} {
		out, err := i.output(ctx, command{tool: "flatpak", args: []string{
			"search", scope, "--columns=application,name,remotes", name,
		}})
		if err != nil {
			return candidate{}, err
		}
		var match candidate
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Split(line, "\t")
			if len(fields) != 3 {
				continue
			}
			id, title, remotes := fields[0], fields[1], fields[2]
			if !strings.EqualFold(name, id) && !strings.EqualFold(name, title) {
				continue
			}
			if !simpleName.MatchString(id) || !strings.Contains(id, ".") {
				continue
			}
			remote, _, _ := strings.Cut(remotes, ",")
			if !simpleName.MatchString(remote) {
				continue
			}
			if match.label != "" && match.label != id {
				return candidate{}, fmt.Errorf("%w for %q. Use the Flatpak application ID", errAmbiguous, name)
			}
			match = candidate{source: "flatpak", label: id, install: command{
				tool: "flatpak", args: []string{"install", scope, "--noninteractive", remote, "app/" + id},
			}}
		}
		if match.label != "" {
			return match, nil
		}
	}
	return candidate{}, errMissing
}

func withName(args []string, name string) []string {
	return append(append([]string(nil), args...), name)
}
