package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"
)

var errMissing = errors.New("no exact match")
var errAmbiguous = errors.New("multiple exact matches")

type candidate struct {
	source      string
	label       string
	install     command
	bootstrap   string
	installed   *command
	downloadURL string
}

type catalog struct {
	name string
	find func(context.Context, string) (candidate, error)
}

func (i installer) resolve(ctx context.Context, req request, dir string) (candidate, error) {
	return i.resolveForPlatform(ctx, req, dir, runtime.GOOS, runtime.GOARCH)
}

func (i installer) resolveForPlatform(ctx context.Context, req request, dir, platform, arch string) (candidate, error) {
	systems := append(i.systemCatalogs(platform), i.discoveryCatalogs(platform, arch)...)
	if req.source == "" && isChrome(req.name) {
		return i.chromePackage(ctx, platform, arch, systems)
	}
	for _, source := range systems {
		if source.name == req.source {
			match, err := source.find(ctx, req.name)
			if err != nil {
				return candidate{}, fmt.Errorf("%s: %w", source.name, err)
			}
			return match, nil
		}
	}
	projects, err := i.projectCatalogs(dir)
	if err != nil {
		return candidate{}, err
	}
	if req.source != "" {
		for _, source := range projects {
			if source.name == req.source {
				match, err := source.find(ctx, req.name)
				if err != nil {
					return candidate{}, fmt.Errorf("%s: %w", source.name, err)
				}
				return match, nil
			}
		}
		return candidate{}, fmt.Errorf("catalog %q is unavailable here", req.source)
	}

	var matches []candidate
	for _, source := range projects {
		match, err := source.find(ctx, req.name)
		if errors.Is(err, errMissing) {
			continue
		}
		if err != nil {
			return candidate{}, fmt.Errorf("%s: %w", source.name, err)
		}
		matches = append(matches, match)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		options := make([]string, 0, len(matches))
		for _, match := range matches {
			options = append(options, "install "+match.source+":"+req.name)
		}
		return candidate{}, fmt.Errorf("%s matches multiple project catalogs. Use %s", req.name, strings.Join(options, " or "))
	}

	return firstMatch(ctx, req.name, systems)
}

func firstMatch(ctx context.Context, name string, sources []catalog) (candidate, error) {
	var failures []error
	for _, source := range sources {
		match, err := source.find(ctx, name)
		if err == nil {
			return match, nil
		}
		if errors.Is(err, errAmbiguous) {
			return candidate{}, fmt.Errorf("%s: %w", source.name, err)
		}
		if !errors.Is(err, errMissing) {
			failures = append(failures, fmt.Errorf("%s: %w", source.name, err))
		}
	}
	if len(failures) > 0 {
		return candidate{}, fmt.Errorf("could not resolve %q: %w", name, errors.Join(failures...))
	}
	if len(sources) == 0 {
		return candidate{}, errors.New("no supported package manager is available")
	}
	return candidate{}, fmt.Errorf("no exact match for %q in available catalogs", name)
}

func (i installer) installPackage(ctx context.Context, selected candidate) error {
	if selected.bootstrap != "" && !i.available(selected.install.tool) {
		tool, err := firstMatch(ctx, selected.bootstrap, i.systemCatalogs(runtime.GOOS))
		if err != nil {
			return fmt.Errorf("%s is required to install %s: %w", selected.install.tool, selected.label, err)
		}
		if err := i.run(ctx, tool); err != nil {
			return err
		}
	}
	if !i.available(selected.install.tool) {
		return fmt.Errorf("%s is unavailable in this shell", selected.install.tool)
	}
	return i.run(ctx, selected)
}

func (i installer) registryLookup(ctx context.Context, endpoint string) error {
	body, err := i.openCatalog(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	defer body.Close()
	io.Copy(io.Discard, io.LimitReader(body, 4096))
	return nil
}

func (i installer) openCatalog(ctx context.Context, method, endpoint string, data []byte) (io.ReadCloser, error) {
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "package-installer/0.1")
		if len(data) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		response, err := i.client.Do(req)
		if err == nil {
			if response.StatusCode == http.StatusOK {
				return response.Body, nil
			}
			io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
			response.Body.Close()
			if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
				return nil, errMissing
			}
			err = fmt.Errorf("catalog returned HTTP %d", response.StatusCode)
			if response.StatusCode < 500 && response.StatusCode != http.StatusTooManyRequests {
				return nil, err
			}
		}
		if attempt == 2 {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 250 * time.Millisecond):
		}
	}
	return nil, errors.New("catalog unavailable")
}
