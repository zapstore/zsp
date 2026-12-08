package release

import (
	"context"
	"strings"
	"sync"
	"time"

	gonostr "github.com/nbd-wtf/go-nostr"
	"github.com/zapstore/zsp/v2/internal/blossom"
	internalnostr "github.com/zapstore/zsp/v2/internal/nostr"
)

const (
	maxOutboxBlossomServers = 3
	maxOutboxRelays         = 5
	outboxRelayTimeout      = 10 * time.Second
	outboxMediaTimeout      = 30 * time.Second
	outboxAPKTimeout        = 2 * time.Minute
)

type outboxMirrorInput struct {
	pubkey         string
	primaryBlossom string
	primaryRelays  []string
	blobs          []preparedBlob
	apkPath        string
	verified       verifiedAPK
	events         *internalnostr.EventSet
	proofEvent     *gonostr.Event
	signer         internalnostr.Signer
	options        PublishOptions
}

// mirrorToOutbox best-effort mirrors uploaded blobs and signed events to the
// signer's NIP-65 write relays (kind 10002) and BUD-03 Blossom servers (kind
// 10063), returning the discovered outbox. It never fails a publish: any
// complete mirror failure becomes a warning.
func mirrorToOutbox(ctx context.Context, in outboxMirrorInput) (internalnostr.Outbox, []string) {
	if in.options.SkipProofCheck || in.pubkey == "" || ctx.Err() != nil {
		return internalnostr.Outbox{}, nil
	}
	discovery := internalnostr.DiscoveryRelays(in.primaryRelays)
	if len(discovery) == 0 {
		return internalnostr.Outbox{}, nil
	}
	outbox := internalnostr.FetchOutbox(ctx, in.pubkey, discovery)
	var warnings []string

	extraServers := extraOutboxTargets(outbox.BlossomServers, []string{in.primaryBlossom}, maxOutboxBlossomServers)
	if len(extraServers) > 0 && (len(in.blobs) > 0 || in.verified.originalURL == "") {
		if !mirrorBlobsToOutbox(ctx, extraServers, in) {
			warnings = append(warnings, "couldn't mirror files to your Blossom servers (kind 10063)")
		}
	}

	extraRelays := extraOutboxTargets(outbox.WriteRelays, in.primaryRelays, maxOutboxRelays)
	if len(extraRelays) > 0 {
		if !mirrorEventsToOutbox(ctx, extraRelays, in.events, in.proofEvent) {
			warnings = append(warnings, "couldn't mirror events to your NIP-65 write relays (kind 10002)")
		}
	}
	return outbox, warnings
}

func mirrorBlobsToOutbox(ctx context.Context, servers []string, in outboxMirrorInput) bool {
	timeout := outboxMediaTimeout
	if in.verified.originalURL == "" {
		timeout = outboxAPKTimeout
	}
	uploadCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var (
		mu       sync.Mutex
		anyClean bool
		wg       sync.WaitGroup
	)
	for _, serverURL := range servers {
		wg.Go(func() {
			client := blossom.NewClient(serverURL)
			ok := true
			for _, blob := range in.blobs {
				if _, err := client.UploadBytes(uploadCtx, blob.data, blob.hash, blob.mimeType, in.signer); err != nil {
					ok = false
					break
				}
			}
			if ok && in.verified.originalURL == "" {
				if _, err := client.Upload(uploadCtx, in.apkPath, in.verified.hash, in.signer, nil); err != nil {
					ok = false
				}
			}
			if ok {
				mu.Lock()
				anyClean = true
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return anyClean
}

func mirrorEventsToOutbox(ctx context.Context, relays []string, events *internalnostr.EventSet, proofEvent *gonostr.Event) bool {
	pubCtx, cancel := context.WithTimeout(ctx, outboxRelayTimeout)
	defer cancel()

	ordered := make([]*gonostr.Event, 0, len(events.SoftwareAssets)+3)
	if events.AppMetadata != nil {
		ordered = append(ordered, events.AppMetadata)
	}
	ordered = append(ordered, events.SoftwareAssets...)
	if events.Release != nil {
		ordered = append(ordered, events.Release)
	}
	if proofEvent != nil {
		ordered = append(ordered, proofEvent)
	}

	publisher := internalnostr.NewPublisher(relays)
	acceptedRelease := false
	for _, ev := range ordered {
		results := publisher.Publish(pubCtx, ev)
		if ev == events.Release {
			for _, res := range results {
				if res.Success || res.IsDuplicate {
					acceptedRelease = true
					break
				}
			}
		}
	}
	return acceptedRelease
}

// extraOutboxTargets returns up to limit unique URLs from candidates that are
// not already present in existing (case-insensitive, trailing-slash insensitive).
func extraOutboxTargets(candidates, existing []string, limit int) []string {
	skip := make(map[string]struct{}, len(existing))
	for _, raw := range existing {
		skip[normalizeTargetKey(raw)] = struct{}{}
	}
	var out []string
	for _, raw := range candidates {
		key := normalizeTargetKey(raw)
		if key == "" {
			continue
		}
		if _, exists := skip[key]; exists {
			continue
		}
		skip[key] = struct{}{}
		out = append(out, strings.TrimRight(strings.TrimSpace(raw), "/"))
		if len(out) >= limit {
			break
		}
	}
	return out
}

func normalizeTargetKey(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
}
