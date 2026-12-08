// Package release fetches, checks, and publishes Zapstore releases. The root
// zsp package re-exports its public API.
package release

import (
	"context"
	"crypto/x509"
	"errors"
	"sync"
	"time"

	internalnostr "github.com/zapstore/zsp/v2/internal/nostr"
)

// Config contains source resolution and publication metadata.
type Config struct {
	Fetch   FetchConfig
	Publish PublishConfig
}

// FetchConfig identifies and filters an APK release source.
type FetchConfig struct {
	Repository        string
	ReleaseSource     *ReleaseSource
	ReleaseFilter     string
	Match             string
	PrereleaseChannel string
	baseDir           string
}

// PublishConfig contains application metadata used to build NIP-82 events.
type PublishConfig struct {
	Channel               string
	Name                  string
	Summary               string
	Description           string
	Tags                  []string
	License               string
	Website               string
	Icon                  string
	Images                []string
	ReleaseNotes          string
	SupportedNIPs         []string
	MinAllowedVersion     string
	MinAllowedVersionCode int64
	// MetadataSources is nil for automatic source selection, empty to disable
	// metadata fetching, or non-empty to select explicit sources.
	MetadataSources []string
	baseDir         string
	// iconCandidates are metadata icon URLs, tried after the APK icon.
	iconCandidates []string
	// imageSets are screenshot lists from metadata sources, in source order.
	// Empty means use Images as the only list.
	imageSets [][]string
}

// ReleaseSource describes a local, forge, F-Droid, or web release source.
type ReleaseSource struct {
	URL              string
	LocalPath        string
	Type             string
	AssetURL         string
	VersionExtractor *Extractor
	AssetExtractor   *Extractor
}

// Extractor describes how to obtain a value from HTML, JSON, or headers.
type Extractor struct {
	URL       string
	Selector  string
	Attribute string
	Path      string
	Header    string
	Match     string
}

// FetchOptions controls per-fetch behavior such as HTTP cache use and progress reporting.
type FetchOptions struct {
	OnProgress func(Progress) `json:"-"`
	// SkipHTTPCache disables conditional requests. When false (the default),
	// Fetch sends stored validators (ETag, Last-Modified, Content-Length) and
	// returns ErrNoNewAPK if the source reports no change. Publish deletes
	// that cache only for Retryable failures. Use SkipHTTPCache when caller
	// or developer state changed.
	SkipHTTPCache bool `json:"skip_http_cache"`
	// HTTPCacheDir holds those validators. Empty uses the user cache
	// directory, which a sandboxed service may not be able to write.
	HTTPCacheDir string `json:"http_cache_dir,omitempty"`
	// MaxReleases is how many recent GitHub, GitLab, or Gitea releases to
	// scan for a usable APK. Zero uses the default of 10. The maximum is 100.
	MaxReleases int `json:"max_releases,omitempty"`
	// OnMoved is called once with the repository's new URL when its forge
	// permanently redirects the configured repository to another path, as
	// after a rename or a transfer. The fetch follows the redirect and does
	// not fail because of it. It is called synchronously and must return
	// quickly. Only GitHub, GitLab, and Gitea sources report it.
	OnMoved func(repository string) `json:"-"`
}

// APK is a downloaded and verified publication candidate.
type APK struct {
	Hash            string   `json:"hash"`
	Filename        string   `json:"filename"`
	SourceURL       string   `json:"source_url,omitempty"`
	Size            int64    `json:"size"`
	AppID           string   `json:"app_id"`
	VersionName     string   `json:"version_name"`
	VersionCode     int64    `json:"version_code"`
	MinSDK          int32    `json:"min_sdk"`
	TargetSDK       int32    `json:"target_sdk"`
	Name            string   `json:"name"`
	CertificateHash string   `json:"certificate_hash"`
	LineageHashes   []string `json:"lineage_hashes,omitempty"`
	Architectures   []string `json:"architectures"`

	// CertificateSubject is the signing certificate's subject as Go prints it:
	// RDNs most specific first, joined by commas without spaces.
	CertificateSubject string `json:"certificate_subject,omitempty"`
	// SourceStampHash and FrostingHash are the SHA-256 (hex, lowercase) of the
	// signing block's source stamp certificate and Play frosting key, or empty.
	// Google Play adds both to what it delivers.
	SourceStampHash string `json:"source_stamp_hash,omitempty"`
	FrostingHash    string `json:"frosting_hash,omitempty"`

	// ReleaseTag, ReleaseName, ReleaseNotes, and ReleasePrerelease describe the
	// source release the APK came from, as its forge reports them. They are
	// empty or false for a source with no releases, such as a local file or a
	// direct URL. They inform a caller and never reach a published event.
	ReleaseTag        string `json:"release_tag,omitempty"`
	ReleaseName       string `json:"release_name,omitempty"`
	ReleaseNotes      string `json:"release_notes,omitempty"`
	ReleasePrerelease bool   `json:"release_prerelease,omitempty"`

	ownership   *apkOwnership
	fetchConfig FetchConfig
	verified    verifiedAPK
}

// verifiedAPK is the immutable Fetch result used by Publish. APK's exported
// fields are inspection copies and must not influence a signed publication.
type verifiedAPK struct {
	hash            string
	filename        string
	size            int64
	appID           string
	versionCode     int64
	certificateHash string
	lineageHashes   []string
	certificates    []*x509.Certificate // oldest first, ending at the signer
	originalURL     string
	releaseNotes    string
	releaseVersion  string
	releasedAt      time.Time
}

// certificateHashes is the signer and its ancestors.
func (v verifiedAPK) certificateHashes() []string {
	out := make([]string, 0, 1+len(v.lineageHashes))
	if v.certificateHash != "" {
		out = append(out, v.certificateHash)
	}
	return append(out, v.lineageHashes...)
}

// apkOwnership is shared by all copies of an APK value. In particular, it
// prevents a copied APK from becoming a second apparent owner of one managed
// temporary file.
type apkOwnership struct {
	mu             sync.Mutex
	path           string
	tempDir        string
	managed        bool
	closed         bool
	publishing     bool
	closeRequested bool
	clearHTTPCache func() error
}

// Progress reports a synchronous operation update.
type Progress struct {
	Operation string `json:"operation"`
	// Phase is "warning" for a safe candidate-rejection diagnostic; in that
	// case Target contains the diagnostic and numeric fields are zero.
	Phase     string `json:"phase"`
	Target    string `json:"target"`
	Completed int64  `json:"completed"`
	Total     int64  `json:"total"`
}

// PublishOptions controls proof checks, event construction, and publication.
type PublishOptions struct {
	Channel      string   `json:"channel"`
	BlossomURL   string   `json:"blossom_url"`
	Relays       []string `json:"relays"`
	Commit       string   `json:"commit"`
	SkipAppEvent bool     `json:"skip_app_event"`
	// JoinExistingApp publishes only the release when the relays already hold
	// a kind 32267 for the app from another key: the release's `a` tag names
	// that event, so its metadata and its comment coordinate stay. The relay
	// accepts it only when that key is the app's active developer. With no
	// such event the app event is published as usual. A failed lookup stops
	// the publish.
	JoinExistingApp      bool           `json:"join_existing_app"`
	SkipMediaCompression bool           `json:"skip_media_compression"`
	SkipProofCheck       bool           `json:"skip_proof_check"`
	OverwriteRelease     bool           `json:"overwrite_release"`
	OverwriteAppEvent    bool           `json:"overwrite_app_event"`
	AppCreatedAtRelease  bool           `json:"app_created_at_release"`
	Preview              bool           `json:"preview"`
	BrowserPort          int            `json:"browser_port"`
	OnProgress           func(Progress) `json:"-"`
	// APKCacheDir, when set, receives a copy of the verified APK as
	// <sha256>.apk before any event is sent, so a relay on the same host reads
	// it there instead of downloading it. The caller prunes the directory.
	APKCacheDir string `json:"apk_cache_dir"`
	// ProofSigner, when set, creates or renews the signer's C1 proof during
	// Publish. It is not used when another key owns the active proof.
	ProofSigner ProofSigner `json:"-"`
}

// ProofSigner signs the NIP-C1 proof message with the APK certificate key.
type ProofSigner interface {
	SignProof(ctx context.Context, createdAt, expiry int64) (ProofSignature, error)
}

// ProofSignature is a certificate signature over the C1 proof message.
type ProofSignature struct {
	PublicKey       string // Nostr public key named in the message, lowercase hex
	CertificateHash string // SHA-256 of the certificate DER, lowercase hex
	Signature       []byte // ASN.1 DER ECDSA or PKCS#1 v1.5, both over SHA-256
}

// EventIDs identifies the events produced for a publication.
type EventIDs struct {
	Application string   `json:"application"`
	Release     string   `json:"release"`
	Assets      []string `json:"assets"`
}

// Outbox holds a pubkey's NIP-65 write relays and BUD-03 Blossom servers.
type Outbox = internalnostr.Outbox

// PublishResult records all known upload and relay outcomes.
type PublishResult struct {
	ID              string        `json:"id"`
	Status          string        `json:"status"`
	AppID           string        `json:"app_id"`
	Signer          string        `json:"signer,omitempty"`
	CertificateHash string        `json:"certificate_hash"`
	LineageHashes   []string      `json:"lineage_hashes,omitempty"`
	Events          EventIDs      `json:"events"`
	Uploads         []BlobResult  `json:"uploads"`
	Relays          []RelayResult `json:"relays"`
	Outbox          Outbox        `json:"outbox,omitzero"`
	Warnings        []string      `json:"warnings"`
}

// BlobResult records one Blossom upload outcome.
type BlobResult struct {
	URL      string `json:"url"`
	Hash     string `json:"hash"`
	Size     int64  `json:"size"`
	Type     string `json:"type"`
	Uploaded int64  `json:"uploaded"`
	Accepted bool   `json:"accepted"`
	Message  string `json:"message,omitempty"`
}

// RelayResult records one event's outcome at one relay.
type RelayResult struct {
	RelayURL  string `json:"relay_url"`
	EventID   string `json:"event_id"`
	Accepted  bool   `json:"accepted"`
	Duplicate bool   `json:"duplicate"`
	// Pending is an accepted release the relay does not serve yet. Zapstore's
	// relay holds a listing until it has read the APK, then promotes or
	// refuses it.
	Pending bool   `json:"pending,omitempty"`
	Message string `json:"message,omitempty"`
}

// Error is an operation error that tells callers whether identical input may
// succeed when retried.
type Error interface {
	error
	Retryable() bool
}

// Public error classes support errors.Is classification.
var (
	ErrInvalidConfig        = errors.New("config is invalid")
	ErrSourceFailed         = errors.New("source failed")
	ErrTooManyCandidates    = errors.New("too many APK candidates")
	ErrNoAPK                = errors.New("no APK found")
	ErrNoNewAPK             = errors.New("no new APKs")
	ErrInvalidAPK           = errors.New("APK is invalid")
	ErrAPKNotChecked        = errors.New("APK was not returned by Fetch")
	ErrAPKSelectionRequired = errors.New("APK selection required")
	ErrProofRequired        = errors.New("active proof required")
	ErrProofUnauthorized    = errors.New("signer is not authorized by the proof")
	ErrSigner               = errors.New("signer is unavailable")
	ErrAlreadyPublished     = errors.New("release already published")
	ErrReleaseDowngrade     = errors.New("release version code is a downgrade")
	ErrUploadRejected       = errors.New("blob upload rejected")
	ErrPublishRejected      = errors.New("relay publication rejected")
	ErrRateLimited          = errors.New("rate limited")
	ErrTemporaryFailure     = errors.New("temporary failure")
	ErrListUnsupported      = errors.New("source does not list releases")
	ErrRangeUnsupported     = errors.New("server does not support range requests")
)
