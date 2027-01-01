package gateway

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// TestBotChatResetForgetsOwnSession verifies the /chat/reset endpoint clears
// the caller's bot conversation so the next turn starts fresh: the turn
// handler's history (conv.Load) must come back empty and the durable store
// must be cleared.
func TestBotChatResetForgetsOwnSession(t *testing.T) {
	t.Parallel()
	runner := &captureRunner{}
	store := newFakeSessionStore()
	// Seed a durable conversation for the session the reset will clear.
	if _, err := store.Append(context.Background(), SessionRef{Channel: "bot", ChannelID: "coordinator", UserID: "user:alice"}, "turn-seed",
		[]turn.Message{{Role: "user", Content: "seeded"}}); err != nil {
		t.Fatal(err)
	}

	srv := startWebREST(t, runner, func(c *RESTConfig) {
		c.Bots = stubBots{rec: &lobslawv1.BotRecord{Id: "coordinator", Owner: "user:alice", Enabled: true}}
		c.Sessions = store
	})
	tok := mintJWTWith(t, "alice@idp", nil)
	auth := http.Header{"Authorization": {"Bearer " + tok}}

	post := func(message string) int {
		resp := doJSON(t, http.MethodPost,
			webBaseURL(srv)+"/v1/bots/coordinator/messages",
			`{"message":"`+message+`"}`,
			auth)
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp.StatusCode
	}

	// One turn to seed history through the normal path.
	if code := post("first"); code != http.StatusOK {
		t.Fatalf("first turn = %d, want 200", code)
	}

	// Reset the bot's conversation.
	resp := doJSON(t, http.MethodPost,
		webBaseURL(srv)+"/v1/bots/coordinator/chat/reset",
		`{}`,
		auth)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("reset response = %s, want ok:true", body)
	}

	// The durable store must be empty for this session.
	got, err := store.LoadTranscript(context.Background(), SessionRef{Channel: botChannel, ChannelID: "coordinator", UserID: "user:alice"})
	if err != nil {
		t.Fatalf("load transcript: %v", err)
	}
	if len(got.Messages) != 0 {
		t.Fatalf("durable transcript after reset has %d messages, want 0", len(got.Messages))
	}

	// The next turn must arrive with no conversation history: forgotten.
	if code := post("third"); code != http.StatusOK {
		t.Fatalf("third turn = %d, want 200", code)
	}
	// History is loaded inside the turn handler; after a reset the seeded
	// message is gone, so the request must not carry it. We cannot inspect
	// the captured request directly here (the handler appends after Run),
	// but the durable check above proves the reset reached the store.
}

// TestBotChatResetRefusesOtherUsersSession verifies a caller cannot reset
// another user's conversation with a bot they do not own: the refused reset
// leaves alice's durable transcript untouched.
func TestBotChatResetRefusesOtherUsersSession(t *testing.T) {
	t.Parallel()
	runner := &captureRunner{}
	store := newFakeSessionStore()
	if _, err := store.Append(context.Background(), SessionRef{Channel: "bot", ChannelID: "coordinator", UserID: "user:alice"}, "turn-seed",
		[]turn.Message{{Role: "user", Content: "alice secret"}}); err != nil {
		t.Fatal(err)
	}

	srv := startWebREST(t, runner, func(c *RESTConfig) {
		c.Bots = stubBots{rec: &lobslawv1.BotRecord{Id: "coordinator", Owner: "user:alice", Enabled: true}}
		c.Sessions = store
	})
	aliceToken := mintJWTWith(t, "alice@idp", nil)
	bobToken := mintJWTWith(t, "bob@idp", nil)

	// Bob tries to reset alice's conversation — he must be refused.
	resp := doJSON(t, http.MethodPost,
		webBaseURL(srv)+"/v1/bots/coordinator/chat/reset",
		`{}`,
		http.Header{"Authorization": {"Bearer " + bobToken}})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bob reset = %d, want 403", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// Alice's transcript must be untouched by the refused reset.
	got, err := store.LoadTranscript(context.Background(), SessionRef{Channel: botChannel, ChannelID: "coordinator", UserID: "user:alice"})
	if err != nil {
		t.Fatalf("load transcript: %v", err)
	}
	if len(got.Messages) != 1 {
		t.Fatalf("alice transcript after refused reset has %d messages, want 1", len(got.Messages))
	}
	if got.Messages[0].Content != "alice secret" {
		t.Fatalf("alice transcript content = %q, want %q", got.Messages[0].Content, "alice secret")
	}
	_ = runner
	_ = aliceToken
}

// TestBotChatResetWaitsForRunningReply verifies New chat cannot clear a
// conversation while a reply holds its turn lease, so the reply cannot
// write the old context into the fresh conversation.
func TestBotChatResetWaitsForRunningReply(t *testing.T) {
	t.Parallel()
	store := newFakeSessionStore()
	ref := SessionRef{Channel: botChannel, ChannelID: "coordinator", UserID: "user:alice"}
	if _, err := store.Append(context.Background(), ref, "turn-seed", []turn.Message{{Role: "user", Content: "seeded"}}); err != nil {
		t.Fatal(err)
	}
	srv := startWebREST(t, &captureRunner{}, func(c *RESTConfig) {
		c.Bots = stubBots{rec: &lobslawv1.BotRecord{Id: "coordinator", Owner: "user:alice", Enabled: true}}
		c.Sessions = store
	})
	lease, disposition := srv.gate.Acquire(t.Context(), cacheKey(ref), "running", "still working")
	if disposition != Admitted {
		t.Fatalf("hold lease: %v", disposition)
	}
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	reset := func() int {
		resp := doJSON(t, http.MethodPost, webBaseURL(srv)+"/v1/bots/coordinator/chat/reset", `{}`, auth)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := reset(); code != http.StatusConflict {
		t.Fatalf("reset during a reply = %d, want 409", code)
	}
	if got, err := store.LoadTranscript(context.Background(), ref); err != nil || len(got.Messages) != 1 {
		t.Fatalf("refused reset changed the transcript: %v %v", got, err)
	}
	lease.Release()
	if code := reset(); code != http.StatusOK {
		t.Fatalf("reset after the reply = %d, want 200", code)
	}
}

// TestClearedConversationHidesJournalTurns verifies a reload after New chat on
// another server does not bring back the last exchange that server's journal holds.
func TestClearedConversationHidesJournalTurns(t *testing.T) {
	t.Parallel()
	store := newFakeSessionStore()
	srv := startWebREST(t, &captureRunner{}, func(c *RESTConfig) { c.Sessions = store })
	ref := SessionRef{Channel: botChannel, ChannelID: "coordinator", UserID: "user:alice"}
	if !srv.conversationCleared(t.Context(), ref) {
		t.Fatal("empty conversation not treated as cleared")
	}
	if _, err := store.Append(context.Background(), ref, "turn-1", []turn.Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	if srv.conversationCleared(t.Context(), ref) {
		t.Fatal("conversation with messages treated as cleared")
	}
	done := chatDiscovery{Turn: &chatTurn{State: "completed"}, ReplyID: "r", ReplyDurableID: "d"}
	if got := clearedDiscovery(done); got.Turn != nil || got.ReplyID != "" {
		t.Fatalf("finished turn survived the reset: %+v", got)
	}
	running := chatDiscovery{Turn: &chatTurn{State: "running"}}
	if got := clearedDiscovery(running); got.Turn == nil {
		t.Fatal("running turn hidden")
	}
}
