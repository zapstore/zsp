package nostr

import (
	"reflect"
	"testing"

	"github.com/nbd-wtf/go-nostr"
)

func TestParseWriteRelays(t *testing.T) {
	ev := &nostr.Event{
		Kind: KindRelayList,
		Tags: nostr.Tags{
			{"r", "wss://relay.damus.io/"},
			{"r", "wss://nos.lol", "write"},
			{"r", "wss://read-only.example.com", "read"},
			{"r", "wss://relay.damus.io"}, // duplicate after trim
			{"r", "ws://insecure.example.com"},
			{"r", "wss://127.0.0.1:8080"},
			{"r", "wss://192.168.1.5"},
			{"r", "wss://user:pass@relay.example.com"},
			{"r", "WSS://Relay.Primal.Net/"},
		},
	}

	got := ParseWriteRelays(ev)
	want := []string{
		"wss://relay.damus.io",
		"wss://nos.lol",
		"wss://relay.primal.net",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseWriteRelays() = %v, want %v", got, want)
	}
}

func TestParseBlossomServers(t *testing.T) {
	ev := &nostr.Event{
		Kind: KindBlossomServers,
		Tags: nostr.Tags{
			{"server", "https://cdn.satellite.earth/"},
			{"server", "https://blossom.primal.net"},
			{"server", "https://cdn.satellite.earth"}, // duplicate
			{"server", "http://insecure.example.com"},
			{"server", "https://localhost:3000"},
			{"server", "https://10.0.0.1"},
			{"server", "https://cdn.example.com?foo=bar"},
			{"server", "HTTPS://Blossom.Band/"},
		},
	}

	got := ParseBlossomServers(ev)
	want := []string{
		"https://cdn.satellite.earth",
		"https://blossom.primal.net",
		"https://blossom.band",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseBlossomServers() = %v, want %v", got, want)
	}
}

func TestDiscoveryRelaysSkipsLocalOnlyConfigs(t *testing.T) {
	for _, configured := range [][]string{
		{"ws://127.0.0.1:7777"},
		{"ws://localhost:7777"},
		{"unix:///tmp/relay.sock"},
		nil,
	} {
		if got := DiscoveryRelays(configured); len(got) != 0 {
			t.Errorf("DiscoveryRelays(%v) = %v, want nil", configured, got)
		}
	}

	got := DiscoveryRelays([]string{DefaultRelay})
	if len(got) < 2 {
		t.Fatalf("DiscoveryRelays(default) = %v, want configured + discovery relays", got)
	}
}
