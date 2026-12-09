package compute

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/watch"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestGroundedProfileCandidate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		text, field, value string
		want               bool
	}{
		{"I generally prefer a short summary before the details.", "summary_placement", "first", true},
		{"I prefer concise replies.", "response_length", "concise", true},
		{"I prefer British spelling.", "spelling", "british", true},
		{"I prefer metric units.", "units", "metric", true},
		{"I prefer bullet points.", "formatting", "bullets", true},
		{"Keep this one short.", "response_length", "concise", false},
		{"If I say I prefer concise replies, what would happen?", "response_length", "concise", false},
		{"I prefer concise replies for this one.", "response_length", "concise", false},
		{"I prefer verbose replies.", "response_length", "concise", false},
		{"I prefer concise replies. My password is irrelevant.", "response_length", "concise", false},
		{"I prefer concise replies.", "unknown", "concise", false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			t.Parallel()
			if got := validProfileEvidence(tc.text, tc.text, tc.field, tc.value); got != tc.want {
				t.Errorf("validProfileEvidence = %v, want %v", got, tc.want)
			}
		})
	}
	if validProfileEvidence("I prefer concise replies.", "I prefer detailed replies.", "response_length", "detailed") {
		t.Fatal("accepted an invented quote")
	}
}

func TestProfilePromptUsesFreshPrivateOwnerContext(t *testing.T) {
	t.Parallel()
	const preference = "User prefers metric units."
	cases := []struct {
		name, user, channel string
		shared, bot, watch  bool
		tier                types.TrustTier
		want                bool
	}{
		{name: "private", user: "alice", channel: "telegram", tier: types.TrustPrivate, want: true},
		{name: "other owner", user: "bob", channel: "rest", tier: types.TrustPrivate},
		{name: "shared", user: "alice", channel: "slack", shared: true, tier: types.TrustPrivate},
		{name: "bot", user: "alice", channel: "rest", bot: true, tier: types.TrustPrivate},
		{name: "watch", user: "alice", channel: "rest", watch: true, tier: types.TrustPrivate},
		{name: "scheduled", user: "alice", tier: types.TrustPrivate},
		{name: "untrusted provider", user: "alice", channel: "rest", tier: types.TrustPublic},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			provider := NewMockProviderFunc(func(ChatRequest, int) (MockResponse, error) {
				return MockResponse{Content: "Done", FinishReason: "stop"}, nil
			})
			providers := NewProviderRegistry()
			providers.Register(ProviderEntry{Label: "primary", TrustTier: tt.tier, Client: provider})
			profileOn := true
			a, err := NewAgent(AgentConfig{
				Provider: provider, Providers: providers, PrimaryLabel: "primary",
				LearnedProfile: func(_ context.Context, _, _, user string) []string {
					if user == "alice" && profileOn {
						return []string{preference}
					}
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			req := ProcessMessageRequest{
				Message: "How far is it?", Channel: tt.channel, ChannelID: "direct",
				Claims: &types.Claims{UserID: tt.user}, Principal: identity.User(tt.user),
				SharedConversation: tt.shared, Budget: mkBudget(t, BudgetCaps{}),
				SystemPrompt: "Original system configuration.",
			}
			if tt.bot {
				req.Bot = &BotProfile{DisplayName: "Helper"}
			}
			ctx := t.Context()
			if tt.watch {
				ctx, _ = watch.WithReports(ctx, "probe")
			}
			response, err := a.RunToolCallLoop(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			first := provider.Calls()[0].Messages[0].Content
			if strings.Contains(first, preference) != tt.want {
				t.Errorf("profile inclusion wrong: %q", first)
			}
			if got := response.Messages[0].Content; got != req.SystemPrompt {
				t.Errorf("learned profile leaked into the saved prompt: %q", got)
			}
			if !tt.want {
				return
			}
			profileOn = false
			req.Budget = mkBudget(t, BudgetCaps{})
			if _, err := a.ResumeFromConfirmation(ctx, req, response.Messages); err != nil {
				t.Fatal(err)
			}
			got := provider.Calls()[1].Messages[0].Content
			if got != req.SystemPrompt {
				t.Errorf("resume kept a removed preference or changed the original prompt: %q", got)
			}
		})
	}
}

func TestProfileReviewRejectsAnInventedSource(t *testing.T) {
	t.Parallel()
	provider := NewMockProvider(MockResponse{Content: `{"candidates":[
	    {"source_seq":1,"field":"units","value":"metric","quote":"I prefer metric units."},
	    {"source_seq":2,"field":"units","value":"imperial","quote":"I prefer imperial units."},
	    {"source_seq":1,"field":"spelling","value":"american","quote":"I prefer American spelling."}
	]}`})
	got, err := ReviewProfile(t.Context(), provider, []ProfileEvidence{{Sequence: 1, Text: "I prefer metric units."}}, nil)
	if err != nil || len(got) != 1 || got[0].Value != "metric" {
		t.Fatalf("candidates = %v, err = %v", got, err)
	}
	if req := provider.Calls()[0]; len(req.Tools) != 0 || len(req.ServerTools) != 0 {
		t.Fatal("review request exposed a tool")
	}
}

func TestProfilePromptDoesNotReachPublicBackup(t *testing.T) {
	t.Parallel()
	const preference = "User prefers metric units."
	primary := NewMockProvider(MockResponse{Err: Transient(errors.New("primary offline"))})
	backup := NewMockProvider(MockResponse{Content: "Done", FinishReason: "stop"})
	registry := NewProviderRegistry()
	registry.Register(ProviderEntry{Label: "primary", Backup: "backup", TrustTier: types.TrustPrivate, Client: primary})
	registry.Register(ProviderEntry{Label: "backup", TrustTier: types.TrustPublic, Client: backup})
	agent, err := NewAgent(AgentConfig{
		Provider: primary, Providers: registry, PrimaryLabel: "primary",
		LearnedProfile: func(context.Context, string, string, string) []string { return []string{preference} },
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		Message: "How far is it?", Channel: "rest", ChannelID: "private",
		Claims: &types.Claims{UserID: "alice"}, Budget: mkBudget(t, BudgetCaps{}),
		SystemPrompt: "Original system configuration.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := primary.Calls()[0].Messages[0].Content; !strings.Contains(got, preference) {
		t.Fatalf("private provider lost the profile: %q", got)
	}
	if got := backup.Calls()[0].Messages[0].Content; strings.Contains(got, preference) {
		t.Fatalf("public fallback received the profile: %q", got)
	}
}
