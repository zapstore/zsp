package release

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestExtraOutboxTargetsDeduplicatesAndCaps(t *testing.T) {
	candidates := []string{
		"wss://relay.zapstore.dev/",
		"wss://relay.damus.io",
		"wss://nos.lol/",
		"wss://relay.damus.io/",
		"wss://relay.primal.net",
		"wss://relay.snort.social",
	}
	existing := []string{"wss://relay.zapstore.dev"}

	got := extraOutboxTargets(candidates, existing, 3)
	want := []string{
		"wss://relay.damus.io",
		"wss://nos.lol",
		"wss://relay.primal.net",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("extraOutboxTargets() = %v, want %v", got, want)
	}
}

func TestPublishResultOutboxJSONOmitZero(t *testing.T) {
	empty, err := json.Marshal(PublishResult{ID: "id", Status: "published", AppID: "com.example.app"})
	if err != nil {
		t.Fatalf("json.Marshal(empty): %v", err)
	}
	if strings.Contains(string(empty), `"outbox"`) || strings.Contains(string(empty), `"signer"`) {
		t.Fatalf("empty Signer/Outbox should be omitted: %s", empty)
	}

	filled, err := json.Marshal(PublishResult{
		ID:     "id",
		Status: "published",
		AppID:  "com.example.app",
		Signer: "abcd",
		Outbox: Outbox{WriteRelays: []string{"wss://nos.lol"}},
	})
	if err != nil {
		t.Fatalf("json.Marshal(filled): %v", err)
	}
	if !strings.Contains(string(filled), `"signer":"abcd"`) || !strings.Contains(string(filled), `"write_relays":["wss://nos.lol"]`) {
		t.Fatalf("populated Signer/Outbox missing from JSON: %s", filled)
	}
}
