package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zapstore/zsp/v2/internal/config"
)

func TestNewGitLabNestedProjectPath(t *testing.T) {
	cfg := &config.Config{
		Repository: "https://gitlab.example.com/group/subgroup/project",
	}

	g, err := NewGitLab(cfg)
	if err != nil {
		t.Fatalf("NewGitLab() error = %v", err)
	}

	if g.baseURL != "https://gitlab.example.com" {
		t.Fatalf("baseURL = %q, want %q", g.baseURL, "https://gitlab.example.com")
	}
	if g.projectID != "group%2Fsubgroup%2Fproject" {
		t.Fatalf("projectID = %q, want %q", g.projectID, "group%2Fsubgroup%2Fproject")
	}
}

func TestGitLabFetchUsesMaxReleases(t *testing.T) {
	var gotPage string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/app/releases", func(w http.ResponseWriter, r *http.Request) {
		gotPage = r.URL.Query().Get("per_page")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"tag_name":"v1.0.0","assets":{"links":[{"name":"app.apk","url":"https://example.com/app.apk"}]}}]`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	gitlab := &GitLab{
		baseURL:          srv.URL,
		projectID:        "app",
		numericProjectID: 1,
		client:           srv.Client(),
		maxReleases:      25,
	}
	if _, err := gitlab.FetchLatestRelease(t.Context()); err != nil {
		t.Fatalf("FetchLatestRelease() = %v", err)
	}
	if gotPage != "25" {
		t.Fatalf("per_page = %q, want 25", gotPage)
	}
}

func TestGitLabFetchLatestReleaseSkipsUnchangedRelease(t *testing.T) {
	const body = `[{"tag_name":"v1.0.0","name":"1.0.0","assets":{"links":[{"name":"app.apk","url":"https://example.com/app.apk"}]}}]`
	var conditional atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
			conditional.Add(1)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	gitlab := &GitLab{
		baseURL:          server.URL,
		repoPath:         "group/app",
		projectID:        "app",
		numericProjectID: 1,
		client:           server.Client(),
		cacheDir:         t.TempDir(),
	}

	release, err := gitlab.FetchLatestRelease(t.Context())
	if err != nil {
		t.Fatalf("first FetchLatestRelease() = %v", err)
	}
	if release.Version != "1.0.0" {
		t.Fatalf("version = %q, want 1.0.0", release.Version)
	}
	if gitlab.pendingCache == nil || gitlab.pendingCache.Fingerprint == "" {
		t.Fatalf("pendingCache = %+v, want a fingerprint", gitlab.pendingCache)
	}
	if err := gitlab.CommitCache(); err != nil {
		t.Fatal(err)
	}

	if _, err := gitlab.FetchLatestRelease(t.Context()); !errors.Is(err, ErrNotModified) {
		t.Fatalf("second FetchLatestRelease() = %v, want ErrNotModified", err)
	}

	if err := gitlab.ClearHTTPCache(); err != nil {
		t.Fatal(err)
	}
	release, err = gitlab.FetchLatestRelease(t.Context())
	if err != nil {
		t.Fatalf("FetchLatestRelease after ClearHTTPCache() = %v", err)
	}
	if release.Version != "1.0.0" {
		t.Fatalf("version after clear = %q, want 1.0.0", release.Version)
	}

	if err := gitlab.CommitCache(); err != nil {
		t.Fatal(err)
	}
	gitlab.SkipHTTPCache = true
	release, err = gitlab.FetchLatestRelease(t.Context())
	if err != nil {
		t.Fatalf("SkipHTTPCache FetchLatestRelease() = %v", err)
	}
	if release.Version != "1.0.0" {
		t.Fatalf("SkipHTTPCache version = %q, want 1.0.0", release.Version)
	}
	if gitlab.pendingCache != nil {
		t.Fatal("SkipHTTPCache stored a fingerprint")
	}
	if conditional.Load() != 0 {
		t.Fatalf("conditional requests = %d, want 0", conditional.Load())
	}
}

// TestGitLabFetchLatestReleaseIgnoresListOnlyChanges covers a releases list
// that gained a release without an APK while the APK release stayed the same.
func TestGitLabFetchLatestReleaseIgnoresListOnlyChanges(t *testing.T) {
	apk := `{"tag_name":"v1.0.0","name":"1.0.0","assets":{"links":[{"name":"app.apk","url":"https://example.com/app.apk"}]}}`
	apkNext := `{"tag_name":"v1.1.0","name":"1.1.0","assets":{"links":[{"name":"app.apk","url":"https://example.com/app-1.1.0.apk"}]}}`
	desktop := `{"tag_name":"v9.0.0","name":"desktop","assets":{"links":[{"name":"app.dmg","url":"https://example.com/app.dmg"}]}}`
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		switch n {
		case 1:
			_, _ = w.Write([]byte("[" + apk + "]"))
		case 2:
			_, _ = w.Write([]byte("[" + desktop + "," + apk + "]"))
		default:
			_, _ = w.Write([]byte("[" + apkNext + "]"))
		}
	}))
	t.Cleanup(server.Close)

	gitlab := &GitLab{
		baseURL:          server.URL,
		repoPath:         "group/app",
		projectID:        "app",
		numericProjectID: 1,
		client:           server.Client(),
		cacheDir:         t.TempDir(),
	}

	if _, err := gitlab.FetchLatestRelease(t.Context()); err != nil {
		t.Fatalf("first FetchLatestRelease() = %v", err)
	}
	if err := gitlab.CommitCache(); err != nil {
		t.Fatal(err)
	}

	if _, err := gitlab.FetchLatestRelease(t.Context()); !errors.Is(err, ErrNotModified) {
		t.Fatalf("second FetchLatestRelease() = %v, want ErrNotModified", err)
	}
	if gitlab.pendingCache != nil {
		t.Fatalf("pendingCache = %+v, want nil for an unchanged APK release", gitlab.pendingCache)
	}

	release, err := gitlab.FetchLatestRelease(t.Context())
	if err != nil {
		t.Fatalf("third FetchLatestRelease() = %v", err)
	}
	if release.TagName != "v1.1.0" {
		t.Fatalf("tag = %q, want v1.1.0", release.TagName)
	}
	if gitlab.pendingCache == nil || gitlab.pendingCache.Fingerprint == "" {
		t.Fatal("changed release did not store a fingerprint")
	}
}

func TestNewWithOptionsPassesPreReleaseSettingToGitLab(t *testing.T) {
	source, err := NewWithOptions(&config.Config{
		Repository: "https://gitlab.example.com/group/project",
	}, Options{IncludePreReleases: true})
	if err != nil {
		t.Fatal(err)
	}
	gitlab, ok := source.(*GitLab)
	if !ok {
		t.Fatalf("source = %T, want *GitLab", source)
	}
	if !gitlab.IncludePreReleases {
		t.Fatal("GitLab IncludePreReleases = false, want true")
	}
}

func TestPickGitLabAssetURL(t *testing.T) {
	cdn := "https://releases.example.org/app.apk"
	direct := "https://gitlab.com/group/proj/-/releases/v1/downloads/app.apk"

	tests := []struct {
		name string
		link gitlabAssetLink
		want string
	}{
		{
			name: "prefer external url over gitlab direct interstitial",
			link: gitlabAssetLink{URL: cdn, DirectAssetURL: direct},
			want: cdn,
		},
		{
			name: "fall back to direct when url empty",
			link: gitlabAssetLink{DirectAssetURL: direct},
			want: direct,
		},
		{
			name: "url only",
			link: gitlabAssetLink{URL: cdn},
			want: cdn,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pickGitLabAssetURL(tt.link); got != tt.want {
				t.Fatalf("pickGitLabAssetURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseGitLabExternalRedirect(t *testing.T) {
	external := "https://releases.ironfoxoss.org/ironfox/releases/152.0.6/arm64-v8a/ironfox-152.0.6-arm64-v8a.apk"
	body := []byte(`<div class="tree-holder">
<h2>You are being redirected away from GitLab</h2>
<p>Redirect url is an external url, it may contain user-generated content and malicious code. Do not continue unless you trust the author and source.</p>
</div>
<div>
<a href="` + external + `" target="_blank" rel="noopener noreferrer"> Click here to redirect to ` + external + ` </a>
</div>
`)

	got, ok := parseGitLabExternalRedirect(body)
	if !ok {
		t.Fatal("expected to parse external redirect")
	}
	if got != external {
		t.Fatalf("parseGitLabExternalRedirect() = %q, want %q", got, external)
	}

	if _, ok := parseGitLabExternalRedirect([]byte(`<html><a href="https://evil.example/a.apk">x</a></html>`)); ok {
		t.Fatal("should not treat arbitrary HTML as GitLab redirect")
	}
	if _, ok := parseGitLabExternalRedirect([]byte(gitlabExternalRedirectMarker + `<a href="javascript:alert(1)">x</a>`)); ok {
		t.Fatal("should reject non-http(s) href")
	}

	insecureBody := []byte(gitlabExternalRedirectMarker + `<a href="http://evil.example.com/app.apk">x</a>`)
	if _, ok := parseGitLabExternalRedirect(insecureBody); ok {
		t.Fatal("should reject a plain-http external redirect target outside loopback")
	}
}

func TestGitLabDownloadFollowsExternalInterstitial(t *testing.T) {
	apkBytes := []byte("PK\x03\x04fake-apk-content")
	var cdnHits, gitlabHits int

	mux := http.NewServeMux()
	mux.HandleFunc("/cdn/app.apk", func(w http.ResponseWriter, r *http.Request) {
		cdnHits++
		w.Header().Set("Content-Type", "application/vnd.android.package-archive")
		_, _ = w.Write(apkBytes)
	})
	mux.HandleFunc("/group/proj/-/releases/v1/downloads/app.apk", func(w http.ResponseWriter, r *http.Request) {
		gitlabHits++
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<div class="tree-holder">
<h2>You are being redirected away from GitLab</h2>
</div>
<a href="http://` + r.Host + `/cdn/app.apk">Click here to redirect</a>
`))
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	g := &GitLab{}
	destDir := t.TempDir()
	asset := &Asset{
		Name: "app.apk",
		URL:  srv.URL + "/group/proj/-/releases/v1/downloads/app.apk",
	}

	path, err := g.Download(context.Background(), asset, destDir, nil)
	if err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != string(apkBytes) {
		t.Fatalf("downloaded content = %q, want %q", got, apkBytes)
	}
	if gitlabHits != 1 {
		t.Fatalf("gitlabHits = %d, want 1", gitlabHits)
	}
	if cdnHits != 1 {
		t.Fatalf("cdnHits = %d, want 1", cdnHits)
	}
	if !strings.HasSuffix(filepath.Base(path), "app.apk") {
		t.Fatalf("unexpected path %q", path)
	}
}

// TestGitLabDownloadRejectsInsecureURL confirms GitLab's own Download entry
// point applies the same HTTPS-outside-loopback validation as the shared
// DownloadHTTP pipeline, before attempting interstitial resolution.
func TestGitLabDownloadRejectsInsecureURL(t *testing.T) {
	g := &GitLab{}
	asset := &Asset{Name: "app.apk", URL: "http://evil.example.com/app.apk"}

	if _, err := g.Download(context.Background(), asset, t.TempDir(), nil); err == nil {
		t.Fatal("Download() error = nil, want rejection of insecure URL")
	}
}

// TestGitLabDownloadRetriesTransientFailure confirms GitLab downloads inherit
// the shared bounded-retry behavior (not just the size limit and stall
// detection) despite resolving the asset URL through GitLab-specific
// interstitial handling.
func TestGitLabDownloadRetriesTransientFailure(t *testing.T) {
	var hits atomic.Int32
	payload := []byte("apk-bytes-ok")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("truncated"))
			return
		}
		w.Header().Set("Content-Type", "application/vnd.android.package-archive")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	g := &GitLab{}
	asset := &Asset{Name: "app.apk", URL: srv.URL + "/app.apk"}

	path, err := g.Download(context.Background(), asset, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	if hits.Load() < 2 {
		t.Fatalf("expected retry after truncated response, hits=%d", hits.Load())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("downloaded %q, want %q", got, payload)
	}
}

func TestConvertReleasePrefersExternalURL(t *testing.T) {
	g := &GitLab{}
	release := g.convertRelease(&gitlabRelease{
		TagName: "v1.2.3",
		Assets: struct {
			Links []gitlabAssetLink `json:"links"`
		}{
			Links: []gitlabAssetLink{{
				Name:           "ironfox-1.2.3-arm64-v8a.apk",
				URL:            "https://releases.example.org/ironfox-1.2.3-arm64-v8a.apk",
				DirectAssetURL: "https://gitlab.com/ironfox-oss/IronFox/-/releases/v1.2.3/downloads/ironfox-1.2.3-arm64-v8a.apk",
				LinkType:       "package",
			}},
		},
	})
	if len(release.Assets) != 1 {
		t.Fatalf("assets = %d, want 1", len(release.Assets))
	}
	if got := release.Assets[0].URL; got != "https://releases.example.org/ironfox-1.2.3-arm64-v8a.apk" {
		t.Fatalf("asset URL = %q, want CDN url", got)
	}
	if got := release.Assets[0].Name; got != "ironfox-1.2.3-arm64-v8a.apk" {
		t.Fatalf("asset Name = %q, want ironfox-1.2.3-arm64-v8a.apk", got)
	}
}

func TestResolveGitLabDescriptionURL(t *testing.T) {
	tests := []struct {
		name             string
		baseURL          string
		numericProjectID int
		rawURL           string
		want             string
		wantOK           bool
	}{
		{
			name:             "relative upload uses numeric project path",
			baseURL:          "https://gitlab.com",
			numericProjectID: 6922885,
			rawURL:           "/uploads/b9f5d827145461a2195699660545160a/AuroraStore-4.8.3.apk",
			want:             "https://gitlab.com/-/project/6922885/uploads/b9f5d827145461a2195699660545160a/AuroraStore-4.8.3.apk",
			wantOK:           true,
		},
		{
			name:             "absolute https",
			baseURL:          "https://gitlab.com",
			numericProjectID: 6922885,
			rawURL:           "https://cdn.example.com/app.apk",
			want:             "https://cdn.example.com/app.apk",
			wantOK:           true,
		},
		{
			name:             "reject javascript",
			baseURL:          "https://gitlab.com",
			numericProjectID: 6922885,
			rawURL:           "javascript:alert(1)",
			wantOK:           false,
		},
		{
			name:             "reject non-upload relative",
			baseURL:          "https://gitlab.com",
			numericProjectID: 6922885,
			rawURL:           "/-/releases/4.8.3",
			wantOK:           false,
		},
		{
			name:             "missing numeric project id",
			baseURL:          "https://gitlab.com",
			numericProjectID: 0,
			rawURL:           "/uploads/abc/app.apk",
			wantOK:           false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := resolveGitLabDescriptionURL(tt.baseURL, tt.numericProjectID, tt.rawURL)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v (got %q)", ok, tt.wantOK, got)
			}
			if tt.wantOK && got != tt.want {
				t.Fatalf("url = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestConvertReleaseDescriptionUploads(t *testing.T) {
	g := &GitLab{
		baseURL:          "https://gitlab.com",
		projectID:        "AuroraOSS%2FAuroraStore",
		numericProjectID: 6922885,
	}
	release := g.convertRelease(&gitlabRelease{
		TagName: "4.8.3",
		Description: `Changelog : v4.8.3 (75)

[AuroraStore-4.8.3.apk](/uploads/b9f5d827145461a2195699660545160a/AuroraStore-4.8.3.apk)
[AuroraStore-hw-4.8.3.apk](/uploads/17293566483644dfe85c15c48a2d65ac/AuroraStore-hw-4.8.3.apk)
[AuroraStore-preload-4.8.3.apk](/uploads/90fd44162078169faaf4605ff8e9792f/AuroraStore-preload-4.8.3.apk)
[README](/uploads/deadbeef/README.md)
`,
	})

	if !HasValidAPKs(release.Assets) {
		t.Fatal("expected valid APKs from description uploads")
	}
	if len(release.Assets) != 3 {
		t.Fatalf("assets = %d, want 3 (got %#v)", len(release.Assets), release.Assets)
	}

	byName := map[string]string{}
	for _, a := range release.Assets {
		byName[a.Name] = a.URL
	}
	wantURL := "https://gitlab.com/-/project/6922885/uploads/b9f5d827145461a2195699660545160a/AuroraStore-4.8.3.apk"
	if byName["AuroraStore-4.8.3.apk"] != wantURL {
		t.Fatalf("AuroraStore-4.8.3.apk URL = %q, want %q", byName["AuroraStore-4.8.3.apk"], wantURL)
	}
	if _, ok := byName["AuroraStore-hw-4.8.3.apk"]; !ok {
		t.Fatal("missing hw apk")
	}
	if _, ok := byName["AuroraStore-preload-4.8.3.apk"]; !ok {
		t.Fatal("missing preload apk")
	}
}

func TestConvertReleaseDescriptionUploadsDoNotDuplicateLinks(t *testing.T) {
	g := &GitLab{
		baseURL:          "https://gitlab.com",
		projectID:        "AuroraOSS%2FAuroraStore",
		numericProjectID: 6922885,
	}
	cdn := "https://auroraoss.com/downloads/AuroraStore/Release/AuroraStore-4.7.5.apk"
	release := g.convertRelease(&gitlabRelease{
		TagName: "4.7.5",
		Description: `[AuroraStore-4.7.5.apk](/uploads/f0364970b6dce58618c2aea5153fd5f4/AuroraStore-4.7.5.apk)
[AuroraStore-hw-4.7.5.apk](/uploads/12486390c307c36310f3de404d7df238/AuroraStore-hw-4.7.5.apk)
`,
		Assets: struct {
			Links []gitlabAssetLink `json:"links"`
		}{
			Links: []gitlabAssetLink{{
				Name:           "AuroraStore-4.7.5",
				URL:            cdn,
				DirectAssetURL: cdn,
				LinkType:       "other",
			}},
		},
	})

	if len(release.Assets) != 2 {
		t.Fatalf("assets = %d, want 2 (link + unique description apk)", len(release.Assets))
	}
	if release.Assets[0].URL != cdn {
		t.Fatalf("first asset should remain CDN link, got %q", release.Assets[0].URL)
	}
	if release.Assets[0].Name != "AuroraStore-4.7.5.apk" {
		t.Fatalf("first asset name = %q, want AuroraStore-4.7.5.apk", release.Assets[0].Name)
	}
	if release.Assets[1].Name != "AuroraStore-hw-4.7.5.apk" {
		t.Fatalf("second asset name = %q, want AuroraStore-hw-4.7.5.apk", release.Assets[1].Name)
	}
}

func TestFetchLatestReleaseUsesDescriptionUploads(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/AuroraOSS%2FAuroraStore", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":6922885,"path_with_namespace":"AuroraOSS/AuroraStore"}`))
	})
	mux.HandleFunc("/api/v4/projects/AuroraOSS%2FAuroraStore/releases", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
  {
    "tag_name": "4.8.3",
    "name": "4.8.3",
    "description": "[AuroraStore-4.8.3.apk](/uploads/abc/AuroraStore-4.8.3.apk)",
    "released_at": "2026-05-13T15:48:24.372Z",
    "_links": {"self": "https://gitlab.com/AuroraOSS/AuroraStore/-/releases/4.8.3"},
    "assets": {"links": []}
  },
  {
    "tag_name": "4.7.5",
    "name": "4.7.5",
    "description": "",
    "released_at": "2025-08-19T08:18:52.063Z",
    "_links": {"self": "https://gitlab.com/AuroraOSS/AuroraStore/-/releases/4.7.5"},
    "assets": {
      "links": [{
        "name": "AuroraStore-4.7.5",
        "url": "https://auroraoss.com/downloads/AuroraStore/Release/AuroraStore-4.7.5.apk",
        "direct_asset_url": "https://auroraoss.com/downloads/AuroraStore/Release/AuroraStore-4.7.5.apk",
        "link_type": "other"
      }]
    }
  }
]`))
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	g := &GitLab{
		baseURL:   srv.URL,
		projectID: "AuroraOSS%2FAuroraStore",
		client:    srv.Client(),
	}

	release, err := g.FetchLatestRelease(context.Background())
	if err != nil {
		t.Fatalf("FetchLatestRelease() error = %v", err)
	}
	if release.Version != "4.8.3" {
		t.Fatalf("version = %q, want 4.8.3", release.Version)
	}
	if len(release.Assets) != 1 {
		t.Fatalf("assets = %d, want 1", len(release.Assets))
	}
	want := srv.URL + "/-/project/6922885/uploads/abc/AuroraStore-4.8.3.apk"
	if release.Assets[0].URL != want {
		t.Fatalf("asset URL = %q, want %q", release.Assets[0].URL, want)
	}
	if g.numericProjectID != 6922885 {
		t.Fatalf("numericProjectID = %d, want 6922885", g.numericProjectID)
	}
}

func TestSemverPreRelease(t *testing.T) {
	tests := []struct {
		tag  string
		want bool
	}{
		{tag: "v1.2.3", want: false},
		{tag: "4.8.4", want: false},
		{tag: "v15.5.4-ee", want: false},
		{tag: "v15.5.4-fips", want: false},
		{tag: "v15.5.4-ubi8", want: false},
		{tag: "15.5.4+ee.0", want: false},
		{tag: "nightly", want: false},
		{tag: "v1.2.3-rc.1", want: true},
		{tag: "v1.2.3-rc1", want: true},
		{tag: "v19.4.0-rc42-ee", want: true},
		{tag: "v1.2.0-alpha", want: true},
		{tag: "1.2.3-beta.2", want: true},
		{tag: "1.2.3-b2", want: true},
		{tag: "V1.2.3-preview", want: true},
		{tag: "1.3.2-SNAPSHOT.1", want: true},
		{tag: "1.0.0-dev", want: true},
		{tag: "1.0.0-a1", want: true},
		{tag: "1.2.3-rc.1+build.5", want: true},
		{tag: "1.2.3-android", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.tag, func(t *testing.T) {
			if got := semverPreRelease(tt.tag); got != tt.want {
				t.Fatalf("semverPreRelease(%q) = %v, want %v", tt.tag, got, tt.want)
			}
		})
	}
}

func TestGitLabFetchLatestReleaseSkipsPreReleases(t *testing.T) {
	apk := func(tag, file string) string {
		return `{"tag_name":"` + tag + `","assets":{"links":[{"name":"` + file + `","url":"https://example.com/` + file + `"}]}}`
	}
	body := `[
		{"tag_name":"v1.3.0","upcoming_release":true,"assets":{"links":[{"name":"upcoming.apk","url":"https://example.com/upcoming.apk"}]}},
		` + apk("v1.2.3-rc.1", "rc.apk") + `,
		` + apk("v19.4.0-rc42-ee", "rc42.apk") + `,
		` + apk("v1.2.2", "stable.apk") + `,
		` + apk("v15.5.4-ee", "ee.apk") + `
	]`

	fetch := func(t *testing.T, include bool) *Release {
		t.Helper()
		mux := http.NewServeMux()
		mux.HandleFunc("/api/v4/projects/app/releases", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		})
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		g := &GitLab{
			baseURL:            srv.URL,
			projectID:          "app",
			numericProjectID:   1,
			client:             srv.Client(),
			IncludePreReleases: include,
		}
		release, err := g.FetchLatestRelease(context.Background())
		if err != nil {
			t.Fatalf("FetchLatestRelease() error = %v", err)
		}
		return release
	}

	t.Run("default skips upcoming and prerelease tags", func(t *testing.T) {
		release := fetch(t, false)
		if release.TagName != "v1.2.2" {
			t.Fatalf("tag = %q, want v1.2.2", release.TagName)
		}
		if release.PreRelease {
			t.Fatal("stable release marked pre-release")
		}
	})

	t.Run("pre-release flag still skips upcoming", func(t *testing.T) {
		release := fetch(t, true)
		if release.TagName != "v1.2.3-rc.1" {
			t.Fatalf("tag = %q, want v1.2.3-rc.1", release.TagName)
		}
		if !release.PreRelease {
			t.Fatal("rc release not marked pre-release")
		}
	})

	t.Run("edition suffix stays eligible", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/api/v4/projects/app/releases", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[` + apk("v15.5.4-ee", "ee.apk") + `]`))
		})
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		g := &GitLab{
			baseURL:          srv.URL,
			projectID:        "app",
			numericProjectID: 1,
			client:           srv.Client(),
		}
		release, err := g.FetchLatestRelease(context.Background())
		if err != nil {
			t.Fatalf("FetchLatestRelease() error = %v", err)
		}
		if release.TagName != "v15.5.4-ee" {
			t.Fatalf("tag = %q, want v15.5.4-ee", release.TagName)
		}
		if release.PreRelease {
			t.Fatal("edition suffix marked pre-release")
		}
	})
}

// TestGitLabInterstitialPeekKeepsLargeHTMLDownload confirms a download that
// is HTML but not GitLab's interstitial arrives whole, past the peek window.
func TestGitLabInterstitialPeekKeepsLargeHTMLDownload(t *testing.T) {
	payload := []byte("<html>" + strings.Repeat("x", 200*1024) + "</html>")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	g := &GitLab{}
	asset := &Asset{Name: "page.html", URL: srv.URL + "/page.html"}
	path, err := g.Download(context.Background(), asset, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(payload) || string(got) != string(payload) {
		t.Fatalf("downloaded %d bytes, want %d", len(got), len(payload))
	}
}

func TestMaybeGitLabExternalRedirectClosesOriginalBody(t *testing.T) {
	body := &closeTracker{Reader: strings.NewReader("<html>plain page</html>")}
	resp := &http.Response{
		Header: http.Header{"Content-Type": {"text/html"}},
		Body:   body,
	}
	if _, ok, err := maybeGitLabExternalRedirect(resp); ok || err != nil {
		t.Fatalf("maybeGitLabExternalRedirect() = _, %v, %v; want no redirect", ok, err)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil || string(got) != "<html>plain page</html>" {
		t.Fatalf("restored body = %q, %v", got, err)
	}
	if err := resp.Body.Close(); err != nil || !body.closed {
		t.Fatalf("Close() = %v, original closed = %v", err, body.closed)
	}
}

type closeTracker struct {
	io.Reader
	closed bool
}

func (c *closeTracker) Close() error {
	c.closed = true
	return nil
}

func TestGitLabDownloadTokenScope(t *testing.T) {
	tests := []struct {
		name   string
		host   func(srvHost string) string
		want   string
		unsafe bool
	}{
		{"configured host gets PRIVATE-TOKEN", func(h string) string { return h }, "glpat-test", false},
		{"other host gets no token", func(string) string { return "gitlab.com" }, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var gotToken, gotAuth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotToken = r.Header.Get("PRIVATE-TOKEN")
				gotAuth = r.Header.Get("Authorization")
				_, _ = w.Write([]byte("apk"))
			}))
			defer srv.Close()
			t.Setenv("GITLAB_TOKEN", "glpat-test")
			t.Setenv("GITHUB_TOKEN", "gh-test")
			t.Setenv("GITLAB_HOST", tt.host(strings.TrimPrefix(srv.URL, "http://")))

			g := &GitLab{}
			asset := &Asset{Name: "app.apk", URL: srv.URL + "/app.apk"}
			if _, err := g.Download(context.Background(), asset, t.TempDir(), nil); err != nil {
				t.Fatalf("Download() error = %v", err)
			}
			if gotToken != tt.want {
				t.Errorf("PRIVATE-TOKEN = %q, want %q", gotToken, tt.want)
			}
			if gotAuth != "" {
				t.Errorf("Authorization = %q, want none for GitLab", gotAuth)
			}
		})
	}
}

func TestGitLabAPIRequestsSendPrivateToken(t *testing.T) {
	t.Chdir(t.TempDir())
	var gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("PRIVATE-TOKEN")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id": 7}`))
	}))
	defer srv.Close()
	t.Setenv("GITLAB_TOKEN", "glpat-test")
	t.Setenv("GITLAB_HOST", strings.TrimPrefix(srv.URL, "http://"))

	g := &GitLab{baseURL: srv.URL, projectID: "owner%2Fapp", repoPath: "owner/app", client: srv.Client()}
	if err := g.ensureNumericProjectID(t.Context()); err != nil {
		t.Fatalf("ensureNumericProjectID() = %v", err)
	}
	if gotToken != "glpat-test" {
		t.Errorf("PRIVATE-TOKEN = %q, want glpat-test", gotToken)
	}
}

func TestGitLabNotFoundNamesProject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	tests := []struct {
		name string
		call func(g *GitLab) error
	}{
		{"project lookup", func(g *GitLab) error { return g.ensureNumericProjectID(t.Context()) }},
		{"release listing", func(g *GitLab) error {
			g.numericProjectID = 7
			_, err := g.FetchLatestRelease(t.Context())
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &GitLab{baseURL: srv.URL, projectID: "owner%2Fapp", repoPath: "owner/app", client: srv.Client(), maxReleases: 5}
			err := tt.call(g)
			if err == nil || !strings.Contains(err.Error(), "owner/app") {
				t.Fatalf("error = %v, want it to name owner/app", err)
			}
			var statusErr *HTTPStatusError
			if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusNotFound {
				t.Errorf("error = %v, want a 404 *HTTPStatusError", err)
			}
		})
	}
}

func TestGitLabDownloadRejectsDigestMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "tampered")
	}))
	defer srv.Close()
	g := &GitLab{}
	asset := &Asset{Name: "app.apk", URL: srv.URL + "/app.apk", SHA256: strings.Repeat("0", 64)}
	if _, err := g.Download(context.Background(), asset, t.TempDir(), nil); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("Download() error = %v, want ErrChecksumMismatch", err)
	}
}

func TestGitLabCacheKeyIsolatesSelectors(t *testing.T) {
	const body = `[{"tag_name":"v1.0.0","name":"1.0.0","assets":{"links":[{"name":"app-full.apk","url":"https://example.com/app-full.apk"},{"name":"app-offline.apk","url":"https://example.com/app-offline.apk"}]}}]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	cacheDir := t.TempDir()
	filterV1, err := newReleaseFilter(`^v1\.`)
	if err != nil {
		t.Fatal(err)
	}
	newSource := func(match string, filter *releaseFilter, prerelease bool) *GitLab {
		return &GitLab{
			baseURL:            server.URL,
			repoPath:           "group/app",
			projectID:          "app",
			numericProjectID:   1,
			match:              match,
			filter:             filter,
			IncludePreReleases: prerelease,
			client:             server.Client(),
			cacheDir:           cacheDir,
		}
	}

	full := newSource(`app-full\.apk$`, nil, false)
	offline := newSource(`app-offline\.apk$`, nil, false)
	filtered := newSource(`app-full\.apk$`, filterV1, false)
	pre := newSource(`app-full\.apk$`, nil, true)

	if _, err := full.FetchLatestRelease(t.Context()); err != nil {
		t.Fatalf("full first FetchLatestRelease() = %v", err)
	}
	if err := full.CommitCache(); err != nil {
		t.Fatal(err)
	}

	for name, src := range map[string]*GitLab{
		"different match":          offline,
		"different release_filter": filtered,
		"include pre-releases":     pre,
	} {
		if _, err := src.FetchLatestRelease(t.Context()); err != nil {
			t.Fatalf("%s: FetchLatestRelease() = %v, want fresh release", name, err)
		}
	}

	if _, err := full.FetchLatestRelease(t.Context()); !errors.Is(err, ErrNotModified) {
		t.Fatalf("full second FetchLatestRelease() = %v, want ErrNotModified", err)
	}
}
