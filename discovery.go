package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"
)

func appNameKey(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '-' || r == '_' {
			return -1
		}
		return unicode.ToLower(r)
	}, name)
}

func (i installer) brewDisplayName(ctx context.Context, name string) (string, error) {
	body, err := i.openCatalog(ctx, http.MethodGet, "https://formulae.brew.sh/api/cask.json", nil)
	if err != nil {
		return "", err
	}
	defer body.Close()

	decoder := json.NewDecoder(io.LimitReader(body, 64<<20))
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return "", fmt.Errorf("invalid Homebrew cask catalog")
	}
	key := appNameKey(name)
	var match string
	for decoder.More() {
		var cask struct {
			Token    string   `json:"token"`
			Names    []string `json:"name"`
			Disabled bool     `json:"disabled"`
		}
		if err := decoder.Decode(&cask); err != nil {
			return "", fmt.Errorf("read Homebrew cask: %w", err)
		}
		if !cask.Disabled && brewName.MatchString(cask.Token) {
			for _, title := range cask.Names {
				if appNameKey(title) != key {
					continue
				}
				if match != "" && match != cask.Token {
					return "", fmt.Errorf("%w for %q: %s and %s", errAmbiguous, name, match, cask.Token)
				}
				match = cask.Token
			}
		}
	}
	if _, err := decoder.Token(); err != nil {
		return "", fmt.Errorf("read Homebrew cask catalog: %w", err)
	}
	if match == "" {
		return "", errMissing
	}
	return match, nil
}

func (i installer) discoveryCatalogs(platform, arch string) []catalog {
	if platform != "linux" {
		return nil
	}
	var architecture string
	switch arch {
	case "amd64":
		architecture = "x86_64"
	case "arm64":
		architecture = "aarch64"
	default:
		return nil
	}
	return []catalog{{name: "flathub", find: i.flathubCatalog(architecture)}}
}

func (i installer) flathubCatalog(arch string) func(context.Context, string) (candidate, error) {
	return func(ctx context.Context, name string) (candidate, error) {
		if !displayName.MatchString(name) {
			return candidate{}, errMissing
		}
		data, err := json.Marshal(struct {
			Query       string `json:"query"`
			HitsPerPage int    `json:"hits_per_page"`
		}{Query: name, HitsPerPage: 50})
		if err != nil {
			return candidate{}, err
		}
		body, err := i.openCatalog(ctx, http.MethodPost, "https://flathub.org/api/v2/search", data)
		if err != nil {
			return candidate{}, err
		}
		defer body.Close()

		var result struct {
			Hits []struct {
				ID       string   `json:"app_id"`
				Title    string   `json:"name"`
				Arches   []string `json:"arches"`
				Verified bool     `json:"verification_verified"`
			}
		}
		if err := json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(&result); err != nil {
			return candidate{}, fmt.Errorf("read Flathub catalog: %w", err)
		}
		var titles []string
		key := appNameKey(name)
		for _, hit := range result.Hits {
			if !simpleName.MatchString(hit.ID) || strings.Count(hit.ID, ".") < 2 || !slices.Contains(hit.Arches, arch) {
				continue
			}
			if strings.EqualFold(hit.ID, name) {
				return flathubCandidate(hit.ID), nil
			}
			if hit.Verified && appNameKey(hit.Title) == key {
				titles = append(titles, hit.ID)
			}
		}
		switch len(titles) {
		case 0:
			return candidate{}, errMissing
		case 1:
			return flathubCandidate(titles[0]), nil
		default:
			return candidate{}, fmt.Errorf("%w for %q. Use a Flathub application ID such as %s", errAmbiguous, name, titles[0])
		}
	}
}

func flathubCandidate(id string) candidate {
	return candidate{
		source: "flathub", label: id, bootstrap: "flatpak",
		install: command{tool: "flatpak", args: []string{
			"install", "--user", "--noninteractive", "--from", "https://dl.flathub.org/repo/appstream/" + id + ".flatpakref",
		}},
		installed: &command{tool: "flatpak", args: []string{"info", "--user", "--show-ref", id}},
	}
}
