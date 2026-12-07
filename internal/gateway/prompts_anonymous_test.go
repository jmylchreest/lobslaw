package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestRESTAnonymousPromptOwnership(t *testing.T) {
	t.Parallel()
	for _, owner := range []string{"tg-123", "alice", "anon", ""} {
		t.Run(owner, func(t *testing.T) {
			t.Parallel()
			reg := NewPromptRegistry()
			p, err := reg.Create(NewPrompt{RaisedFor: owner, TurnID: "turn", Reason: "approval", TTL: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			srv := NewServer(RESTConfig{Prompts: reg}, nil)
			want := http.StatusNotFound
			if owner == "anon" || owner == "" {
				want = http.StatusOK
			}
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				path := "/v1/prompts/" + p.ID
				if method == http.MethodPost {
					path += "/resolve"
				}
				req := httptest.NewRequest(method, path, strings.NewReader(`{"approve":true}`))
				w := httptest.NewRecorder()
				srv.handlePrompt(w, req)
				if w.Code != want {
					t.Fatalf("%s prompt for %q: status %d, want %d", method, owner, w.Code, want)
				}
			}
			snap, err := reg.Get(p.ID)
			if err != nil {
				t.Fatal(err)
			}
			decision := PromptPending
			if want == http.StatusOK {
				decision = PromptApproved
			}
			if snap.Decision != decision {
				t.Fatalf("decision=%v, want %v", snap.Decision, decision)
			}
		})
	}
}

func TestRESTPromptVisibilityRequiresCaller(t *testing.T) {
	t.Parallel()
	srv := NewServer(RESTConfig{}, nil)
	for _, authn := range []requestAuth{
		{},
		{Claims: &types.Claims{UserID: "alice"}},
		{Claims: &types.Claims{UserID: "anon"}, FromPeer: true},
	} {
		if srv.promptVisible(&Prompt{}, authn) {
			t.Fatal("unowned prompt visible outside the anonymous flow")
		}
	}
	if !srv.promptVisible(&Prompt{RaisedFor: "alice"}, requestAuth{Claims: &types.Claims{UserID: "alice"}}) {
		t.Fatal("caller cannot see their own prompt")
	}
}
