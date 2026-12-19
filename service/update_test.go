package service

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestIsNewerVersion(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"1.6.7", "1.6.6", true},
		{"v1.7.0", "1.6.6", true},
		{"1.10.0", "1.9.9", true},
		{"1.6.6", "1.6.6", false},
		{"v1.6.10-multi-node.10", "1.6.10-multi-node.9", true},
		{"v1.6.10-multi-node.1", "1.6.10-multi-node.1", false},
		{"v9.0.0-subtoken.9", "1.6.10-multi-node.1", false},
		{"v1.6.10-multi-node.01", "1.6.10-multi-node.1", false},
		{"1.6.5", "1.6.6", false},
		{"1.6.6.1", "1.6.6", true},
		{"1.6", "1.6.0", false},
		{"1.7.0-beta", "1.6.6", false},
		{"", "1.6.6", false},
		{"1.6.7", "dev", false},
		{"v1.6.8-subtoken.1", "1.6.8", true},
		{"v1.6.8-subtoken.10", "1.6.8-subtoken.9", true},
		{"v1.6.8-subtoken.1", "1.6.8-subtoken.1", false},
		{"v1.6.8-subtoken.99", "1.6.9", false},
		{"v1.6.8-subtoken.0", "1.6.8", false},
	}
	for _, tc := range cases {
		if got := isNewerVersion(tc.latest, tc.current); got != tc.want {
			t.Errorf("isNewerVersion(%q, %q) = %v, want %v", tc.latest, tc.current, got, tc.want)
		}
	}
}

func TestChecksumFor(t *testing.T) {
	sums := "aaa  s-ui-linux-amd64.tar.gz\nBBB *s-ui-linux-arm64.tar.gz\nccc  s-ui-windows-amd64.zip\n"
	if got := checksumFor(sums, "s-ui-linux-amd64.tar.gz"); got != "aaa" {
		t.Errorf("plain entry = %q", got)
	}
	if got := checksumFor(sums, "s-ui-linux-arm64.tar.gz"); got != "bbb" {
		t.Errorf("binary entry = %q", got)
	}
	if got := checksumFor(sums, "s-ui-linux-386.tar.gz"); got != "" {
		t.Errorf("missing entry = %q", got)
	}
}

func TestExtractReleaseIgnoresOtherPaths(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "r.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{
		"s-ui/sui":          "bin",
		"s-ui/s-ui.sh":      "sh",
		"../sui":            "evil",
		"s-ui/../../x":      "evil",
		"other/s-ui.sh":     "evil",
		"s-ui/s-ui.service": "unit",
	} {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	f.Close()

	out := filepath.Join(dir, "out")
	os.Mkdir(out, 0700)
	if err := extractRelease(archive, out); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(out)
	if len(entries) != 3 {
		t.Fatalf("extracted %d files, want 3", len(entries))
	}
	if b, _ := os.ReadFile(filepath.Join(out, "sui")); string(b) != "bin" {
		t.Errorf("sui = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "s-ui.sh")); string(b) != "sh" {
		t.Errorf("s-ui.sh = %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
		t.Error("an entry escaped the destination")
	}
}

func TestReleaseTagPattern(t *testing.T) {
	for tag, want := range map[string]bool{
		"v1.6.8-subtoken.1": true, "v1.6.8-subtoken.10": true, "1.6.8-subtoken.1": false,
		"v1.6.7": false, "v1.7.0-beta": false, "v1.6.8-subtoken.01": false, "v1.6.8-subtoken.1/foo": false, "": false,
	} {
		if got := releaseTagPattern.MatchString(tag); got != want {
			t.Errorf("tag %q: got %v, want %v", tag, got, want)
		}
	}
}

type releaseTestTransport func(*http.Request) (*http.Response, error)

func (f releaseTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestFetchLatestCustomRelease(t *testing.T) {
	const published = "2026-11-26T05:19:31Z"
	type releaseFixture struct {
		githubRelease
		Prerelease bool `json:"prerelease"`
	}
	makeRelease := func(tag string, draft bool, date string) releaseFixture {
		return releaseFixture{githubRelease{TagName: tag, Draft: &draft, PublishedAt: date}, true}
	}
	stockOnly := []releaseFixture{
		makeRelease("v1.6.8", false, published),
		makeRelease("v9.1.0-multi-node.2", false, published),
		makeRelease("v7.0.0-subtoken.10", true, published),
		makeRelease("v8.0.0-subtoken.1", false, ""),
	}
	firstPage := make([]releaseFixture, 100)
	for i := range firstPage {
		firstPage[i] = stockOnly[0]
	}
	firstPage[0] = makeRelease("v1.6.8-subtoken.9", false, published)
	secondPage := append(stockOnly[:len(stockOnly):len(stockOnly)],
		makeRelease("v1.6.7-subtoken.500", false, published),
		makeRelease("v1.6.8-subtoken.10", false, published))
	for _, tt := range []struct {
		name      string
		pages     [][]releaseFixture
		lastCode  int
		tag       string
		wantError bool
	}{
		{name: "ignores ordinary releases and drafts", pages: [][]releaseFixture{stockOnly}},
		{name: "includes prereleases and sorts across pages", pages: [][]releaseFixture{firstPage, secondPage}, tag: "v1.6.8-subtoken.10"},
		{name: "no fallback when the second page fails", pages: [][]releaseFixture{firstPage, {}}, lastCode: http.StatusForbidden, wantError: true},
		{name: "rejects an invalid response", pages: [][]releaseFixture{nil}, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			client := &http.Client{Transport: releaseTestTransport(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.Scheme != "https" || req.URL.Host != "api.github.com" ||
					req.URL.Path != "/repos/alex-huang-real/s-ui/releases" || req.URL.Query().Get("per_page") != "100" ||
					len(tt.pages) < requests || req.URL.Query().Get("page") != strconv.Itoa(requests) {
					t.Fatalf("unexpected request %s", req.URL)
				}
				body, err := json.Marshal(tt.pages[requests-1])
				if err != nil {
					t.Fatal(err)
				}
				code := http.StatusOK
				if requests == len(tt.pages) && tt.lastCode != 0 {
					code = tt.lastCode
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
			})}
			if tt.name == "ignores ordinary releases and drafts" {
				tag, err := fetchLatestRelease(client, "multi-node")
				if err != nil || tag != "v9.1.0-multi-node.2" {
					t.Fatalf("wrong channel: %q %v", tag, err)
				}
				requests = 0
			}
			tag, err := fetchLatestRelease(client, "subtoken")
			if tag != tt.tag || (err != nil) != tt.wantError || requests != len(tt.pages) {
				t.Fatalf("release %q, error %v, requests %d", tag, err, requests)
			}
		})
	}
}

func TestCustomReleaseUpgradeStatus(t *testing.T) {
	for _, tt := range []struct {
		name, tag, current, status, upgradeError string
		lookupError                              error
	}{
		{name: "wrong channel", current: "1.6.10-multi-node.1", tag: "v2.0.0-subtoken.2", status: updateNoRelease, upgradeError: "no published release for the current channel"},
		{name: "same channel", current: "1.6.10-multi-node.1", tag: "v1.6.10-multi-node.2", status: updateAvailable},
		{name: "no release", current: "1.6.8", status: updateNoRelease, upgradeError: "no published release for the current channel"},
		{name: "stock tag", tag: "v1.6.8", current: "1.6.8", status: updateNoRelease, upgradeError: "no published release for the current channel"},
		{name: "lookup error", current: "1.6.8", status: updateCheckFailed, upgradeError: "unable to check", lookupError: errors.New("offline")},
		{name: "up to date", tag: "v1.6.8-subtoken.2", current: "1.6.8-subtoken.2", status: updateCurrent, upgradeError: "already on the latest"},
		{name: "new revision", tag: "v1.6.8-subtoken.2", current: "1.6.8-subtoken.1", status: updateAvailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			info := makeUpdateInfo(tt.current, UpdateSystemd, tt.tag, tt.lookupError)
			if info.Status != tt.status || info.HasUpdate != (tt.status == updateAvailable) {
				t.Fatalf("unexpected update info: %+v", info)
			}
			if info.HasUpdate && info.URL != "https://github.com/alex-huang-real/s-ui/releases/tag/"+tt.tag {
				t.Fatalf("unexpected release URL: %s", info.URL)
			}
			err := info.canUpgrade()
			if tt.upgradeError == "" && err != nil || tt.upgradeError != "" && (err == nil || !strings.Contains(err.Error(), tt.upgradeError)) {
				t.Fatalf("unexpected upgrade error: %v", err)
			}
		})
	}
}

func TestReleaseAssetRedirect(t *testing.T) {
	for url, allowed := range map[string]bool{
		"https://github.com/alex-huang-real/s-ui/releases/download/v1.6.8-subtoken.1/SHA256SUMS": true,
		"https://release-assets.githubusercontent.com/github-production-release-asset/example":   true,
		"https://github.com/alireza0/s-ui/releases/download/v1.6.8/SHA256SUMS":                   false,
		"http://release-assets.githubusercontent.com/example":                                    false,
		"https://example.com/package":                                                            false,
	} {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := releaseAssetRedirect(req, nil) == nil; got != allowed {
			t.Errorf("redirect to %s allowed = %v, want %v", url, got, allowed)
		}
	}
}

func TestCheckManagementScript(t *testing.T) {
	for _, tt := range []struct {
		repo string
		ok   bool
	}{
		{repo: "alex-huang-real/s-ui", ok: true},
		{repo: "alireza0/s-ui", ok: false},
	} {
		filename := filepath.Join(t.TempDir(), "s-ui.sh")
		if err := os.WriteFile(filename, []byte("#!/bin/bash\nreadonly SUI_RELEASE_REPOSITORY='"+tt.repo+"'\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := checkManagementScript(filename); (err == nil) != tt.ok {
			t.Errorf("management script for %s: %v", tt.repo, err)
		}
	}
}
