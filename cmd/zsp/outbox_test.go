package main

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/zapstore/zsp/v2"
	"github.com/zapstore/zsp/v2/internal/cli"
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

func TestWritePublishSuccessUsesResultOutboxForAnySigner(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("SIGN_WITH", "bunker://0000000000000000000000000000000000000000000000000000000000000001?relay=ws://127.0.0.1:1")
	t.Setenv("RELAYS", nostrpkg.DefaultRelay)
	t.Setenv("BLOSSOM_URL", "")

	apk := &zsp.APK{AppID: "dev.example.app", VersionName: "1.0.0", VersionCode: 1}
	opts := &cli.Options{}

	diversified := captureStdout(t, func() {
		writePublishSuccess(opts, &zsp.PublishResult{
			ID:     "event-1",
			Status: "published",
			Signer: "0000000000000000000000000000000000000000000000000000000000000001",
			Outbox: zsp.Outbox{
				WriteRelays:    []string{"wss://nos.lol"},
				BlossomServers: []string{"https://blossom.primal.net"},
			},
		}, apk)
	})
	if strings.Contains(diversified, "Tip:") {
		t.Fatalf("diversified result.Outbox should suppress tip for bunker signer, got:\n%s", diversified)
	}

	undiversified := captureStdout(t, func() {
		writePublishSuccess(opts, &zsp.PublishResult{
			ID:     "event-2",
			Status: "published",
			Signer: "0000000000000000000000000000000000000000000000000000000000000001",
		}, apk)
	})
	if !strings.Contains(undiversified, "Tip:") {
		t.Fatalf("empty result.Outbox should print tip, got:\n%s", undiversified)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = orig })

	fn()
	_ = w.Close()
	out, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	return string(out)
}
