package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// panicRunner panics on any message containing "boom" and answers the rest.
type panicRunner struct{ calls atomic.Int32 }

func (r *panicRunner) Run(_ context.Context, req turn.Request) (*turn.Response, error) {
	r.calls.Add(1)
	if strings.Contains(req.Message, "boom") {
		panic("runner bug")
	}
	return &turn.Response{Reply: "ok"}, nil
}

func (r *panicRunner) Resume(ctx context.Context, req turn.Request, _ []turn.Message) (*turn.Response, error) {
	return r.Run(ctx, req)
}

// blockingRunner holds every turn until release closes.
type blockingRunner struct{ started, release chan struct{} }

func newBlockingRunner() *blockingRunner {
	return &blockingRunner{started: make(chan struct{}, chatTurnMaxActive+1), release: make(chan struct{})}
}

func (r *blockingRunner) Run(context.Context, turn.Request) (*turn.Response, error) {
	r.started <- struct{}{}
	<-r.release
	return &turn.Response{Reply: "done"}, nil
}

func (r *blockingRunner) Resume(ctx context.Context, req turn.Request, _ []turn.Message) (*turn.Response, error) {
	return r.Run(ctx, req)
}

func (r *blockingRunner) awaitStarted(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case <-r.started:
		case <-time.After(5 * time.Second):
			t.Fatal("turn did not start")
		}
	}
}

// expectRefused runs a turn that must return without reaching the runner.
func (r *blockingRunner) expectRefused(t *testing.T, turn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		turn()
		close(done)
	}()
	select {
	case <-done:
	case <-r.started:
		close(r.release)
		t.Fatal("a turn past capacity reached the runner")
	case <-time.After(5 * time.Second):
		t.Fatal("a turn past capacity did not return")
	}
}

func slackEnvelopeFor(t *testing.T, text, ts string) *slackEnvelope {
	t.Helper()
	ev := dmEvent(text)
	ev.Event.TS = ts
	payload, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	return &slackEnvelope{Type: "events_api", Payload: payload}
}

// A panicking turn must not take down the read loop or keep its conversation's lease.
func TestSlackPanickingTurnLeavesLoopAndConversationUsable(t *testing.T) {
	t.Parallel()
	hh := newSlackHarness(t, mockAgent(t), SlackConfig{AllowedChannels: []string{"*"}, UnknownUserScope: "public"})
	runner := &panicRunner{}
	hh.h.runner = runner

	hh.h.dispatchEnvelope(t.Context(), slackEnvelopeFor(t, "boom", "1700000000.000100"))
	if !eventually(t, 5*time.Second, func() bool { return runner.calls.Load() == 1 }) {
		t.Fatal("the panicking turn never ran")
	}
	hh.h.dispatchEnvelope(t.Context(), slackEnvelopeFor(t, "hello", "1700000000.000200"))
	if !eventually(t, 5*time.Second, func() bool { return slices.Contains(hh.posted(), "ok") }) {
		t.Fatal("the next turn in the same conversation never answered")
	}
}

func TestSlackTurnPastCapacityIsToldToRetry(t *testing.T) {
	t.Parallel()
	hh := newSlackHarness(t, mockAgent(t), SlackConfig{AllowedChannels: []string{"*"}, UnknownUserScope: "public"})
	runner := newBlockingRunner()
	hh.h.runner = runner

	var wg sync.WaitGroup
	for i := range chatTurnMaxActive {
		ev := dmEvent("hello")
		ev.Event.Channel = fmt.Sprintf("D0USER%d", i)
		wg.Go(func() { hh.h.handleEvent(t.Context(), ev) })
	}
	runner.awaitStarted(t, chatTurnMaxActive)

	extra := dmEvent("one more")
	extra.Event.Channel = "D0EXTRA"
	runner.expectRefused(t, func() { hh.h.handleEvent(t.Context(), extra) })
	if !slices.Contains(hh.posted(), turnCapacityReply) {
		t.Fatalf("a turn past capacity was not told to retry: %q", hh.posted())
	}
	close(runner.release)
	wg.Wait()
}

func TestTelegramTurnPastCapacityIsToldToRetry(t *testing.T) {
	t.Parallel()
	h := newTGHarness(t, mockAgent(t), TelegramConfig{UnknownUserScope: "public"})
	runner := newBlockingRunner()
	h.handler.runner = runner

	var wg sync.WaitGroup
	for i := range chatTurnMaxActive {
		update := tgUpdateJSON(int64(i+1), int64(100+i), "hello")
		wg.Go(func() { postUpdate(t, h.handler, tgTestSecret, update) })
	}
	runner.awaitStarted(t, chatTurnMaxActive)

	runner.expectRefused(t, func() {
		if rec := postUpdate(t, h.handler, tgTestSecret, tgUpdateJSON(999, 999, "one more")); rec.Code != http.StatusOK {
			t.Errorf("webhook status %d", rec.Code)
		}
	})
	if got := h.sentMessages(); len(got) != 1 || got[0].ChatID != 999 || got[0].Text != turnCapacityReply {
		t.Fatalf("a turn past capacity was not told to retry: %+v", got)
	}
	close(runner.release)
	wg.Wait()
}

// A panicking update is acknowledged and the poll loop serves the next one in the same chat.
func TestTelegramPollLoopSurvivesPanickingUpdate(t *testing.T) {
	t.Parallel()
	batch := []byte("[" + tgUpdateJSON(1, 42, "boom") + "," + tgUpdateJSON(2, 42, "hello") + "]")
	h := newPollHarness(t, newAgentFor(t), [][]byte{batch})
	h.handler.runner = &panicRunner{}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.handler.RunLongPoll(ctx) }()
	answered := eventually(t, 5*time.Second, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.sent) == 1 && h.sent[0].Text == "ok"
	})
	cancel()
	<-done
	if !answered {
		t.Fatal("the update after a panic was never answered")
	}
}

// A panicking retained chat turn is journalled as failed and the server keeps serving.
func TestRetainedChatPanicMarksTurnFailed(t *testing.T) {
	t.Parallel()
	server := startWebREST(t, &panicRunner{}, func(c *RESTConfig) {
		c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
	})
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	for _, tc := range []struct{ id, message, state string }{
		{"panics", "boom", "failed"},
		{"after", "hello", "completed"},
	} {
		body := fmt.Sprintf(`{"id":%q,"bot":"chief","message":%q}`, tc.id, tc.message)
		response := doJSON(t, http.MethodPost, webBaseURL(server)+"/v1/chat-turns", body, auth)
		_ = response.Body.Close()
		awaitChatTurn(t, server, tc.id, tc.state, auth)
	}
}
