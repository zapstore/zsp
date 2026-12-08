package main

import (
	"context"
	"net/url"
	"strings"

	"github.com/zapstore/zsp/v2/internal/config"
	nostrpkg "github.com/zapstore/zsp/v2/internal/nostr"
)

const zapstoreBlossomHost = "cdn.zapstore.dev"

func fetchCLIOutbox(ctx context.Context, pubkey string, configuredRelays []string) nostrpkg.Outbox {
	if pubkey == "" {
		return nostrpkg.Outbox{}
	}
	discovery := nostrpkg.DiscoveryRelays(configuredRelays)
	if len(discovery) == 0 {
		return nostrpkg.Outbox{}
	}
	return nostrpkg.FetchOutbox(ctx, pubkey, discovery)
}

func blossomFromEnv() string {
	return config.GetEnv("BLOSSOM_URL")
}

func pubkeyFromLocalSignWith() string {
	signWith, err := config.GetSignWith()
	if err != nil || !strings.HasPrefix(signWith, "nsec1") {
		return ""
	}
	signer, err := nostrpkg.NewNsecSigner(signWith)
	if err != nil {
		return ""
	}
	defer signer.Close()
	return signer.PublicKey()
}

// outboxAwarenessNote returns a short, non-blocking nudge when a publisher is
// relying solely on Zapstore's default relay or Blossom server (neither
// configured via env nor declared in kind 10002 / kind 10063). It returns ""
// when running against local-only relays or when both are already diversified.
func outboxAwarenessNote(outbox nostrpkg.Outbox, configuredRelays []string, configuredBlossom string) string {
	if len(nostrpkg.DiscoveryRelays(configuredRelays)) == 0 {
		return ""
	}
	hasAltRelay := hasNonZapstoreRelay(configuredRelays) || hasNonZapstoreRelay(outbox.WriteRelays)
	hasAltBlossom := isNonZapstoreBlossom(configuredBlossom) || hasNonZapstoreBlossom(outbox.BlossomServers)

	switch {
	case hasAltRelay && hasAltBlossom:
		return ""
	case !hasAltRelay && !hasAltBlossom:
		return "Tip: Zapstore v2.1 will read listings from your own relays (kind 10002) and Blossom servers (kind 10063). Publish those lists or configure RELAYS and BLOSSOM_URL."
	case !hasAltRelay:
		return "Tip: Zapstore v2.1 will read listings from your own NIP-65 write relays (kind 10002). Publish a kind 10002 list or add relays to RELAYS."
	default:
		return "Tip: Zapstore v2.1 will read media and local APKs from your own Blossom servers (kind 10063). Publish a kind 10063 list or set BLOSSOM_URL."
	}
}

func hasNonZapstoreRelay(relays []string) bool {
	for _, relayURL := range relays {
		parsed, err := url.Parse(strings.TrimSpace(relayURL))
		if err != nil || parsed.Hostname() == "" {
			continue
		}
		if !strings.EqualFold(parsed.Hostname(), zapstoreRelayHost) {
			return true
		}
	}
	return false
}

func hasNonZapstoreBlossom(servers []string) bool {
	for _, serverURL := range servers {
		if isNonZapstoreBlossom(serverURL) {
			return true
		}
	}
	return false
}

func isNonZapstoreBlossom(serverURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || parsed.Hostname() == "" {
		return false
	}
	return !strings.EqualFold(parsed.Hostname(), zapstoreBlossomHost)
}
