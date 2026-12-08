package main

import (
	"strings"
	"testing"

	nostrpkg "github.com/zapstore/zsp/v2/internal/nostr"
)

func TestOutboxAwarenessNote(t *testing.T) {
	defaultRelays := []string{nostrpkg.DefaultRelay}

	if got := outboxAwarenessNote(nostrpkg.Outbox{}, []string{"ws://127.0.0.1:7777"}, ""); got != "" {
		t.Fatalf("local relay should not nudge, got %q", got)
	}

	both := outboxAwarenessNote(nostrpkg.Outbox{}, defaultRelays, "")
	if !strings.Contains(both, "10002") || !strings.Contains(both, "10063") {
		t.Fatalf("both missing = %q, want 10002 and 10063 mentioned", both)
	}

	relayOnly := outboxAwarenessNote(nostrpkg.Outbox{WriteRelays: []string{"wss://nos.lol"}}, defaultRelays, "")
	if !strings.Contains(relayOnly, "10063") || strings.Contains(relayOnly, "10002") {
		t.Fatalf("blossom missing = %q, want 10063 only", relayOnly)
	}

	blossomOnly := outboxAwarenessNote(nostrpkg.Outbox{BlossomServers: []string{"https://blossom.primal.net"}}, defaultRelays, "")
	if !strings.Contains(blossomOnly, "10002") || strings.Contains(blossomOnly, "10063") {
		t.Fatalf("relay missing = %q, want 10002 only", blossomOnly)
	}

	diversifiedOutbox := outboxAwarenessNote(nostrpkg.Outbox{
		WriteRelays:    []string{"wss://nos.lol"},
		BlossomServers: []string{"https://blossom.primal.net"},
	}, defaultRelays, "")
	if diversifiedOutbox != "" {
		t.Fatalf("diversified outbox = %q, want empty", diversifiedOutbox)
	}

	diversifiedEnv := outboxAwarenessNote(nostrpkg.Outbox{}, []string{nostrpkg.DefaultRelay, "wss://nos.lol"}, "https://blossom.primal.net")
	if diversifiedEnv != "" {
		t.Fatalf("diversified env = %q, want empty", diversifiedEnv)
	}
}
