package gateway

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// A REST or console turn waits on its own prompt and resumes the moment
// it resolves. A channel's tap records its grant only after the resolve
// it belongs to has won, so a tap that reached such a prompt would wake
// the waiter before the grant was written. A tap answers only prompts
// its own channel raised, and those have no waiter.

// waitOn starts a waiter on id, as console_chat does, and returns a
// channel that receives its decision when it wakes.
func waitOn(t *testing.T, prompts Prompts, id string) <-chan PromptDecision {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	woke := make(chan PromptDecision, 1)
	go func() {
		d, err := prompts.Wait(ctx, id)
		if err == nil {
			woke <- d
		}
	}()
	return woke
}

func assertStillWaiting(t *testing.T, prompts Prompts, id string, woke <-chan PromptDecision) {
	t.Helper()
	select {
	case d := <-woke:
		t.Fatalf("a tap woke the waiter on another channel's prompt: %v", d)
	case <-time.After(100 * time.Millisecond):
	}
	if p, err := prompts.Get(id); err != nil || p.Decision != PromptPending {
		t.Fatalf("a tap resolved another channel's prompt: %+v, %v", p, err)
	}
}

func TestATelegramTapCannotAnswerAnotherChannelsPrompt(t *testing.T) {
	t.Parallel()
	for _, channel := range []string{"rest", botChannel} {
		t.Run(channel, func(t *testing.T) {
			t.Parallel()
			h := newTGPromptHarness(t, newAgentFor(t), TelegramConfig{UnknownUserScope: "public"})
			p, err := h.registry.Create(NewPrompt{
				TurnID: "turn-x", Reason: "write", Channel: channel, TTL: time.Minute,
				Action: "tool:exec", Resource: "write_file", RaisedFor: "tg-@alice",
			})
			if err != nil {
				t.Fatal(err)
			}
			woke := waitOn(t, h.registry, p.ID)
			update := `{"update_id": 901, "callback_query": {"id": "cb-x", "from": {"id": 1, "username": "alice"},
				"message": {"message_id": 2, "chat": {"id": 1, "type": "private"}, "date": 0},
				"data": "prompt:approve-session:` + p.ID + `"}}`
			if rec := postUpdate(t, h.handler, "test-webhook-secret", update); rec.Code != http.StatusOK {
				t.Fatalf("callback webhook should 200; got %d", rec.Code)
			}
			assertStillWaiting(t, h.registry, p.ID, woke)
		})
	}
}

func TestASlackTapCannotAnswerAnotherChannelsPrompt(t *testing.T) {
	t.Parallel()
	for _, channel := range []string{"rest", botChannel} {
		t.Run(channel, func(t *testing.T) {
			t.Parallel()
			registry := NewPromptRegistry()
			h := &SlackHandler{
				cfg: SlackConfig{AllowedChannels: []string{"*"}, Prompts: registry},
				log: discardLogger(),
				api: newSlackAPI("test", "https://slack.invalid", &http.Client{Transport: pendingScopeTransport{}}),
			}
			p, err := registry.Create(NewPrompt{
				TurnID: "turn-x", Reason: "write", Channel: channel, TTL: time.Minute,
				Action: "tool:exec", Resource: "write_file", RaisedFor: "slack-T0-U0ALICE",
			})
			if err != nil {
				t.Fatal(err)
			}
			woke := waitOn(t, registry, p.ID)
			h.handleInteraction(t.Context(), slackInteraction{
				Type: "block_actions", User: slackActor{ID: "U0ALICE"}, Team: slackTeamRef{ID: "T0"},
				Channel: slackChanRef{ID: "D1"}, Message: slackMsgRef{TS: "1.1"},
				Actions: []slackAction{{ActionID: "prompt:approve-session:" + p.ID}},
			})
			assertStillWaiting(t, registry, p.ID, woke)
		})
	}
}
