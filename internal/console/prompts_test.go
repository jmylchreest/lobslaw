package console

import (
	"errors"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestPromptOperationsRequireAuthenticatedOwner(t *testing.T) {
	for _, owner := range []string{"", "anon", "anonymous:\x00", "alice"} {
		for _, claims := range []*types.Claims{nil, {}, {UserID: "anon"}, {UserID: "bob"}, {UserID: "alice"}, {UserID: "anonymous:\x00"}} {
			p := &testPrompts{record: PromptRecord{RaisedFor: owner, View: PromptView{ID: "p", Decision: "pending", ExpiresAt: time.Now().Add(time.Hour)}}}
			s := New(Config{Prompts: p})
			allowed := claims != nil && claims.UserID != "" && claims.UserID != types.AnonymousUserID && owner == claims.UserID
			_, readErr := s.Prompt(t.Context(), claims, "p")
			_, _, resolveErr := s.ResolvePrompt(t.Context(), claims, "p", true, "always")
			if allowed {
				if readErr != nil || resolveErr != nil || p.resolved != 1 {
					t.Fatalf("owner %q: read=%v resolve=%v writes=%d", owner, readErr, resolveErr, p.resolved)
				}
			} else if !errors.Is(readErr, ErrPromptNotFound) || !errors.Is(resolveErr, ErrPromptNotFound) || p.resolved != 0 {
				t.Fatalf("owner %q caller %+v: read=%v resolve=%v writes=%d", owner, claims, readErr, resolveErr, p.resolved)
			}
		}
	}
}
