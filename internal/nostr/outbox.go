package nostr

import (
	"context"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nbd-wtf/go-nostr"
	"github.com/zapstore/zsp/v2/internal/netpolicy"
)

const (
	// KindRelayList is the NIP-65 relay list metadata event kind.
	KindRelayList = 10002
	// KindBlossomServers is the BUD-03 user Blossom server list event kind.
	KindBlossomServers = 10063

	outboxQueryTimeout = 5 * time.Second
)

// DefaultDiscoveryRelays are public relays queried for a publisher's kind 10002
// and kind 10063 lists when zsp is targeting public relays.
var DefaultDiscoveryRelays = []string{
	"wss://purplepag.es",
	"wss://relay.primal.net",
	"wss://relay.damus.io",
}

// Outbox holds a pubkey's NIP-65 write relays and BUD-03 Blossom servers.
type Outbox struct {
	WriteRelays    []string `json:"write_relays,omitempty"`
	BlossomServers []string `json:"blossom_servers,omitempty"`
}

// IsZero reports whether neither list has any entries.
func (o Outbox) IsZero() bool {
	return len(o.WriteRelays) == 0 && len(o.BlossomServers) == 0
}

// DiscoveryRelays returns the relays to query for a pubkey's kind 10002 and
// kind 10063 lists. When every configured relay is local (loopback or a Unix
// socket), it returns nil so local tests and the indexer never dial public
// discovery relays.
func DiscoveryRelays(configured []string) []string {
	hasPublic := false
	for _, relayURL := range configured {
		if !isLocalRelay(relayURL) {
			hasPublic = true
			break
		}
	}
	if !hasPublic {
		return nil
	}
	all := make([]string, 0, len(configured)+len(DefaultDiscoveryRelays))
	all = append(all, configured...)
	all = append(all, DefaultDiscoveryRelays...)
	return uniqueRelayURLs(all)
}

func isLocalRelay(relayURL string) bool {
	if _, ok := socketPath(relayURL); ok {
		return true
	}
	parsed, err := url.Parse(strings.TrimSpace(relayURL))
	if err != nil || parsed.Hostname() == "" {
		return true
	}
	return netpolicy.IsLoopbackHost(parsed.Hostname())
}

// FetchOutbox queries queryRelays concurrently for the newest valid kind 10002
// and kind 10063 events signed by pubkey. Failures are ignored so outbox
// discovery never blocks or fails a publish or check.
func FetchOutbox(ctx context.Context, pubkey string, queryRelays []string) Outbox {
	if pubkey == "" || len(queryRelays) == 0 {
		return Outbox{}
	}
	queryCtx, cancel := context.WithTimeout(ctx, outboxQueryTimeout)
	defer cancel()

	filter := nostr.Filter{
		Kinds:   []int{KindRelayList, KindBlossomServers},
		Authors: []string{pubkey},
		Limit:   4,
	}

	var (
		mu          sync.Mutex
		relayList   *nostr.Event
		blossomList *nostr.Event
		wg          sync.WaitGroup
	)
	for _, relayURL := range queryRelays {
		wg.Go(func() {
			events := queryOutboxRelay(queryCtx, relayURL, filter)
			for _, ev := range events {
				if ev == nil || ev.PubKey != pubkey {
					continue
				}
				valid, err := ev.CheckSignature()
				if err != nil || !valid {
					continue
				}
				mu.Lock()
				switch ev.Kind {
				case KindRelayList:
					if isNewerEvent(ev, relayList) {
						relayList = ev
					}
				case KindBlossomServers:
					if isNewerEvent(ev, blossomList) {
						blossomList = ev
					}
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	return Outbox{
		WriteRelays:    ParseWriteRelays(relayList),
		BlossomServers: ParseBlossomServers(blossomList),
	}
}

func queryOutboxRelay(ctx context.Context, relayURL string, filter nostr.Filter) []*nostr.Event {
	if path, ok := socketPath(relayURL); ok {
		events, err := querySocket(ctx, path, filter)
		if err != nil {
			return nil
		}
		return events
	}
	relay, err := nostr.RelayConnect(ctx, relayURL)
	if err != nil {
		return nil
	}
	defer relay.Close()
	events, err := relay.QuerySync(ctx, filter)
	if err != nil {
		return nil
	}
	return events
}

func isNewerEvent(candidate, current *nostr.Event) bool {
	if current == nil {
		return true
	}
	if candidate.CreatedAt != current.CreatedAt {
		return candidate.CreatedAt > current.CreatedAt
	}
	return candidate.ID > current.ID
}

// ParseWriteRelays extracts normalized public wss:// write relays from a
// NIP-65 kind 10002 event, preserving tag order without duplicates.
func ParseWriteRelays(ev *nostr.Event) []string {
	if ev == nil || ev.Kind != KindRelayList {
		return nil
	}
	seen := make(map[string]struct{})
	var relays []string
	for _, tag := range ev.Tags {
		if len(tag) < 2 || tag[0] != "r" {
			continue
		}
		if len(tag) >= 3 && strings.EqualFold(strings.TrimSpace(tag[2]), "read") {
			continue
		}
		normalized, ok := normalizePublicRelayURL(tag[1])
		if !ok {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		relays = append(relays, normalized)
	}
	return relays
}

// ParseBlossomServers extracts normalized public https:// Blossom server URLs
// from a BUD-03 kind 10063 event, preserving tag order without duplicates.
func ParseBlossomServers(ev *nostr.Event) []string {
	if ev == nil || ev.Kind != KindBlossomServers {
		return nil
	}
	seen := make(map[string]struct{})
	var servers []string
	for _, tag := range ev.Tags {
		if len(tag) < 2 || tag[0] != "server" {
			continue
		}
		normalized, ok := normalizePublicBlossomURL(tag[1])
		if !ok {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		servers = append(servers, normalized)
	}
	return servers
}

func normalizePublicRelayURL(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(parsed.Scheme, "wss") {
		return "", false
	}
	if parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || parsed.RawQuery != "" {
		return "", false
	}
	if !isPublicHost(parsed.Hostname()) {
		return "", false
	}
	parsed.Scheme = "wss"
	parsed.Host = strings.ToLower(parsed.Host)
	return strings.TrimRight(parsed.String(), "/"), true
}

func normalizePublicBlossomURL(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return "", false
	}
	if err := netpolicy.ValidateParsedURL(parsed); err != nil {
		return "", false
	}
	if parsed.RawQuery != "" || !isPublicHost(parsed.Hostname()) {
		return "", false
	}
	parsed.Scheme = "https"
	parsed.Host = strings.ToLower(parsed.Host)
	return strings.TrimRight(parsed.String(), "/"), true
}

func isPublicHost(host string) bool {
	if host == "" || netpolicy.IsLoopbackHost(host) {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return netpolicy.CheckAddress(addr, false) == nil
	}
	return true
}
