package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParseRequest(t *testing.T) {
	for _, test := range []struct {
		input string
		want  request
	}{
		{"chrome", request{name: "chrome"}},
		{"Google Chrome", request{name: "Google Chrome"}},
		{"npm:@types/node", request{source: "npm", name: "@types/node"}},
		{"brew:python@3.12", request{source: "brew", name: "python@3.12"}},
		{"golang.org/x/text", request{name: "golang.org/x/text"}},
	} {
		got, err := parseRequest([]string{test.input})
		if err != nil || got != test.want {
			t.Errorf("parse %q = %+v, %v; want %+v", test.input, got, err, test.want)
		}
	}
	for _, invalid := range []string{
		"/chrome/", "--help", "..", "/etc/passwd", "x/../y", ":firefox", "npm:",
		"npm:--global", "npm:https://example.org/x/", "node;echo",
	} {
		if _, err := parseRequest([]string{invalid}); err == nil {
			t.Errorf("accepted invalid request %q", invalid)
		}
	}
}

func TestRegistryRetriesTemporaryFailure(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	i := installer{client: server.Client()}
	if err := i.registryLookup(context.Background(), server.URL); err != nil {
		t.Fatalf("registry lookup: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("registry attempts = %d, want 3", calls.Load())
	}
}

func TestFirstMatchKeepsCatalogOrder(t *testing.T) {
	calls := []string{}
	sources := []catalog{
		{name: "one", find: func(_ context.Context, name string) (candidate, error) {
			calls = append(calls, "one:"+name)
			return candidate{}, errMissing
		}},
		{name: "two", find: func(_ context.Context, name string) (candidate, error) {
			calls = append(calls, "two:"+name)
			return candidate{source: "two"}, nil
		}},
		{name: "three", find: func(_ context.Context, name string) (candidate, error) {
			t.Fatal("looked up a package after finding an exact match")
			return candidate{}, errMissing
		}},
	}
	match, err := firstMatch(context.Background(), "firefox", sources)
	if err != nil || match.source != "two" || !reflect.DeepEqual(calls, []string{"one:firefox", "two:firefox"}) {
		t.Fatalf("match = %+v, %v; calls = %v", match, err, calls)
	}
	sources[0].find = func(context.Context, string) (candidate, error) {
		return candidate{}, errAmbiguous
	}
	if _, err := firstMatch(context.Background(), "firefox", sources); !errors.Is(err, errAmbiguous) {
		t.Fatalf("ambiguity should stop lookup, got %v", err)
	}
}

func TestSystemCatalogs(t *testing.T) {
	i := installer{lookup: func(tool string) (string, error) { return tool, nil }}
	for _, test := range []struct {
		os   string
		want []string
	}{
		{"darwin", []string{"brew", "cask", "macports"}},
		{"windows", []string{"winget", "msstore", "choco"}},
		{"linux", []string{"apt", "dnf", "pacman", "zypper", "apk", "flatpak", "snap", "brew"}},
	} {
		var got []string
		for _, source := range i.systemCatalogs(test.os) {
			got = append(got, source.name)
		}
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s catalogs = %v, want %v", test.os, got, test.want)
		}
	}
}

func TestAptPinsExactCandidate(t *testing.T) {
	i := installer{output: func(_ context.Context, c command) ([]byte, error) {
		if c.tool != "apt-cache" || !reflect.DeepEqual(c.args, []string{"policy", "--", "g++"}) {
			t.Fatalf("unexpected apt query: %+v", c)
		}
		return []byte("g++:\n  Installed: (none)\n  Candidate: 4:14.2.0-1\n"), nil
	}}
	match, err := i.aptPackage(context.Background(), "g++")
	if err != nil {
		t.Fatal(err)
	}
	args := match.install.args
	if args[len(args)-1] != "g++=4:14.2.0-1" {
		t.Fatalf("apt install args = %v", args)
	}
}

func TestFlatpakExactTitleAndApplicationID(t *testing.T) {
	i := installer{output: func(_ context.Context, c command) ([]byte, error) {
		if c.args[1] == "--user" {
			return []byte("org.mozilla.Firefox\tFirefox\tflathub\norg.example.FirefoxNightly\tFirefox Nightly\tflathub\n"), nil
		}
		t.Fatal("system install should not be checked after finding a match in the user's catalog")
		return nil, nil
	}}
	match, err := i.flatpakPackage(context.Background(), "firefox")
	if err != nil || match.label != "org.mozilla.Firefox" {
		t.Fatalf("match = %+v, %v", match, err)
	}
	if want := []string{"install", "--user", "--noninteractive", "flathub", "app/org.mozilla.Firefox"}; !reflect.DeepEqual(match.install.args, want) {
		t.Fatalf("install args = %v, want %v", match.install.args, want)
	}
}

func TestProjectUsesExistingJavascriptManager(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "package.json"), "{}")
	writeTestFile(t, filepath.Join(dir, "pnpm-lock.yaml"), "")
	subdir := filepath.Join(dir, "src")
	if err := os.Mkdir(subdir, 0755); err != nil {
		t.Fatal(err)
	}

	var endpoint string
	i := installer{client: &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		endpoint = req.URL.String()
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})}}
	sources, err := i.projectCatalogs(subdir)
	if err != nil || len(sources) != 1 {
		t.Fatalf("project catalogs = %v, %v", sources, err)
	}
	match, err := sources[0].find(context.Background(), "@types/node")
	if err != nil || match.install.tool != "pnpm" || match.install.dir != dir {
		t.Fatalf("match = %+v, %v", match, err)
	}
	if endpoint != "https://registry.npmjs.org/@types%2Fnode" {
		t.Fatalf("registry URL = %q", endpoint)
	}
}

func TestInstallFailureSurfacesCause(t *testing.T) {
	sentinel := errors.New("native installer failed")
	var progress bytes.Buffer
	i := installer{
		progress: &progress,
		output: func(context.Context, command) ([]byte, error) {
			return nil, nil
		},
		execute: func(context.Context, command) error {
			return sentinel
		},
	}
	match := candidate{source: "brew", label: "ripgrep", installed: &command{tool: "brew"}}
	err := i.run(context.Background(), match)
	if !errors.Is(err, sentinel) || strings.Contains(progress.String(), "Installed") || strings.Contains(progress.String(), "already installed") {
		t.Fatalf("install = %v; progress = %q", err, progress.String())
	}
}

func TestProjectDetectionStopsAtHomeDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestFile(t, filepath.Join(home, "package.json"), "{}")
	dir := filepath.Join(home, "workspace")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	sources, err := (installer{}).projectCatalogs(dir)
	if err != nil || len(sources) != 0 {
		t.Fatalf("found home-directory project from workspace: %v, %v", sources, err)
	}
}

func writeTestFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
