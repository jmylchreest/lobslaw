package gateway

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

type continuationRunner struct {
	turn.Runner
	resume func(context.Context, turn.Request, []turn.Message) (*turn.Response, error)
}

func (r continuationRunner) Resume(
	ctx context.Context,
	req turn.Request,
	prior []turn.Message,
) (*turn.Response, error) {
	return r.resume(ctx, req, prior)
}

type continuationSessionStore struct {
	SessionStore
	appendLeg func(SessionRef, string, []turn.Message)
}

func (s continuationSessionStore) Append(
	ctx context.Context,
	ref SessionRef,
	turnID string,
	msgs []turn.Message,
) (SessionPosition, error) {
	s.appendLeg(ref, turnID, msgs)
	return s.SessionStore.Append(ctx, ref, turnID, msgs)
}

func TestChannelResumeHoldsConversationGateThroughPersistence(t *testing.T) {
	for _, channel := range []string{"telegram", "slack", ChannelSignal} {
		for _, mode := range []QueueMode{QueueSerial, QueueLatest, QueueDebounce, QueueOff, QueueSmart} {
			t.Run(channel+"/"+string(mode), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ref := SessionRef{Channel: channel, ChannelID: "555.notice.thread", UserID: "alice"}
					switch channel {
					case "slack":
						ref.ChannelID = "C1/123.45"
					case ChannelSignal:
						ref.ChannelID = signalTestACI
					}
					key := cacheKey(ref)
					leaser := &fakeLeaser{}
					g := NewTurnGate(mode, time.Second, discardLogger()).WithLeaser(leaser, time.Hour)
					active, d := g.acquire(context.Background(), key, "follow-up", "text", true)
					if d != Admitted {
						t.Fatal(d)
					}
					store := newFakeSessionStore()
					persisting := make(chan struct{})
					finishAppend := make(chan struct{})
					tail := []turn.Message{{Role: "assistant", Content: "approved result"}}
					persisted := []turn.Message{{TurnID: "paused-turn", Role: "assistant", Content: "approved result"}}
					prior := []turn.Message{{Role: "user", Content: "paused request"}}
					resumed := false
					runner := continuationRunner{resume: func(
						_ context.Context,
						req turn.Request,
						got []turn.Message,
					) (*turn.Response, error) {
						resumed = true
						if req.TurnID != "paused-turn" || !reflect.DeepEqual(got, prior) {
							t.Errorf("continuation changed: %s, %v", req.TurnID, got)
						}
						return &turn.Response{
							Reply: "approved result", Messages: append(slices.Clone(prior), tail...), TurnStartIndex: len(prior),
						}, nil
					}}
					durable := continuationSessionStore{SessionStore: store, appendLeg: func(
						gotRef SessionRef,
						turnID string,
						msgs []turn.Message,
					) {
						if gotRef != ref || turnID != "paused-turn" || !reflect.DeepEqual(msgs, persisted) {
							t.Errorf("wrong persisted leg: %v, %s, %v", gotRef, turnID, msgs)
						}
						close(persisting)
						<-finishAppend
					}}
					conv := newConversationLog(durable, nil, ConversationConfig{}, discardLogger())
					p := &Prompt{
						ID: "prompt", TurnID: "paused-turn", SessionID: ref.ChannelID, RaisedFor: ref.UserID,
						ChannelID: "555", Continuation: &Continuation{Messages: prior},
					}
					switch channel {
					case "slack":
						p.ChannelID = "C1"
					case ChannelSignal:
						p.ChannelID = signalTestACI
					}
					resume := channelResumeForTest(channel, g, conv, runner, p)
					done := make(chan struct{})
					go func() { defer close(done); resume() }()
					synctest.Wait()
					if resumed {
						t.Error("resume overlapped the follow-up turn")
					}
					other, d := g.acquire(context.Background(), key+"-other", "other", "text", true)
					if d != Admitted {
						t.Fatal("unrelated conversation blocked")
					}
					other.Release()
					active.Release()
					<-persisting
					keys, turns, handles := leaser.stats()
					last := len(handles) - 1
					if keys[last] != key || turns[last] != p.TurnID || handles[last].released.Load() {
						t.Errorf("resume did not hold its cluster lease during append: %v, %v", keys, turns)
					}
					nextAdmitted := false
					go func() {
						l, d := g.acquireContinuation(context.Background(), key, "next")
						if d != Admitted {
							t.Errorf("next leg got %v", d)
						}
						nextAdmitted = true
						l.Release()
					}()
					synctest.Wait()
					if nextAdmitted {
						t.Error("next leg started before persistence finished")
					}
					close(finishAppend)
					<-done
					synctest.Wait()
					if !nextAdmitted || !handles[last].released.Load() {
						t.Error("resume did not release the conversation")
					}
					tr, err := store.LoadTranscript(context.Background(), ref)
					if err != nil || !reflect.DeepEqual(tr.Messages, persisted) {
						t.Errorf("persisted transcript: %v, %v", tr.Messages, err)
					}
				})
			})
		}
	}
}

func TestChannelResumeReleasesGateOnErrorOrFurtherConfirmation(t *testing.T) {
	for _, channel := range []string{"telegram", "slack", ChannelSignal} {
		for _, outcome := range []string{"error", "confirmation"} {
			t.Run(channel+"/"+outcome, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					leaser := &fakeLeaser{}
					g := NewTurnGate(QueueSerial, 0, discardLogger()).WithLeaser(leaser, time.Hour)
					runner := continuationRunner{resume: func(context.Context, turn.Request, []turn.Message) (*turn.Response, error) {
						if outcome == "error" {
							return nil, errors.New("resume failed")
						}
						return &turn.Response{NeedsConfirmation: true}, nil
					}}
					p := &Prompt{
						ID: "prompt", TurnID: "paused-turn", ChannelID: "555",
						SessionID: "chat", Continuation: &Continuation{},
					}
					channelResumeForTest(channel, g, nil, runner, p)()
					_, _, handles := leaser.stats()
					if len(handles) != 1 || !handles[0].released.Load() {
						t.Fatal("resume left the cluster lease held")
					}
					g.mu.Lock()
					defer g.mu.Unlock()
					if len(g.sessions) != 0 {
						t.Fatal("resume left the local gate held")
					}
				})
			})
		}
	}
}

func channelResumeForTest(channel string, g *TurnGate, conv *conversationLog, runner turn.Runner, p *Prompt) func() {
	return channelResumeWithDecision(channel, g, conv, runner, p, PromptApproved)
}

// channelResumeWithDecision resumes p while the registry reports decision for it.
func channelResumeWithDecision(channel string, g *TurnGate, conv *conversationLog, runner turn.Runner, p *Prompt, decision PromptDecision) func() {
	client := &http.Client{Transport: pendingScopeTransport{}}
	if channel == "telegram" {
		h := &TelegramHandler{
			gate: g, conv: conv, runner: runner, log: discardLogger(),
			base: "https://telegram.invalid", client: client,
			cfg: TelegramConfig{Prompts: &fakePrompts{prompt: &Prompt{ID: "next", Decision: decision}}},
		}
		return func() { h.resumeAfterApproval(context.Background(), p) }
	}
	if channel == ChannelSignal {
		h := &SignalHandler{
			gate: g, conv: conv, runner: runner, log: discardLogger(),
			cfg:            SignalConfig{Prompts: &fakePrompts{prompt: &Prompt{ID: "next", Decision: decision}}},
			pendingPrompts: make(map[string]signalPending),
			pendingScope:   make(map[string]scopedOperation),
		}
		return func() { h.resumeAfterApproval(context.Background(), p) }
	}
	h := &SlackHandler{
		gate: g, conv: conv, runner: runner, log: discardLogger(),
		api: newSlackAPI("test", "https://slack.invalid", client),
		cfg: SlackConfig{Prompts: &fakePrompts{prompt: &Prompt{ID: "next", Decision: decision}}},
	}
	return func() { h.resumeAfterApproval(context.Background(), p, "123.45") }
}

// Sheardo on #511: every channel refuses a resume whose approval expired while it waited for the gate.
func TestChannelResumeRefusesExpiredApproval(t *testing.T) {
	for _, channel := range []string{"telegram", "slack", ChannelSignal} {
		t.Run(channel, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := NewTurnGate(QueueSerial, 0, discardLogger()).WithLeaser(&fakeLeaser{}, time.Hour)
				resumed := false
				runner := continuationRunner{resume: func(context.Context, turn.Request, []turn.Message) (*turn.Response, error) {
					resumed = true
					return &turn.Response{}, nil
				}}
				p := &Prompt{ID: "prompt", TurnID: "paused-turn", ChannelID: "555", SessionID: "chat", Continuation: &Continuation{}}
				channelResumeWithDecision(channel, g, nil, runner, p, PromptTimedOut)()
				if resumed {
					t.Fatal("an expired approval resumed the original request")
				}
			})
		})
	}
}

func TestChannelResumeStopsOnLeaseLoss(t *testing.T) {
	for _, channel := range []string{"telegram", "slack", ChannelSignal} {
		t.Run(channel, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				leaser := &fakeLeaser{beatErr: errors.New("ownership CAS failed"), beatErrAt: 1}
				g := NewTurnGate(QueueOff, 0, discardLogger()).WithLeaser(leaser, time.Second)
				ref := SessionRef{Channel: channel, ChannelID: "555", UserID: "alice"}
				conv := newConversationLog(nil, nil, ConversationConfig{}, discardLogger())
				var seen context.Context
				var stopped bool
				finish := make(chan struct{})
				runner := continuationRunner{resume: func(ctx context.Context, _ turn.Request, _ []turn.Message) (*turn.Response, error) {
					seen = ctx
					select {
					case <-ctx.Done():
						stopped = true
					case <-finish:
					}
					<-finish
					return &turn.Response{Reply: "finished"}, ctx.Err()
				}}
				p := &Prompt{ID: "prompt", TurnID: "turn", SessionID: ref.ChannelID, RaisedFor: ref.UserID, ChannelID: "555", Continuation: &Continuation{}}
				resume := channelResumeForTest(channel, g, conv, runner, p)
				done := make(chan struct{})
				go func() { defer close(done); resume() }()
				synctest.Wait()
				synctest.Sleep(time.Second)
				synctest.Wait()
				if !stopped || seen == nil || !errors.Is(context.Cause(seen), ErrLeaseLost) {
					t.Error("running continuation did not see lease-lost cancellation")
				}
				if _, d := g.Acquire(t.Context(), cacheKey(ref), "next", "hi"); d != Dropped {
					t.Error("cancelled continuation released local ownership before unwind")
				}
				close(finish)
				<-done
				_, _, handles := leaser.stats()
				if !handles[0].released.Load() {
					t.Error("unwound continuation did not release lease")
				}
			})
		})
	}
}
