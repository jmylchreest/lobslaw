package node

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
)

func emailChannelConfig() config.GatewayChannelConfig {
	return config.GatewayChannelConfig{
		Type: "email", Address: "bot@example.net", IMAPAddr: "imap.example.net:993", SMTPAddr: "smtp.example.net:465",
		PasswordRef: "env:MAIL_PASSWORD", TrustedAuthservIDs: []string{"mx.example.net"},
		UserScopes: map[string]string{"alice@example.com": "owner"},
	}
}

func TestWireEmailNeedsItsPassword(t *testing.T) {
	t.Parallel()
	n := &Node{log: slog.New(slog.DiscardHandler)}
	n.cfg.ChannelSecretResolver = func(string) (string, error) { return "", errors.New("not set") }
	if err := n.wireEmail(emailChannelConfig(), signalTestRunner{}); err == nil || !strings.Contains(err.Error(), "password_ref") {
		t.Fatalf("unresolvable password: %v", err)
	}
	if n.email != nil {
		t.Fatal("a channel without its password was wired")
	}
}

func TestWireEmailBuildsTheLeasedPoller(t *testing.T) {
	t.Parallel()
	n := &Node{log: slog.New(slog.DiscardHandler)}
	n.cfg.ChannelSecretResolver = func(string) (string, error) { return "app-password", nil }
	if err := n.wireEmail(emailChannelConfig(), signalTestRunner{}); err != nil {
		t.Fatal(err)
	}
	if n.email == nil || n.email.hold == nil {
		t.Fatal("no poller wired")
	}
	bad := emailChannelConfig()
	bad.UserScopes = map[string]string{"Alice@example.com": "owner", "alice@example.com": "guest"}
	if err := (&Node{log: slog.New(slog.DiscardHandler), cfg: n.cfg}).wireEmail(bad, signalTestRunner{}); err == nil {
		t.Fatal("two scopes for one address accepted")
	}
}

// The outbox's writes are decided on the leader against the revision read, so a write from a stale read is refused.
func TestEmailOutboxSwapsOnlyFromTheRevisionRead(t *testing.T) {
	t.Parallel()
	n := scheduledContextNode(t, compute.NewMockProvider())
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	o := emailOutbox{store: memory.NewIntegrationStateStore(n.raft, n.store, key)}
	ctx := t.Context()
	if raw, rev, err := o.Load(ctx, "outbox-0"); err != nil || raw != nil || rev != 0 {
		t.Fatalf("unwritten slot: %q rev %d err %v", raw, rev, err)
	}
	if err := o.Swap(ctx, "outbox-0", 0, []byte("reply")); err != nil {
		t.Fatal(err)
	}
	if err := o.Swap(ctx, "outbox-0", 0, []byte("again")); err == nil {
		t.Fatal("a write from a stale revision was accepted")
	}
	raw, rev, err := o.Load(ctx, "outbox-0")
	if err != nil || string(raw) != "reply" || rev != 1 {
		t.Fatalf("after one write: %q rev %d err %v", raw, rev, err)
	}
	if err := o.Swap(ctx, "outbox-0", rev, nil); err != nil {
		t.Fatal(err)
	}
	if raw, rev, err := o.Load(ctx, "outbox-0"); err != nil || len(raw) != 0 || rev != 2 {
		t.Fatalf("freed slot: %q rev %d err %v", raw, rev, err)
	}
}

// The reaper never deletes an outbox slot, so its revision never restarts and a delayed write from an old revision stays refused.
func TestEmailOutboxSlotsOutliveTheReaper(t *testing.T) {
	t.Parallel()
	n := scheduledContextNode(t, compute.NewMockProvider())
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store := memory.NewIntegrationStateStore(n.raft, n.store, key)
	o := emailOutbox{store: store}
	ctx := t.Context()
	for rev := range uint64(2) {
		if err := o.Swap(ctx, "outbox-0", rev, []byte("reply")); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Sweep(ctx, time.Now().Add(10*365*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, rev, err := o.Load(ctx, "outbox-0"); err != nil || rev != 2 {
		t.Fatalf("after the reaper: rev %d err %v", rev, err)
	}
	for rev := range uint64(2) {
		if err := o.Swap(ctx, "outbox-0", rev, []byte("stale")); err == nil {
			t.Fatalf("a write from revision %d was accepted", rev)
		}
	}
}
