package node

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/config"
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
