package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestChromeResolvesBeforeProjectCatalogs(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "package.json"), "{}")
	ctx := context.Background()

	t.Run("macOS", func(t *testing.T) {
		i := installer{lookup: availableTools("brew"), client: &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != "https://formulae.brew.sh/api/cask/google-chrome.json" {
				t.Fatalf("unexpected lookup %s", req.URL)
			}
			return catalogResponse(http.StatusOK, "{}"), nil
		})}}
		match, err := i.resolveForPlatform(ctx, request{name: "chrome"}, dir, "darwin", "arm64")
		if err != nil || match.source != "cask" || !reflect.DeepEqual(match.install.args, []string{"install", "--cask", "google-chrome"}) {
			t.Fatalf("Chrome match = %+v, %v", match, err)
		}
	})

	t.Run("Windows", func(t *testing.T) {
		i := installer{lookup: availableTools("winget"), output: func(_ context.Context, call command) ([]byte, error) {
			want := []string{"show", "--disable-interactivity", "--source", "winget", "--exact", "--id", "Google.Chrome"}
			if call.tool != "winget" || !reflect.DeepEqual(call.args, want) {
				t.Fatalf("unexpected lookup %+v", call)
			}
			return nil, nil
		}}
		match, err := i.resolveForPlatform(ctx, request{name: "Google Chrome"}, dir, "windows", "amd64")
		if err != nil || match.source != "winget" || match.install.args[len(match.install.args)-1] != "Google.Chrome" {
			t.Fatalf("Chrome match = %+v, %v", match, err)
		}
	})

	for _, test := range []struct{ tool, arch, filename string }{
		{"apt-get", "amd64", "google-chrome-stable_current_amd64.deb"},
		{"apt-get", "arm64", "google-chrome-stable_current_arm64.deb"},
		{"dnf", "amd64", "google-chrome-stable_current_x86_64.rpm"},
		{"zypper", "arm64", "google-chrome-stable_current_aarch64.rpm"},
	} {
		t.Run(test.tool+"/"+test.arch, func(t *testing.T) {
			i := installer{lookup: availableTools(test.tool)}
			match, err := i.resolveForPlatform(ctx, request{name: "chrome"}, dir, "linux", test.arch)
			expected := "https://dl.google.com/linux/direct/" + test.filename
			if err != nil || match.source != "Google" || match.downloadURL != expected {
				t.Fatalf("Chrome match = %+v, %v; want %s", match, err, expected)
			}
		})
	}
}

func TestBrewDiscoversLiveDisplayName(t *testing.T) {
	i := installer{client: &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/cask/sample-app.json":
			return catalogResponse(http.StatusNotFound, ""), nil
		case "/api/cask.json":
			return catalogResponse(http.StatusOK, `[
				{"token":"sample-nightly","name":["Sample App"],"disabled":true},
				{"token":"sample-stable","name":["Sample App"]},
				{"token":"other-package","name":["Sample App Helper"]}
			]`), nil
		default:
			t.Fatalf("unexpected request %s", req.URL)
			return nil, nil
		}
	})}}
	match, err := i.brewCatalog("cask", "cask")(context.Background(), "Sample App")
	if err != nil || match.label != "sample-stable" {
		t.Fatalf("cask match = %+v, %v", match, err)
	}
}

func TestFlathubDiscoversVerifiedNameAndSupportsExactID(t *testing.T) {
	i := installer{client: &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.String() != "https://flathub.org/api/v2/search" {
			t.Fatalf("unexpected query %s %s", req.Method, req.URL)
		}
		return catalogResponse(http.StatusOK, `{"hits":[
			{"app_id":"org.example.Unverified","name":"Sample App","verification_verified":false,"arches":["aarch64"]},
			{"app_id":"org.example.WrongArch","name":"Sample App","verification_verified":true,"arches":["x86_64"]},
			{"app_id":"org.example.Verified","name":"Sample App","verification_verified":true,"arches":["aarch64"]},
			{"app_id":"org.example.Helper","name":"Sample App Helper","verification_verified":true,"arches":["aarch64"]}
		]}`), nil
	})}}
	find := i.flathubCatalog("aarch64")
	for name, id := range map[string]string{
		"sample-app": "org.example.Verified", "org.example.Unverified": "org.example.Unverified",
	} {
		match, err := find(context.Background(), name)
		if err != nil || match.label != id || match.bootstrap != "flatpak" {
			t.Fatalf("Flathub match for %s = %+v, %v", name, match, err)
		}
		if args := match.install.args; args[len(args)-1] != "https://dl.flathub.org/repo/appstream/"+id+".flatpakref" {
			t.Fatalf("unexpected Flathub install args %v", args)
		}
	}
}

func TestPublisherArtifactIsAvailableToInstallerAndCleanedUp(t *testing.T) {
	var path string
	var progress bytes.Buffer
	i := installer{
		client: &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host != googleDownloads {
				t.Fatalf("unexpected download %s", req.URL)
			}
			return catalogResponse(http.StatusOK, "!<arch>\nfixture"), nil
		})},
		output: func(_ context.Context, _ command) ([]byte, error) {
			return []byte("APT already has metadata"), nil
		},
		execute: func(_ context.Context, call command) error {
			path = call.args[len(call.args)-1]
			if data, err := os.ReadFile(path); err != nil || string(data) != "!<arch>\nfixture" {
				t.Fatalf("downloaded file = %q, %v", data, err)
			}
			return nil
		},
		progress: &progress,
	}
	match := candidate{source: "Google", label: "Google Chrome", install: command{tool: "apt-get"},
		downloadURL: "https://dl.google.com/linux/direct/google-chrome-stable_current_arm64.deb"}
	if err := i.run(context.Background(), match); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("package still present after install: %v", err)
	}
}

func availableTools(tools ...string) func(string) (string, error) {
	return func(name string) (string, error) {
		for _, tool := range tools {
			if tool == name {
				return tool, nil
			}
		}
		return "", os.ErrNotExist
	}
}

func catalogResponse(status int, content string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(content))}
}
