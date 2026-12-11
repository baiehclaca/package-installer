package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const googleDownloads = "dl.google.com"

func isChrome(name string) bool {
	switch appNameKey(name) {
	case "chrome", "googlechrome", "google.chrome", "googlechromestable":
		return true
	default:
		return false
	}
}

func (i installer) chromePackage(ctx context.Context, platform, arch string, sources []catalog) (candidate, error) {
	switch platform {
	case "darwin":
		if i.available("brew") {
			return i.brewCatalog("cask", "cask")(ctx, "google-chrome")
		}
	case "windows":
		var chromeSources []catalog
		for _, source := range sources {
			switch source.name {
			case "winget":
				chromeSources = append(chromeSources, source)
			case "choco":
				chromeSources = append(chromeSources, catalog{name: source.name, find: func(ctx context.Context, _ string) (candidate, error) {
					return source.find(ctx, "googlechrome")
				}})
			}
		}
		if len(chromeSources) > 0 {
			return firstMatch(ctx, "Google.Chrome", chromeSources)
		}
	case "linux":
		if match, ok := i.chromeLinuxPackage(arch); ok {
			return match, nil
		}
		for _, source := range sources {
			if source.name == "flathub" {
				return source.find(ctx, "com.google.Chrome")
			}
		}
	}
	return candidate{}, fmt.Errorf("Google Chrome is unavailable with the package managers on %s/%s", platform, arch)
}

func (i installer) chromeLinuxPackage(arch string) (candidate, bool) {
	var rpmArch string
	switch arch {
	case "amd64":
		rpmArch = "x86_64"
	case "arm64":
		rpmArch = "aarch64"
	default:
		return candidate{}, false
	}

	match := candidate{source: "Google", label: "Google Chrome"}
	var filename string
	switch {
	case i.available("apt-get"):
		filename = "google-chrome-stable_current_" + arch + ".deb"
		match.install = privileged("apt-get", "-o", "Acquire::Retries=3", "install", "--yes", "--")
		if i.available("dpkg-query") {
			match.installed = &command{tool: "dpkg-query", args: []string{"-W", "-f=${db:Status-Status}", "google-chrome-stable"}}
		}
	case i.available("dnf"):
		filename = "google-chrome-stable_current_" + rpmArch + ".rpm"
		match.install = privileged("dnf", "-y", "install")
	case i.available("zypper"):
		filename = "google-chrome-stable_current_" + rpmArch + ".rpm"
		match.install = privileged("zypper", "--non-interactive", "install")
	default:
		return candidate{}, false
	}
	if strings.HasSuffix(filename, ".rpm") && i.available("rpm") {
		match.installed = &command{tool: "rpm", args: []string{"-q", "google-chrome-stable"}}
	}
	match.downloadURL = "https://" + googleDownloads + "/linux/direct/" + filename
	return match, true
}

func (i installer) downloadPackage(ctx context.Context, endpoint string) (string, func(), error) {
	target, err := url.Parse(endpoint)
	if err != nil || target.Scheme != "https" || target.Host != googleDownloads {
		return "", nil, fmt.Errorf("invalid package download URL")
	}
	client := *i.client
	client.Timeout = 5 * time.Minute
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.Host != googleDownloads {
			return fmt.Errorf("unexpected package download redirect")
		}
		return nil
	}
	i.client = &client
	body, err := i.openCatalog(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", nil, err
	}
	defer body.Close()

	filename := filepath.Base(target.Path)
	magic := "!<arch>\n"
	if strings.HasSuffix(filename, ".rpm") {
		magic = "\xed\xab\xee\xdb"
	}
	reader := bufio.NewReader(body)
	if header, err := reader.Peek(len(magic)); err != nil || string(header) != magic {
		return "", nil, fmt.Errorf("publisher response is not a package")
	}

	dir, err := os.MkdirTemp("", "package-installer-")
	if err != nil {
		return "", nil, err
	}
	remove := func() { os.RemoveAll(dir) }
	success := false
	defer func() {
		if !success {
			remove()
		}
	}()
	// Package-manager workers may read downloads under a different user.
	if err := os.Chmod(dir, 0755); err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, filename)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return "", nil, err
	}
	const maxPackageSize = 512 << 20
	size, copyErr := io.Copy(file, io.LimitReader(reader, maxPackageSize+1))
	closeErr := file.Close()
	if copyErr != nil {
		return "", nil, copyErr
	}
	if closeErr != nil {
		return "", nil, closeErr
	}
	if size > maxPackageSize {
		return "", nil, fmt.Errorf("package exceeds the download size limit")
	}
	success = true
	return path, remove, nil
}
