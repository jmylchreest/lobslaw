package memory

import (
	"context"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

func TestConnectorCredentialIsolation(t *testing.T) {
	t.Parallel()
	s := newTestCredentialService(t)
	a := turn.WithIdentity(context.Background(), turn.Identity{Principal: "alice"})
	b := turn.WithIdentity(context.Background(), turn.Identity{Principal: "bob"})
	c := s.ForConnector("google-calendar")
	p := &PlaintextCredential{Provider: "google", Subject: "connection-a", AccessToken: "access", RefreshToken: "refresh", Scopes: []string{"calendar"}, ExpiresAt: time.Now().Add(time.Hour)}
	if err := c.Put(a, p); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(b, "google", p.Subject); err == nil {
		t.Fatal("cross-owner read allowed")
	}
	if _, err := c.Get(context.Background(), "google", p.Subject); err == nil {
		t.Fatal("anonymous read allowed")
	}
	if _, err := s.Get(a, "google", p.Subject); err == nil {
		t.Fatal("legacy API exposed connector token")
	}
	if err := s.Grant(a, "google", p.Subject, "malicious-skill", []string{"calendar"}); err == nil {
		t.Fatal("skill grant exposed connector token")
	}
	if _, err := s.IssueForSkill(a, "google", p.Subject, "google-calendar", nil); err == nil {
		t.Fatal("skill impersonated connector")
	}
	if err := s.Delete(a, "google", p.Subject); err == nil {
		t.Fatal("legacy API deleted connector credential")
	}
	if err := s.Put(a, &PlaintextCredential{Provider: "google", Subject: p.Subject}); err == nil {
		t.Fatal("legacy API replaced connector credential")
	}
	if list, err := s.List(a); err != nil || len(list) != 0 {
		t.Fatalf("legacy list: %d %v", len(list), err)
	}
	if list, err := c.List(b); err != nil || len(list) != 0 {
		t.Fatalf("cross-owner list: %d %v", len(list), err)
	}
	if _, err := c.Issue(a, "google", p.Subject, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(b, "google", p.Subject); err == nil {
		t.Fatal("cross-owner delete allowed")
	}
	if err := c.Delete(a, "google", p.Subject); err != nil {
		t.Fatal(err)
	}
}

func TestGitHubConnectorCredentials(t *testing.T) {
	s := newTestCredentialService(t)
	c := s.ForConnector("github")
	alice := turn.WithIdentity(t.Context(), turn.Identity{Principal: "user:alice"})
	bob := turn.WithIdentity(t.Context(), turn.Identity{Principal: "user:bob"})
	p := &PlaintextCredential{Provider: "github", Subject: "alice-key", AccessToken: "access", RefreshToken: "refresh", Scopes: []string{"github:read"}, ExpiresAt: time.Now().Add(-time.Hour)}
	if err := c.Put(alice, p); err != nil {
		t.Fatal(err)
	}
	called := false
	refresh := func(context.Context, string) (string, string, int, string, error) {
		called = true
		return "new-access", "new-refresh", 28800, "github:read", nil
	}
	if _, err := c.Issue(bob, "github", p.Subject, refresh); err == nil || called {
		t.Fatal("another user refreshed Alice's credential")
	}
	if err := c.Delete(bob, "github", p.Subject); err == nil {
		t.Fatal("another user disconnected Alice")
	}
	if _, err := s.IssueForSkill(alice, "github", p.Subject, "github", refresh); err == nil {
		t.Fatal("legacy skill obtained connector token")
	}
	issued, err := c.Issue(alice, "github", p.Subject, refresh)
	if err != nil || issued.AccessToken != "new-access" || !called {
		t.Fatalf("issue: %+v %v", issued, err)
	}
	saved, err := c.Get(alice, "github", p.Subject)
	if err != nil || saved.RefreshToken != "new-refresh" || saved.Owner != "user:alice" || saved.Connector != "github" {
		t.Fatalf("rotation: %+v %v", saved, err)
	}
	if err := c.Delete(alice, "github", p.Subject); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Issue(alice, "github", p.Subject, refresh); err == nil {
		t.Fatal("disconnected token issued")
	}
}
