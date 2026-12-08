package release

import (
	"reflect"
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
