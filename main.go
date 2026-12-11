package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const usage = "Usage: install packagename  (or install catalog:packagename)"

var packageName = regexp.MustCompile(`^(?:@?[A-Za-z0-9][A-Za-z0-9._+@-]*)(?:/[A-Za-z0-9][A-Za-z0-9._+@-]*)*$`)
var catalogName = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
var displayName = regexp.MustCompile(`^[\pL\pN][\pL\pM\pN ._+&'-]*$`)

type request struct {
	source string
	name   string
}

func parseRequest(args []string) (request, error) {
	if len(args) != 1 {
		return request{}, errors.New(usage)
	}

	name := args[0]
	source, qualifiedName, qualified := strings.Cut(name, ":")
	if qualified {
		if !catalogName.MatchString(source) {
			return request{}, fmt.Errorf("invalid catalog name %q", source)
		}
		name = qualifiedName
	} else {
		source = ""
	}
	if len(name) > 214 || (!packageName.MatchString(name) && !displayName.MatchString(name)) {
		return request{}, fmt.Errorf("invalid package name %q", name)
	}
	for _, segment := range strings.Split(name, "/") {
		if strings.HasSuffix(segment, ".") {
			return request{}, fmt.Errorf("invalid package name %q", name)
		}
	}
	return request{source: source, name: name}, nil
}

type command struct {
	tool string
	args []string
	dir  string
}

type installer struct {
	client   *http.Client
	lookup   func(string) (string, error)
	output   func(context.Context, command) ([]byte, error)
	execute  func(context.Context, command) error
	progress io.Writer
}

func (i installer) available(tool string) bool {
	_, err := i.lookup(tool)
	return err == nil
}

func (i installer) run(ctx context.Context, selected candidate) error {
	if selected.installed != nil && i.isInstalled(ctx, *selected.installed) {
		fmt.Fprintf(i.progress, "%s is already installed.\n", selected.label)
		return nil
	}
	fmt.Fprintf(i.progress, "Installing %s from %s.\n", selected.label, selected.source)
	if selected.downloadURL != "" {
		if strings.HasSuffix(selected.downloadURL, ".deb") {
			if _, err := i.prepareAptIndexes(ctx); err != nil {
				return err
			}
		}
		path, cleanup, err := i.downloadPackage(ctx, selected.downloadURL)
		if err != nil {
			return fmt.Errorf("download %s: %w", selected.label, err)
		}
		defer cleanup()
		selected.install.args = withName(selected.install.args, path)
	}
	if err := i.execute(ctx, selected.install); err != nil {
		return fmt.Errorf("%s could not install %s: %w", selected.source, selected.label, err)
	}
	fmt.Fprintf(i.progress, "Installed %s.\n", selected.label)
	return nil
}

func (i installer) isInstalled(ctx context.Context, check command) bool {
	output, err := i.output(ctx, check)
	if err != nil {
		return false
	}
	output = bytes.TrimSpace(output)
	if check.tool == "dpkg-query" {
		return string(output) == "installed"
	}
	return len(output) > 0
}

func systemInstaller() installer {
	return installer{
		client: &http.Client{Timeout: 12 * time.Second},
		lookup: findTool,
		output: func(ctx context.Context, call command) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			cmd, err := toolCommand(ctx, call)
			if err != nil {
				return nil, err
			}
			cmd.Env = append(os.Environ(), "LC_ALL=C")
			return cmd.Output()
		},
		execute: func(ctx context.Context, call command) error {
			cmd, err := toolCommand(ctx, call)
			if err != nil {
				return err
			}
			cmd.Stdin = os.Stdin
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if call.tool == "brew" {
				cmd.Env = append(os.Environ(), "HOMEBREW_NO_INSTALL_UPGRADE=1", "HOMEBREW_NO_INSTALL_CLEANUP=1")
			}
			return cmd.Run()
		},
		progress: os.Stdout,
	}
}

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
		fmt.Println(usage)
		return
	}
	err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	req, err := parseRequest(args)
	if err != nil {
		return err
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	i := systemInstaller()
	ctx := context.Background()
	selected, err := i.resolve(ctx, req, dir)
	if err != nil {
		return err
	}
	return i.installPackage(ctx, selected)
}

func exitCode(err error) int {
	var failure *exec.ExitError
	if errors.As(err, &failure) {
		return failure.ExitCode()
	}
	return -1
}
