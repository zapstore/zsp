package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zapstore/zsp/v2"
	"github.com/zapstore/zsp/v2/internal/cli"
	"github.com/zapstore/zsp/v2/internal/config"
	"github.com/zapstore/zsp/v2/internal/hotbox"
	"github.com/zapstore/zsp/v2/internal/ui"
	"golang.org/x/term"
)

type hotboxSigner struct{ client hotbox.Client }

func (s hotboxSigner) SignProof(ctx context.Context, createdAt, expiry int64) (zsp.ProofSignature, error) {
	proof, err := s.client.SignProof(ctx, createdAt, expiry)
	return zsp.ProofSignature{PublicKey: proof.PublicKey, CertificateHash: proof.CertificateHash, Signature: proof.Signature}, err
}

// hotboxProofSigner returns a C1 proof signer when HOTBOX_SOCKET and HOTBOX_PIN are set.
func hotboxProofSigner() zsp.ProofSigner {
	socket, pin := config.GetHotbox()
	if socket == "" {
		return nil
	}
	return hotboxSigner{client: hotbox.Client{Socket: socket, PIN: pin}}
}

type cliErrorDocument struct {
	OK        bool               `json:"ok"`
	Operation string             `json:"operation"`
	Error     cliErrorBody       `json:"error"`
	Result    *publishResultBody `json:"result,omitempty"`
}

type publishResultBody struct {
	Status string `json:"status"`
	ID     string `json:"id,omitempty"`
}

type cliErrorBody struct {
	Code      string         `json:"code"`
	Summary   string         `json:"summary"`
	Detail    string         `json:"detail,omitempty"`
	Retryable bool           `json:"retryable"`
	Context   map[string]any `json:"context,omitempty"`
	NextStep  *cliNextStep   `json:"next_step"`
}

type cliNextStep struct {
	Command       string `json:"command"`
	Reason        string `json:"reason"`
	RequiresHuman bool   `json:"requires_human,omitempty"`
}

type codedError interface {
	Code() string
}

type cliOperationError struct {
	code    string
	message string
	cause   error
}

func (e *cliOperationError) Error() string { return e.message }
func (e *cliOperationError) Code() string  { return e.code }
func (e *cliOperationError) Unwrap() error { return e.cause }

func publishCommand(ctx context.Context, opts *cli.Options) int {
	config, err := loadPublicConfig(opts)
	if err != nil {
		return writePublishError(opts, err, nil)
	}
	var fetchWarnings []string
	reporter := ui.NewProgressReporter(os.Stderr, opts.ShouldShowSpinners() && !opts.Global.NoColor && term.IsTerminal(int(os.Stderr.Fd())))
	defer reporter.Finish()
	progress := func(progress zsp.Progress) {
		if progress.Phase == "warning" {
			fetchWarnings = append(fetchWarnings, progress.Target)
		}
		if !opts.Publish.Quiet && !opts.Global.JSON {
			reporter.Report(progress)
		}
	}
	candidates, err := zsp.Fetch(ctx, config.Fetch, zsp.FetchOptions{
		OnProgress:    progress,
		SkipHTTPCache: opts.Publish.OverwriteRelease,
	})
	if err != nil {
		return writePublishError(opts, err, nil)
	}
	defer closeCandidates(candidates)

	selected, err := selectPublicAPK(opts, candidates)
	if err != nil {
		return writePublishError(opts, err, candidates)
	}
	result, err := zsp.Publish(ctx, config.Publish, selected, zsp.PublishOptions{
		Channel:              opts.Publish.Channel,
		Commit:               opts.Publish.Commit,
		SkipAppEvent:         opts.Publish.SkipAppEvent,
		SkipMediaCompression: opts.Publish.NoCompress,
		OverwriteRelease:     opts.Publish.OverwriteRelease,
		OverwriteAppEvent:    opts.Publish.OverwriteAppEvent,
		AppCreatedAtRelease:  opts.Publish.AppCreatedAtRelease,
		Preview:              !opts.Publish.SkipPreview && !opts.Publish.Quiet && !opts.Global.JSON && term.IsTerminal(int(os.Stdin.Fd())),
		BrowserPort:          opts.Publish.Port,
		OnProgress:           progress,
		ProofSigner:          hotboxProofSigner(),
	})
	if err != nil {
		if result != nil {
			result.Warnings = append(fetchWarnings, result.Warnings...)
		}
		return writePublishError(opts, err, []*zsp.APK{selected}, result)
	}
	result.Warnings = append(fetchWarnings, result.Warnings...)
	return writePublishSuccess(ctx, opts, result, selected)
}

func loadPublicConfig(opts *cli.Options) (zsp.Config, error) {
	var config zsp.Config
	if len(opts.Args) > 1 {
		return config, &cliOperationError{
			code:    "invalid_arguments",
			message: string(opts.Command) + " accepts at most one path",
			cause:   zsp.ErrInvalidConfig,
		}
	}
	if len(opts.Args) == 1 && strings.HasSuffix(strings.ToLower(opts.Args[0]), ".apk") {
		if opts.Command != cli.CommandCheck {
			return config, &cliOperationError{
				code:    "invalid_arguments",
				message: "publish reads zapstore.yaml; set release_source to the APK path",
				cause:   zsp.ErrInvalidConfig,
			}
		}
		absolute, err := filepath.Abs(opts.Args[0])
		if err != nil {
			return config, &cliOperationError{code: "invalid_arguments", message: "invalid APK path", cause: zsp.ErrInvalidConfig}
		}
		if _, err := os.Stat(absolute); err != nil {
			return config, &cliOperationError{code: "invalid_arguments", message: "APK file not found", cause: zsp.ErrInvalidConfig}
		}
		config.Fetch.ReleaseSource = &zsp.ReleaseSource{LocalPath: absolute}
	} else {
		path := "zapstore.yaml"
		if len(opts.Args) == 1 {
			path = opts.Args[0]
		}
		loaded, err := zsp.LoadConfig(path)
		if err != nil {
			return config, err
		}
		config = loaded
	}
	if opts.Publish.RepoURL != "" {
		config.Fetch.Repository = normalizeRepoURL(opts.Publish.RepoURL)
	}
	if opts.Publish.ReleaseSource != "" {
		value := opts.Publish.ReleaseSource
		if !strings.Contains(value, "://") {
			if absolute, pathErr := filepath.Abs(value); pathErr == nil {
				if _, statErr := os.Stat(absolute); statErr == nil {
					config.Fetch.ReleaseSource = &zsp.ReleaseSource{LocalPath: absolute}
				} else {
					config.Fetch.ReleaseSource = &zsp.ReleaseSource{URL: normalizeRepoURL(value)}
				}
			}
		} else {
			config.Fetch.ReleaseSource = &zsp.ReleaseSource{URL: value}
		}
	}
	if opts.Publish.Match != "" {
		config.Fetch.Match = opts.Publish.Match
	}
	if opts.Publish.ReleaseFilter != "" {
		config.Fetch.ReleaseFilter = opts.Publish.ReleaseFilter
	}
	if opts.Publish.PrereleaseChannel != "" {
		config.Fetch.PrereleaseChannel = opts.Publish.PrereleaseChannel
	}
	if len(opts.Publish.Metadata) > 0 {
		config.Publish.MetadataSources = append([]string(nil), opts.Publish.Metadata...)
	}
	if opts.Publish.SkipMetadata {
		config.Publish.MetadataSources = []string{}
	}
	return config, nil
}

func normalizeRepoURL(value string) string {
	if strings.Contains(value, "://") {
		return value
	}
	return "https://" + value
}

func selectPublicAPK(opts *cli.Options, candidates []*zsp.APK) (*zsp.APK, error) {
	return selectPublicAPKWithPrompt(
		opts,
		candidates,
		"Select the APK to publish",
		"Each candidate was downloaded and signature-verified.",
	)
}

func selectAPKForAppSetup(candidates []*zsp.APK) (*zsp.APK, error) {
	return selectPublicAPKWithPrompt(
		&cli.Options{},
		candidates,
		"Select the certificate that identifies your app",
		"Used to verify the app's package and signing certificate. This does not pin the APK in zapstore.yaml.",
	)
}

func selectPublicAPKWithPrompt(opts *cli.Options, candidates []*zsp.APK, title, description string) (*zsp.APK, error) {
	if opts.Publish.APKHash != "" {
		for index := range candidates {
			if candidates[index].Hash == strings.ToLower(opts.Publish.APKHash) {
				return candidates[index], nil
			}
		}
		return nil, &cliOperationError{
			code: "apk_not_checked", message: fmt.Sprintf("no verified APK has hash %s", opts.Publish.APKHash),
			cause: zsp.ErrAPKNotChecked,
		}
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	choices := apkSelectionChoices(candidates)
	if !term.IsTerminal(int(os.Stdin.Fd())) || opts.Publish.Quiet || opts.Global.JSON {
		return nil, &cliOperationError{
			code: "apk_selection_required", message: "multiple verified APKs require --apk-hash",
			cause: zsp.ErrAPKSelectionRequired,
		}
	}
	selected, err := ui.SelectChoiceField(title, description, choices)
	if err != nil {
		return nil, err
	}
	for _, candidate := range candidates {
		if candidate.Hash == selected {
			return candidate, nil
		}
	}
	return nil, &cliOperationError{
		code: "apk_not_checked", message: "selected APK is unavailable",
		cause: zsp.ErrAPKNotChecked,
	}
}

func apkSelectionChoices(candidates []*zsp.APK) []ui.SelectChoice {
	choices := make([]ui.SelectChoice, 0, len(candidates))
	for _, candidate := range candidates {
		label := candidate.Filename
		if candidate.CertificateHash != "" {
			label = candidate.CertificateHash + "\n  " + candidate.Filename
		}
		choices = append(choices, ui.SelectChoice{Label: label, Value: candidate.Hash})
	}
	return choices
}

func closeCandidates(candidates []*zsp.APK) {
	for _, candidate := range candidates {
		_ = candidate.Close()
	}
}

func writePublishSuccess(ctx context.Context, opts *cli.Options, result *zsp.PublishResult, selected *zsp.APK) int {
	if opts.Global.JSON {
		if result.Warnings == nil {
			result.Warnings = []string{}
		}
		_ = json.NewEncoder(os.Stdout).Encode(struct {
			OK          bool     `json:"ok"`
			Operation   string   `json:"operation"`
			ID          string   `json:"id"`
			Status      string   `json:"status"`
			AppID       string   `json:"app_id"`
			VersionName string   `json:"version_name"`
			VersionCode int64    `json:"version_code"`
			Warnings    []string `json:"warnings"`
		}{true, "publish", result.ID, result.Status, selected.AppID, selected.VersionName, selected.VersionCode, result.Warnings})
		return 0
	}
	title, notes := publishOutcome(result)
	ui.WritePanel(os.Stdout, "success", title, []ui.KeyValue{
		{Key: "App", Value: selected.AppID},
		{Key: "Version", Value: fmt.Sprintf("%s (%d)", selected.VersionName, selected.VersionCode)},
		{Key: "Release", Value: result.ID},
	}, notes)
	if !opts.Publish.Quiet {
		configuredRelays := relaysFromEnv()
		outbox := fetchCLIOutbox(ctx, pubkeyFromLocalSignWith(), configuredRelays)
		if note := outboxAwarenessNote(outbox, configuredRelays, blossomFromEnv()); note != "" {
			fmt.Fprintln(os.Stdout, ui.StatusLine("info", note))
		}
	}
	for _, warning := range result.Warnings {
		ui.WritePanel(os.Stderr, "warning", "Publish warning", nil, []string{warning})
	}
	return 0
}

// publishOutcome is the success panel title, and for a pending release what
// to do next.
func publishOutcome(result *zsp.PublishResult) (string, []string) {
	if result.Status != "pending" {
		return "Release published", nil
	}
	return "Release pending", []string{
		"The relay holds the release until it has read the APK, then lists or refuses it.",
		"Run zsp publish again in a few minutes to see which.",
	}
}

// apkCandidate is how JSON names an APK a caller must choose between.
type apkCandidate struct {
	Filename        string `json:"filename"`
	Hash            string `json:"hash"`
	VersionCode     int64  `json:"version_code"`
	CertificateHash string `json:"certificate_hash"`
}

func apkCandidates(candidates []*zsp.APK) []apkCandidate {
	result := make([]apkCandidate, len(candidates))
	for index, candidate := range candidates {
		result[index] = apkCandidate{candidate.Filename, candidate.Hash, candidate.VersionCode, candidate.CertificateHash}
	}
	return result
}

func buildPublishErrorBody(opts *cli.Options, err error, candidates []*zsp.APK) cliErrorBody {
	code := publishErrorCode(err)
	retryable := false
	var operationError zsp.Error
	if errors.As(err, &operationError) {
		retryable = operationError.Retryable()
	}
	body := cliErrorBody{Code: code, Summary: safeSummary(code), Detail: ui.SanitizeErrorMessage(err), Retryable: retryable}
	command := "zsp " + string(opts.Command)
	switch code {
	case "proof_required":
		if len(candidates) == 1 {
			body.Context = map[string]any{"certificate_hash": candidates[0].CertificateHash}
		}
		body.NextStep = &cliNextStep{Command: "zsp", Reason: "Prove the app is yours.", RequiresHuman: true}
	case "proof_unauthorized":
		body.NextStep = &cliNextStep{Command: "zsp", Reason: "SIGN_WITH isn't the proof's owner or delegate. The owner can name it as delegate under CI/CD publishing.", RequiresHuman: true}
	case "apk_selection_required":
		body.Context = map[string]any{"candidates": apkCandidates(candidates)}
		body.NextStep = &cliNextStep{Command: command + " --apk-hash <hash>", Reason: "Select one verified APK by its hash."}
	case "no_new_apk":
		body.NextStep = &cliNextStep{Command: "zsp publish --overwrite-release", Reason: "Download the source again even though it looks unchanged."}
	case "release_already_published":
		body.NextStep = &cliNextStep{Command: "zsp publish --overwrite-release", Reason: "Replace this version code, for example after updating zapstore.yaml."}
	}
	return body
}

func writePublishError(opts *cli.Options, err error, candidates []*zsp.APK, partial ...*zsp.PublishResult) int {
	body := buildPublishErrorBody(opts, err, candidates)
	code := body.Code
	command := "zsp " + string(opts.Command)
	var result *publishResultBody
	if len(partial) > 0 && partial[0] != nil {
		result = &publishResultBody{Status: partial[0].Status, ID: partial[0].ID}
	}
	if opts.Global.JSON {
		_ = json.NewEncoder(os.Stderr).Encode(cliErrorDocument{OK: false, Operation: string(opts.Command), Error: body, Result: result})
	} else {
		ui.WritePanel(os.Stderr, "error", safeSummary(code), nil, []string{ui.SanitizeErrorMessage(err)})
		if code == "proof_required" {
			fmt.Fprintln(os.Stderr, ui.StatusLine("info", ui.RenderCommand("zsp")))
			fmt.Fprintln(os.Stderr, ui.StatusLine("info", "Or run hotbox and add its HOTBOX_SOCKET and HOTBOX_PIN to .env; zsp publish then creates the proof"))
		} else if code == "apk_selection_required" {
			for _, candidate := range candidates {
				fmt.Fprintln(os.Stderr, ui.StatusLine("info", candidate.Filename+" "+candidate.Hash))
			}
			fmt.Fprintln(os.Stderr, ui.StatusLine("info", ui.RenderCommand(command+" --apk-hash <hash>")))
		} else if code == "no_new_apk" || code == "release_already_published" {
			fmt.Fprintln(os.Stderr, ui.StatusLine("info", ui.RenderCommand("zsp publish --overwrite-release")))
		}
	}
	if errors.Is(err, context.Canceled) {
		return 130
	}
	return 1
}

func publishErrorCode(err error) string {
	var coded codedError
	if errors.As(err, &coded) && coded.Code() != "" {
		return coded.Code()
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, zsp.ErrAlreadyPublished):
		return "release_already_published"
	case errors.Is(err, zsp.ErrReleaseDowngrade):
		return "release_downgrade"
	case errors.Is(err, zsp.ErrAPKNotChecked):
		return "apk_not_checked"
	case errors.Is(err, zsp.ErrAPKSelectionRequired):
		return "apk_selection_required"
	case errors.Is(err, zsp.ErrProofRequired):
		return "proof_required"
	case errors.Is(err, zsp.ErrProofUnauthorized):
		return "proof_unauthorized"
	case errors.Is(err, zsp.ErrSigner):
		return "signer_unavailable"
	case errors.Is(err, zsp.ErrUploadRejected):
		return "upload_rejected"
	case errors.Is(err, zsp.ErrPublishRejected):
		return "publish_rejected"
	case errors.Is(err, zsp.ErrInvalidConfig):
		return "invalid_arguments"
	case errors.Is(err, zsp.ErrSourceFailed):
		return "source_failed"
	case errors.Is(err, zsp.ErrNoAPK):
		return "no_apk"
	case errors.Is(err, zsp.ErrNoNewAPK):
		return "no_new_apk"
	case errors.Is(err, zsp.ErrTooManyCandidates):
		return "too_many_candidates"
	case errors.Is(err, zsp.ErrInvalidAPK):
		return "invalid_apk"
	case errors.Is(err, zsp.ErrRateLimited):
		return "rate_limited"
	case errors.Is(err, zsp.ErrTemporaryFailure):
		return "temporary_failure"
	default:
		return "publish_failed"
	}
}

func safeSummary(code string) string {
	switch code {
	case "proof_required":
		return "No active proof was found for this certificate."
	case "release_already_published":
		return "This Android version code is already published."
	case "release_downgrade":
		return "The selected APK has a lower Android version code than a published release."
	case "apk_selection_required":
		return "Multiple verified APKs require an explicit selection."
	case "apk_not_checked":
		return "The requested APK hash is not among the verified candidates."
	case "invalid_arguments":
		return "The command arguments are invalid."
	case "invalid_config":
		return "The release configuration is invalid."
	case "source_failed":
		return "The release source could not be read."
	case "no_apk":
		return "No APK passed source filtering and verification."
	case "no_new_apk":
		return "The release source has not changed since the last fetch."
	case "too_many_candidates":
		return "More than ten APK candidates matched; narrow the match pattern."
	case "invalid_apk":
		return "The selected APK is invalid, unsigned, or changed after verification."
	case "rate_limited":
		return "A remote service rate-limited the operation."
	case "temporary_failure":
		return "A temporary network or remote-service failure stopped the operation."
	case "cancelled":
		return "The operation was cancelled."
	default:
		return "The publish operation failed."
	}
}
