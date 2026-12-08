package nostr

import (
	"reflect"
	"testing"
	"time"

	"github.com/nbd-wtf/go-nostr"
	"github.com/zapstore/zsp/v2/internal/apk"
	"github.com/zapstore/zsp/v2/internal/config"
)

// filterExactTag returns tags where tag[0] exactly matches the key.
// This is needed because Tags.GetAll does prefix matching.
func filterExactTag(tags nostr.Tags, key string) nostr.Tags {
	var result nostr.Tags
	for _, tag := range tags {
		if len(tag) > 0 && tag[0] == key {
			result = append(result, tag)
		}
	}
	return result
}

func TestBuildAppMetadataEvent(t *testing.T) {
	meta := &AppMetadata{
		PackageID:   "com.example.app",
		Name:        "Example App",
		Description: "A test application",
		Summary:     "Test app",
		Website:     "https://example.com",
		License:     "MIT",
		Repository:  "https://github.com/example/app",
		Tags:        []string{"test", "example"},
		IconURL:     "https://cdn.example.com/icon.png",
		ImageURLs:   []string{"https://cdn.example.com/screenshot1.png"},
		Platforms:   []string{"android-arm64-v8a", "android-armeabi-v7a"},
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildAppMetadataEvent(meta, pubkey)

	if event.Kind != KindAppMetadata {
		t.Errorf("expected kind %d, got %d", KindAppMetadata, event.Kind)
	}

	if event.PubKey != pubkey {
		t.Errorf("expected pubkey %s, got %s", pubkey, event.PubKey)
	}

	// Check required tags
	dTag := event.Tags.GetFirst([]string{"d"})
	if dTag == nil || (*dTag)[1] != "com.example.app" {
		t.Error("missing or incorrect d tag")
	}

	nameTag := event.Tags.GetFirst([]string{"name"})
	if nameTag == nil || (*nameTag)[1] != "Example App" {
		t.Error("missing or incorrect name tag")
	}

	// Check platform tags (f tags per NIP-82)
	fTags := filterExactTag(event.Tags, "f")
	if len(fTags) != 2 {
		t.Errorf("expected 2 f tags, got %d", len(fTags))
	}

	// Check content contains description per NIP-82
	if event.Content != "A test application" {
		t.Errorf("expected description in content, got %q", event.Content)
	}

	// Check url tag (website)
	urlTag := event.Tags.GetFirst([]string{"url"})
	if urlTag == nil || (*urlTag)[1] != "https://example.com" {
		t.Error("missing or incorrect url tag")
	}

	hTags := filterExactTag(event.Tags, "h")
	if len(hTags) != 0 {
		t.Errorf("deprecated community tags must be omitted, got %v", hTags)
	}
}

func TestSameAppMetadata(t *testing.T) {
	base := BuildAppMetadataEvent(&AppMetadata{
		PackageID:   "com.example.app",
		Name:        "Example App",
		Description: "A test application",
		Summary:     "Test app",
		IconURL:     "https://cdn.example.com/icon.png",
		ImageURLs:   []string{"https://cdn.example.com/a.png", "https://cdn.example.com/b.png"},
		Platforms:   []string{"android-arm64-v8a"},
	}, "aa")

	same := *base
	same.CreatedAt = base.CreatedAt + 10
	same.ID = "other-id"
	same.Sig = "other-sig"
	same.Tags = append(nostr.Tags{}, base.Tags[1], base.Tags[0])
	same.Tags = append(same.Tags, base.Tags[2:]...)
	if !SameAppMetadata(base, &same) {
		t.Fatal("created_at, id, sig, and tag order must not count")
	}

	if SameAppMetadata(base, nil) || SameAppMetadata(nil, base) || !SameAppMetadata(nil, nil) {
		t.Fatal("nil handling")
	}

	otherKind := *base
	otherKind.Kind = KindRelease
	otherPubkey := *base
	otherPubkey.PubKey = "bb"
	otherContent := *base
	otherContent.Content = "changed"
	otherTag := *base
	otherTag.Tags = append(nostr.Tags{}, base.Tags...)
	otherTag.Tags[0] = nostr.Tag{"d", "com.other.app"}
	extraTag := *base
	extraTag.Tags = append(append(nostr.Tags{}, base.Tags...), nostr.Tag{"license", "MIT"})
	reorderedImages := BuildAppMetadataEvent(&AppMetadata{
		PackageID:   "com.example.app",
		Name:        "Example App",
		Description: "A test application",
		Summary:     "Test app",
		IconURL:     "https://cdn.example.com/icon.png",
		ImageURLs:   []string{"https://cdn.example.com/b.png", "https://cdn.example.com/a.png"},
		Platforms:   []string{"android-arm64-v8a"},
	}, "aa")
	for name, event := range map[string]*nostr.Event{
		"kind":             &otherKind,
		"pubkey":           &otherPubkey,
		"content":          &otherContent,
		"tag":              &otherTag,
		"extra":            &extraTag,
		"reordered-images": reorderedImages,
	} {
		if SameAppMetadata(base, event) {
			t.Fatalf("%s change must not compare equal", name)
		}
	}
}

func TestBuildReleaseEvent(t *testing.T) {
	meta := &ReleaseMetadata{
		PackageID:      "com.example.app",
		Version:        "1.2.3",
		VersionCode:    123,
		Changelog:      "Bug fixes and improvements",
		Channel:        "beta",
		AssetEventIDs:  []string{"abc123eventid", "def456eventid"},
		AssetRelayHint: "wss://relay.example.com",
		Platforms:      []string{"android-arm64-v8a", "android-armeabi-v7a"},
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildReleaseEvent(meta, pubkey)

	if event.Kind != KindRelease {
		t.Errorf("expected kind %d, got %d", KindRelease, event.Kind)
	}

	// Check i tag (app identifier) per NIP-82
	iTag := event.Tags.GetFirst([]string{"i"})
	if iTag == nil || (*iTag)[1] != "com.example.app" {
		t.Errorf("missing or incorrect i tag: %v", iTag)
	}
	aTag := event.Tags.GetFirst([]string{"a"})
	if aTag == nil || (*aTag)[1] != "32267:"+pubkey+":com.example.app" {
		t.Errorf("missing or incorrect a tag: %v", aTag)
	}

	// Check d tag format
	dTag := event.Tags.GetFirst([]string{"d"})
	if dTag == nil || (*dTag)[1] != "com.example.app@1.2.3" {
		t.Errorf("incorrect d tag: %v", dTag)
	}

	// Check version tag
	versionTag := event.Tags.GetFirst([]string{"version"})
	if versionTag == nil || (*versionTag)[1] != "1.2.3" {
		t.Error("missing or incorrect version tag")
	}

	// Check channel tag (c tag) per NIP-82
	cTag := event.Tags.GetFirst([]string{"c"})
	if cTag == nil || (*cTag)[1] != "beta" {
		t.Errorf("missing or incorrect c tag: %v", cTag)
	}

	// Check platform tags (f tags) - same as kind 32267
	fTags := filterExactTag(event.Tags, "f")
	if len(fTags) != 2 {
		t.Errorf("expected 2 f tags, got %d", len(fTags))
	}

	// Check content is changelog (release notes)
	if event.Content != "Bug fixes and improvements" {
		t.Errorf("expected changelog in content, got %q", event.Content)
	}

	// Check asset event IDs (e tags per NIP-82)
	eTags := event.Tags.GetAll([]string{"e"})
	if len(eTags) != 2 {
		t.Errorf("expected 2 e tags, got %d", len(eTags))
	}
	// Check relay hint is included
	if len(eTags) > 0 && len(eTags[0]) < 3 {
		t.Error("expected relay hint in e tag")
	}
}

func TestBuildReleaseEventDefaultChannel(t *testing.T) {
	meta := &ReleaseMetadata{
		PackageID:     "com.example.app",
		Version:       "1.0.0",
		AssetEventIDs: []string{},
		Platforms:     []string{"android-arm64-v8a"},
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildReleaseEvent(meta, pubkey)

	// Check channel defaults to "main"
	cTag := event.Tags.GetFirst([]string{"c"})
	if cTag == nil || (*cTag)[1] != "main" {
		t.Errorf("expected default channel 'main', got %v", cTag)
	}
}

func TestBuildReleaseEventEmptyVersionFallsBackToVersionCode(t *testing.T) {
	meta := &ReleaseMetadata{
		PackageID:     "com.example.app",
		Version:       "",
		VersionCode:   456,
		AssetEventIDs: []string{},
		Platforms:     []string{"android-arm64-v8a"},
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildReleaseEvent(meta, pubkey)

	versionTag := event.Tags.GetFirst([]string{"version"})
	if versionTag == nil || (*versionTag)[1] != "456" {
		t.Errorf("expected version tag to fall back to version_code, got %v", versionTag)
	}

	dTag := event.Tags.GetFirst([]string{"d"})
	if dTag == nil || (*dTag)[1] != "com.example.app@456" {
		t.Errorf("expected d tag to use version_code fallback, got %v", dTag)
	}
}

func TestBuildSoftwareAssetEvent(t *testing.T) {
	meta := &AssetMetadata{
		Identifier:       "com.example.app",
		Version:          "1.2.3",
		VersionCode:      123,
		SHA256:           "abc123def456",
		Size:             1024000,
		URLs:             []string{"https://cdn.example.com/abc123def456"},
		CertFingerprint:  "cert123",
		SigningAncestors: []string{"oldest", "newer"},
		MinSDK:           21,
		TargetSDK:        34,
		Platforms:        []string{"android-arm64-v8a", "android-armeabi-v7a"},
		Filename:         "example-v1.2.3-arm64.apk",
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildSoftwareAssetEvent(meta, pubkey)

	if event.Kind != KindSoftwareAsset {
		t.Errorf("expected kind %d, got %d", KindSoftwareAsset, event.Kind)
	}

	// Check i tag (asset identifier) per NIP-82
	iTag := event.Tags.GetFirst([]string{"i"})
	if iTag == nil || (*iTag)[1] != "com.example.app" {
		t.Error("missing or incorrect i tag")
	}

	// Check x tag (SHA256)
	xTag := event.Tags.GetFirst([]string{"x"})
	if xTag == nil || (*xTag)[1] != "abc123def456" {
		t.Error("missing or incorrect x tag")
	}

	// Check size tag
	sizeTag := event.Tags.GetFirst([]string{"size"})
	if sizeTag == nil || (*sizeTag)[1] != "1024000" {
		t.Error("missing or incorrect size tag")
	}

	// Check MIME type
	mTag := event.Tags.GetFirst([]string{"m"})
	if mTag == nil || (*mTag)[1] != "application/vnd.android.package-archive" {
		t.Error("missing or incorrect m tag")
	}

	// Check cert fingerprint (apk_certificate_hash per NIP-82)
	certTag := event.Tags.GetFirst([]string{"apk_certificate_hash"})
	if certTag == nil || (*certTag)[1] != "cert123" {
		t.Error("missing or incorrect apk_certificate_hash tag")
	}
	ancestors := filterExactTag(event.Tags, "apk_certificate_ancestor")
	if len(ancestors) != 2 || ancestors[0][1] != "oldest" || ancestors[1][1] != "newer" {
		t.Errorf("apk_certificate_ancestor = %v, want oldest then newer", ancestors)
	}

	// Check platform tags (f tags per NIP-82)
	// Note: GetAll does prefix matching, so we filter for exact "f" matches
	fTags := filterExactTag(event.Tags, "f")
	if len(fTags) != 2 {
		t.Errorf("expected 2 f tags, got %d", len(fTags))
	}
	if len(fTags) > 0 && fTags[0][1] != "android-arm64-v8a" {
		t.Errorf("expected f tag android-arm64-v8a, got %s", fTags[0][1])
	}

	// Check min_platform_version tag per NIP-82
	minTag := event.Tags.GetFirst([]string{"min_platform_version"})
	if minTag == nil || (*minTag)[1] != "21" {
		t.Error("missing or incorrect min_platform_version tag")
	}

	// Check target_platform_version tag per NIP-82
	targetTag := event.Tags.GetFirst([]string{"target_platform_version"})
	if targetTag == nil || (*targetTag)[1] != "34" {
		t.Error("missing or incorrect target_platform_version tag")
	}

	// Check version_code tag (Android-specific)
	vcTag := event.Tags.GetFirst([]string{"version_code"})
	if vcTag == nil || (*vcTag)[1] != "123" {
		t.Error("missing or incorrect version_code tag")
	}

	// Check filename tag
	fnTag := event.Tags.GetFirst([]string{"filename"})
	if fnTag == nil || (*fnTag)[1] != "example-v1.2.3-arm64.apk" {
		t.Error("missing or incorrect filename tag")
	}

	if event.Content != "" {
		t.Errorf("expected empty content without changelog, got %q", event.Content)
	}
}

func TestBuildSoftwareAssetEventKeepsContentEmpty(t *testing.T) {
	meta := &AssetMetadata{
		Identifier: "com.example.app",
		Version:    "1.2.3",
		SHA256:     "abc123def456",
		Platforms:  []string{"android-arm64-v8a"},
	}

	event := BuildSoftwareAssetEvent(meta, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if event.Content != "" {
		t.Errorf("expected empty asset content, got %q", event.Content)
	}
}

func TestBuildSoftwareAssetEventEmptyVersionFallsBackToVersionCode(t *testing.T) {
	meta := &AssetMetadata{
		Identifier:  "com.example.app",
		Version:     "",
		VersionCode: 789,
		SHA256:      "abc123def456",
		Platforms:   []string{"android-arm64-v8a"},
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildSoftwareAssetEvent(meta, pubkey)

	versionTag := event.Tags.GetFirst([]string{"version"})
	if versionTag == nil || (*versionTag)[1] != "789" {
		t.Errorf("expected version tag to fall back to version_code, got %v", versionTag)
	}
}

func TestEventCollectionTagsAreCanonical(t *testing.T) {
	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	app := BuildAppMetadataEvent(&AppMetadata{
		PackageID: "com.example.app",
		Tags:      []string{"z", "a", "z"},
		ImageURLs: []string{"https://example.com/b.png", "https://example.com/a.png", "https://example.com/a.png"},
		Platforms: []string{"android-x86", "android-arm64-v8a", "android-x86"},
	}, pubkey)
	if got, want := filterExactTag(app.Tags, "t"), (nostr.Tags{{"t", "a"}, {"t", "z"}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("app tags = %v, want %v", got, want)
	}
	if got, want := filterExactTag(app.Tags, "image"), (nostr.Tags{{"image", "https://example.com/b.png"}, {"image", "https://example.com/a.png"}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("images = %v, want %v", got, want)
	}
	asset := BuildSoftwareAssetEvent(&AssetMetadata{
		Identifier: "com.example.app", SHA256: "hash",
		URLs:          []string{"https://example.com/b.apk", "https://example.com/a.apk", "https://example.com/a.apk"},
		Platforms:     []string{"android-x86", "android-arm64-v8a", "android-x86"},
		SupportedNIPs: []string{"82", "34", "82"},
	}, pubkey)
	if got, want := filterExactTag(asset.Tags, "url"), (nostr.Tags{{"url", "https://example.com/a.apk"}, {"url", "https://example.com/b.apk"}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("asset URLs = %v, want %v", got, want)
	}
	if got, want := filterExactTag(asset.Tags, "supported_nip"), (nostr.Tags{{"supported_nip", "34"}, {"supported_nip", "82"}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("supported NIPs = %v, want %v", got, want)
	}
}

func TestBuildEventSet(t *testing.T) {
	apkInfo := &apk.APKInfo{
		PackageID:       "com.example.app",
		VersionName:     "1.0.0",
		VersionCode:     1,
		Label:           "Example App",
		SHA256:          "abc123",
		FileSize:        1024,
		FilePath:        "/path/to/example-v1.0.0.apk",
		CertFingerprint: "cert123",
		MinSDK:          21,
		TargetSDK:       34,
		Architectures:   []string{"arm64-v8a"},
	}

	cfg := &config.Config{
		Name:        "My App",
		Description: "A great app",
		Repository:  "https://github.com/example/app",
		Tags:        []string{"test"},
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	originalURL := "https://github.com/example/app/releases/download/v1.0.0/app.apk"
	blossomURL := "https://cdn.example.com/abc123.apk"

	events := BuildEventSet(BuildEventSetParams{
		APKInfo:     apkInfo,
		Config:      cfg,
		Pubkey:      pubkey,
		OriginalURL: originalURL,
		BlossomURL:  blossomURL,
	})

	if events.AppMetadata == nil {
		t.Error("AppMetadata event is nil")
	}
	if events.Release == nil {
		t.Error("Release event is nil")
	}
	if len(events.SoftwareAssets) == 0 {
		t.Error("SoftwareAssets is empty")
	}

	// Check that config name overrides APK label
	nameTag := events.AppMetadata.Tags.GetFirst([]string{"name"})
	if nameTag == nil || (*nameTag)[1] != "My App" {
		t.Errorf("expected name 'My App', got %v", nameTag)
	}

	// Check platform identifiers are converted correctly in app metadata
	fTags := filterExactTag(events.AppMetadata.Tags, "f")
	if len(fTags) != 1 {
		t.Errorf("expected 1 f tag in app metadata, got %d", len(fTags))
	}
	if len(fTags) > 0 && fTags[0][1] != "android-arm64-v8a" {
		t.Errorf("expected f tag android-arm64-v8a, got %s", fTags[0][1])
	}

	// Check release has the same platform identifiers (f tags)
	releaseFTags := filterExactTag(events.Release.Tags, "f")
	if len(releaseFTags) != 1 {
		t.Errorf("expected 1 f tag in release, got %d", len(releaseFTags))
	}
	if len(releaseFTags) > 0 && releaseFTags[0][1] != "android-arm64-v8a" {
		t.Errorf("expected f tag android-arm64-v8a in release, got %s", releaseFTags[0][1])
	}

	// Check release has channel tag
	cTag := events.Release.Tags.GetFirst([]string{"c"})
	if cTag == nil || (*cTag)[1] != "main" {
		t.Errorf("expected channel 'main', got %v", cTag)
	}

	// Check asset has i tag
	iTag := events.SoftwareAssets[0].Tags.GetFirst([]string{"i"})
	if iTag == nil || (*iTag)[1] != "com.example.app" {
		t.Errorf("expected i tag 'com.example.app', got %v", iTag)
	}
	urlTags := filterExactTag(events.SoftwareAssets[0].Tags, "url")
	if len(urlTags) != 1 || urlTags[0][1] != originalURL {
		t.Errorf("asset URLs = %v, want the source URL", urlTags)
	}

	local := BuildEventSet(BuildEventSetParams{
		APKInfo: apkInfo, Config: cfg, Pubkey: pubkey, BlossomURL: blossomURL,
	})
	urlTags = filterExactTag(local.SoftwareAssets[0].Tags, "url")
	if len(urlTags) != 1 || urlTags[0][1] != blossomURL {
		t.Errorf("asset URLs = %v, want the Blossom URL for a local APK", urlTags)
	}
}

func TestBuildEventSetNIP34UsesATagOnly(t *testing.T) {
	apkInfo := &apk.APKInfo{
		PackageID:       "com.example.app",
		VersionName:     "1.0.0",
		VersionCode:     1,
		SHA256:          "abc123",
		FileSize:        1024,
		CertFingerprint: "cert123",
		Architectures:   []string{"arm64-v8a"},
	}
	cfg := &config.Config{
		Repository: "naddr1qqxxummnw3ez6ct8v4h8gucpz3mhxue69uhhyetvv9ujumn8d96zuer9wcpzqateqake4lc2fn77lflzq30jfpk8uhvtccalc66989er8cdmljceqvzqqqrhnyvqrmeh",
		NIP34Repo: &config.NIP34RepoPointer{
			Pubkey:     "7579076d9aff0a4cfdefa7e2045f2486c7e5d8bc63bfc6b45397233e1bbfcb19",
			Identifier: "nostr-agents",
			Relays:     []string{"wss://relay.ngit.dev"},
		},
	}

	events := BuildEventSet(BuildEventSetParams{
		APKInfo: apkInfo, Config: cfg, Pubkey: "pubkey123", BlossomURL: "https://cdn.example.com/abc123.apk",
	})
	if repoTags := filterExactTag(events.AppMetadata.Tags, "repository"); len(repoTags) != 0 {
		t.Errorf("NIP-34 listing must not emit repository tag, got %v", repoTags)
	}
	aTags := filterExactTag(events.AppMetadata.Tags, "a")
	if len(aTags) != 1 || aTags[0][1] != "30617:7579076d9aff0a4cfdefa7e2045f2486c7e5d8bc63bfc6b45397233e1bbfcb19:nostr-agents" || aTags[0][2] != "wss://relay.ngit.dev" {
		t.Errorf("a tags = %v, want NIP-34 coordinate with relay hint", aTags)
	}
}

func TestBuildEventSetReleaseVersion(t *testing.T) {
	apkInfo := &apk.APKInfo{
		PackageID:   "com.example.app",
		VersionName: "1.2.3-fdroid",
		VersionCode: 45,
		SHA256:      "abc123",
		FilePath:    "/path/to/app.apk",
	}
	events := BuildEventSet(BuildEventSetParams{
		APKInfo:        apkInfo,
		Config:         &config.Config{},
		Pubkey:         "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		ReleaseVersion: "1.2.3",
	})

	versionTag := events.Release.Tags.GetFirst([]string{"version"})
	if versionTag == nil || (*versionTag)[1] != "1.2.3" {
		t.Errorf("kind 30063 version = %v, want 1.2.3", versionTag)
	}
	dTag := events.Release.Tags.GetFirst([]string{"d"})
	if dTag == nil || (*dTag)[1] != "com.example.app@1.2.3" {
		t.Errorf("kind 30063 d tag = %v, want com.example.app@1.2.3", dTag)
	}
	assetVersion := events.SoftwareAssets[0].Tags.GetFirst([]string{"version"})
	if assetVersion == nil || (*assetVersion)[1] != "1.2.3-fdroid" {
		t.Errorf("kind 3063 version = %v, want 1.2.3-fdroid", assetVersion)
	}
}

func TestBuildEventSetFallbackToLabel(t *testing.T) {
	apkInfo := &apk.APKInfo{
		PackageID:   "com.example.app",
		VersionName: "1.0.0",
		VersionCode: 1,
		Label:       "APK Label",
		SHA256:      "abc123",
		FilePath:    "/path/to/app.apk",
	}

	cfg := &config.Config{} // No name set

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	events := BuildEventSet(BuildEventSetParams{
		APKInfo: apkInfo,
		Config:  cfg,
		Pubkey:  pubkey,
	})

	// Should fall back to APK label
	nameTag := events.AppMetadata.Tags.GetFirst([]string{"name"})
	if nameTag == nil || (*nameTag)[1] != "APK Label" {
		t.Errorf("expected name 'APK Label', got %v", nameTag)
	}
}

func TestBuildEventSetArchitectureIndependent(t *testing.T) {
	// APKs with no native libraries (pure Java/Kotlin) run on any ABI and are
	// reported as arm64, consistent with APKInfo.IsArm64. A recognized f tag
	// must be emitted, otherwise the relay rejects the events.
	apkInfo := &apk.APKInfo{
		PackageID:     "com.example.app",
		VersionName:   "1.0.0",
		VersionCode:   1,
		Label:         "Pure Java App",
		SHA256:        "abc123",
		FilePath:      "/path/to/app.apk",
		Architectures: []string{}, // No native libs
	}

	cfg := &config.Config{}
	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	events := BuildEventSet(BuildEventSetParams{
		APKInfo: apkInfo,
		Config:  cfg,
		Pubkey:  pubkey,
	})

	want := nostr.Tags{{"f", "android-arm64-v8a"}}
	if got := filterExactTag(events.AppMetadata.Tags, "f"); !reflect.DeepEqual(got, want) {
		t.Errorf("app metadata f tags = %v, want %v", got, want)
	}
	if got := filterExactTag(events.Release.Tags, "f"); !reflect.DeepEqual(got, want) {
		t.Errorf("release f tags = %v, want %v", got, want)
	}
	if len(events.SoftwareAssets) == 0 {
		t.Fatal("expected at least one software asset")
	}
	if got := filterExactTag(events.SoftwareAssets[0].Tags, "f"); !reflect.DeepEqual(got, want) {
		t.Errorf("asset f tags = %v, want %v", got, want)
	}
}

// TestBuildAppMetadataEmptyOptionalFields tests that empty optional fields are handled gracefully
func TestBuildAppMetadataEmptyOptionalFields(t *testing.T) {
	meta := &AppMetadata{
		PackageID: "com.example.app",
		Name:      "Minimal App",
		// All other fields empty
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildAppMetadataEvent(meta, pubkey)

	// Required fields should still be present
	dTag := event.Tags.GetFirst([]string{"d"})
	if dTag == nil || (*dTag)[1] != "com.example.app" {
		t.Error("missing d tag for minimal metadata")
	}

	nameTag := event.Tags.GetFirst([]string{"name"})
	if nameTag == nil || (*nameTag)[1] != "Minimal App" {
		t.Error("missing name tag for minimal metadata")
	}

	// Optional fields should be absent
	urlTag := event.Tags.GetFirst([]string{"url"})
	if urlTag != nil {
		t.Error("url tag should not be present when website is empty")
	}
}

// TestBuildAppMetadataSpecialCharacters tests handling of special characters
func TestBuildAppMetadataSpecialCharacters(t *testing.T) {
	meta := &AppMetadata{
		PackageID:   "com.example.app",
		Name:        "Test App 日本語 🎉",
		Description: "Description with <html> & \"quotes\" and 'apostrophes'",
		Tags:        []string{"test-tag", "another_tag", "tag with spaces"},
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildAppMetadataEvent(meta, pubkey)

	// Check that special characters are preserved
	nameTag := event.Tags.GetFirst([]string{"name"})
	if nameTag == nil || (*nameTag)[1] != "Test App 日本語 🎉" {
		t.Errorf("name tag doesn't preserve unicode: %v", nameTag)
	}

	// Check content preserves special chars
	if event.Content != "Description with <html> & \"quotes\" and 'apostrophes'" {
		t.Errorf("content doesn't preserve special chars: %q", event.Content)
	}
}

// TestBuildReleaseEventEmptyChangelog tests release event with empty changelog
func TestBuildReleaseEventEmptyChangelog(t *testing.T) {
	meta := &ReleaseMetadata{
		PackageID:     "com.example.app",
		Version:       "1.0.0",
		Changelog:     "", // Empty changelog
		AssetEventIDs: []string{"abc123"},
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildReleaseEvent(meta, pubkey)

	// Content should be empty for empty changelog
	if event.Content != "" {
		t.Errorf("expected empty content, got %q", event.Content)
	}
}

// TestBuildReleaseEventMultilineChangelog tests release event with multiline changelog
func TestBuildReleaseEventMultilineChangelog(t *testing.T) {
	meta := &ReleaseMetadata{
		PackageID: "com.example.app",
		Version:   "1.0.0",
		Changelog: `# Version 1.0.0

- Bug fix 1
- Bug fix 2
- New feature

Thanks to all contributors!`,
		AssetEventIDs: []string{"abc123"},
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildReleaseEvent(meta, pubkey)

	// Multiline content should be preserved
	if event.Content != meta.Changelog {
		t.Errorf("changelog not preserved in content")
	}
}

// TestBuildSoftwareAssetEventNoSDKVersions tests asset event without SDK versions
func TestBuildSoftwareAssetEventNoSDKVersions(t *testing.T) {
	meta := &AssetMetadata{
		Identifier: "com.example.app",
		Version:    "1.0.0",
		SHA256:     "abc123",
		Size:       1024,
		URLs:       []string{"https://example.com/app.apk"},
		Platforms:  []string{"android-arm64-v8a"},
		// MinSDK and TargetSDK are 0
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildSoftwareAssetEvent(meta, pubkey)

	// SDK version tags should not be present when values are 0
	minTag := event.Tags.GetFirst([]string{"min_platform_version"})
	if minTag != nil {
		t.Error("min_platform_version should not be present when MinSDK is 0")
	}

	targetTag := event.Tags.GetFirst([]string{"target_platform_version"})
	if targetTag != nil {
		t.Error("target_platform_version should not be present when TargetSDK is 0")
	}
}

// TestBuildSoftwareAssetEventMultipleURLs tests asset event with multiple download URLs
func TestBuildSoftwareAssetEventMultipleURLs(t *testing.T) {
	meta := &AssetMetadata{
		Identifier: "com.example.app",
		Version:    "1.0.0",
		SHA256:     "abc123",
		Size:       1024,
		URLs: []string{
			"https://cdn1.example.com/app.apk",
			"https://cdn2.example.com/app.apk",
			"https://mirror.example.com/app.apk",
		},
		Platforms: []string{"android-arm64-v8a"},
	}

	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := BuildSoftwareAssetEvent(meta, pubkey)

	// All URLs should be present as url tags
	urlTags := event.Tags.GetAll([]string{"url"})
	if len(urlTags) != 3 {
		t.Errorf("expected 3 url tags, got %d", len(urlTags))
	}
}

// TestBuildEventSetWithChangelog keeps release notes on the release only.
func TestBuildEventSetWithChangelog(t *testing.T) {
	apkInfo := &apk.APKInfo{
		PackageID:   "com.example.app",
		VersionName: "1.0.0",
		VersionCode: 1,
		Label:       "Test App",
		SHA256:      "abc123",
		FilePath:    "/path/to/app.apk",
	}

	cfg := &config.Config{}
	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	changelog := "Fixed critical bug in payment processing"

	events := BuildEventSet(BuildEventSetParams{
		APKInfo:   apkInfo,
		Config:    cfg,
		Pubkey:    pubkey,
		Changelog: changelog,
	})

	// Release event should contain the changelog
	if events.Release.Content != changelog {
		t.Errorf("expected changelog %q in release content, got %q", changelog, events.Release.Content)
	}
	if len(events.SoftwareAssets) == 0 {
		t.Fatal("expected at least one software asset")
	}
	if events.SoftwareAssets[0].Content != "" {
		t.Errorf("expected empty asset content, got %q", events.SoftwareAssets[0].Content)
	}
}

// TestBuildEventSetMultipleArchitectures tests handling of multiple architectures
func TestBuildEventSetMultipleArchitectures(t *testing.T) {
	apkInfo := &apk.APKInfo{
		PackageID:     "com.example.app",
		VersionName:   "1.0.0",
		VersionCode:   1,
		Label:         "Universal App",
		SHA256:        "abc123",
		FilePath:      "/path/to/app.apk",
		Architectures: []string{"arm64-v8a", "armeabi-v7a", "x86", "x86_64"},
	}

	cfg := &config.Config{}
	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	events := BuildEventSet(BuildEventSetParams{
		APKInfo: apkInfo,
		Config:  cfg,
		Pubkey:  pubkey,
	})

	// Should have 4 platform tags in the app metadata
	fTags := filterExactTag(events.AppMetadata.Tags, "f")
	if len(fTags) != 4 {
		t.Errorf("expected 4 f tags for multi-arch APK, got %d", len(fTags))
	}

	// Verify architecture names are properly prefixed with android-
	expectedArches := map[string]bool{
		"android-arm64-v8a":   true,
		"android-armeabi-v7a": true,
		"android-x86":         true,
		"android-x86_64":      true,
	}

	for _, tag := range fTags {
		if len(tag) < 2 {
			t.Error("f tag missing value")
			continue
		}
		if !expectedArches[tag[1]] {
			t.Errorf("unexpected architecture %q", tag[1])
		}
	}
}

func TestBuildEventSetReleaseTimestampDefaultsToReleaseAndAssetOnly(t *testing.T) {
	apkInfo := &apk.APKInfo{
		PackageID:   "com.example.app",
		VersionName: "1.0.0",
		VersionCode: 1,
		Label:       "Test App",
		SHA256:      "abc123",
		FilePath:    "/path/to/app.apk",
	}

	cfg := &config.Config{}
	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	releaseTS := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	expectedTS := nostr.Timestamp(releaseTS.Unix())

	events := BuildEventSet(BuildEventSetParams{
		APKInfo:          apkInfo,
		Config:           cfg,
		Pubkey:           pubkey,
		ReleaseTimestamp: releaseTS,
	})

	if events.Release.CreatedAt != expectedTS {
		t.Errorf("expected release created_at %d, got %d", expectedTS, events.Release.CreatedAt)
	}
	if len(events.SoftwareAssets) == 0 {
		t.Fatal("expected at least one software asset")
	}
	if events.SoftwareAssets[0].CreatedAt != expectedTS {
		t.Errorf("expected asset created_at %d, got %d", expectedTS, events.SoftwareAssets[0].CreatedAt)
	}
	if events.AppMetadata.CreatedAt == expectedTS {
		t.Errorf("expected app metadata created_at to remain current time, got release timestamp %d", expectedTS)
	}
}

func TestBuildEventSetReleaseTimestampCanAlsoApplyToAppMetadata(t *testing.T) {
	apkInfo := &apk.APKInfo{
		PackageID:   "com.example.app",
		VersionName: "1.0.0",
		VersionCode: 1,
		Label:       "Test App",
		SHA256:      "abc123",
		FilePath:    "/path/to/app.apk",
	}

	cfg := &config.Config{}
	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	releaseTS := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	expectedTS := nostr.Timestamp(releaseTS.Unix())

	events := BuildEventSet(BuildEventSetParams{
		APKInfo:             apkInfo,
		Config:              cfg,
		Pubkey:              pubkey,
		ReleaseTimestamp:    releaseTS,
		AppCreatedAtRelease: true,
	})

	if events.Release.CreatedAt != expectedTS {
		t.Errorf("expected release created_at %d, got %d", expectedTS, events.Release.CreatedAt)
	}
	if len(events.SoftwareAssets) == 0 {
		t.Fatal("expected at least one software asset")
	}
	if events.SoftwareAssets[0].CreatedAt != expectedTS {
		t.Errorf("expected asset created_at %d, got %d", expectedTS, events.SoftwareAssets[0].CreatedAt)
	}
	if events.AppMetadata.CreatedAt != expectedTS {
		t.Errorf("expected app metadata created_at %d, got %d", expectedTS, events.AppMetadata.CreatedAt)
	}
}

func TestPlatformsFromAPKInfo(t *testing.T) {
	tests := []struct {
		name  string
		archs []string
		want  []string
	}{
		{"arm64 only", []string{"arm64-v8a"}, []string{"android-arm64-v8a"}},
		{
			"multiple sorted and de-duplicated",
			[]string{"x86_64", "arm64-v8a", "arm64-v8a", "armeabi-v7a"},
			[]string{"android-arm64-v8a", "android-armeabi-v7a", "android-x86_64"},
		},
		{
			"no native libs falls back to arm64 (consistent with IsArm64)",
			nil,
			[]string{"android-arm64-v8a"},
		},
		{"empty slice falls back to arm64", []string{}, []string{"android-arm64-v8a"}},
		{"blank architectures fall back to arm64", []string{"", "  "}, []string{"android-arm64-v8a"}},
		{"unknown arch keeps android- prefix", []string{"mips"}, []string{"android-mips"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := platformsFromAPKInfo(&apk.APKInfo{Architectures: tt.archs})
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("platformsFromAPKInfo(%v) = %v, want %v", tt.archs, got, tt.want)
			}
		})
	}
	if got := platformsFromAPKInfo(nil); !reflect.DeepEqual(got, []string{defaultPlatform}) {
		t.Errorf("platformsFromAPKInfo(nil) = %v, want [%s]", got, defaultPlatform)
	}
}

func TestEventsAlwaysHavePlatformTag(t *testing.T) {
	pubkey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	want := nostr.Tags{{"f", defaultPlatform}}

	app := BuildAppMetadataEvent(&AppMetadata{PackageID: "com.example.app", Name: "App"}, pubkey)
	if got := filterExactTag(app.Tags, "f"); !reflect.DeepEqual(got, want) {
		t.Errorf("app f tags = %v, want %v", got, want)
	}
	release := BuildReleaseEvent(&ReleaseMetadata{PackageID: "com.example.app", Version: "1"}, pubkey)
	if got := filterExactTag(release.Tags, "f"); !reflect.DeepEqual(got, want) {
		t.Errorf("release f tags = %v, want %v", got, want)
	}
	asset := BuildSoftwareAssetEvent(&AssetMetadata{Identifier: "com.example.app", Version: "1", SHA256: "abc"}, pubkey)
	if got := filterExactTag(asset.Tags, "f"); !reflect.DeepEqual(got, want) {
		t.Errorf("asset f tags = %v, want %v", got, want)
	}

	// A release's f tags are the assets' union. Assets that name no ABI
	// still leave the release with the default, replacing a stale f tag.
	set := &EventSet{
		Release: &nostr.Event{Tags: nostr.Tags{{"c", "main"}, {"f", "android-x86"}}},
		SoftwareAssets: []*nostr.Event{
			{Tags: nostr.Tags{{"i", "com.example.app"}, {"f", ""}}},
		},
	}
	set.UpdateReleasePlatforms()
	if got := filterExactTag(set.Release.Tags, "f"); !reflect.DeepEqual(got, want) {
		t.Errorf("updated release f tags = %v, want %v", got, want)
	}
}
