package tools

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type deadlineAskRunner struct{}

func (deadlineAskRunner) RunToolCallLoop(ctx context.Context, _ compute.ProcessMessageRequest) (*compute.ProcessMessageResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestAskBotTimeout(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		timeout, parent, want time.Duration
	}{
		{name: "default", want: config.DefaultTeamAskTimeout},
		{name: "configured", timeout: 12 * time.Minute, want: 12 * time.Minute},
		{name: "parent deadline", timeout: 12 * time.Minute, parent: 30 * time.Second, want: 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := turn.WithIdentity(t.Context(), turn.Identity{BotID: "source", BotOwner: identity.User("alice"), Principal: identity.Bot("source")})
				if tc.parent != 0 {
					parent, cancel := context.WithTimeout(ctx, tc.parent)
					defer cancel()
					ctx = parent
				}
				profiles := messagingProfiles{
					"source": {ID: "source", Owner: "user:alice", MayMessage: []string{"target"}},
					"target": {ID: "target", Owner: "user:alice"},
				}
				builtins := NewBuiltins()
				if err := RegisterBotBuiltins(builtins, BotConfig{Registry: &authorizationBots{}, Resolver: profiles, Runner: deadlineAskRunner{}, AskTimeout: tc.timeout}); err != nil {
					t.Fatal(err)
				}
				ask, ok := builtins.Get("ask_bot")
				if !ok {
					t.Fatal("ask_bot missing")
				}
				start := time.Now()
				_, _, err := ask(ctx, map[string]string{"bot_id": "target", "question": "Review the draft."})
				if elapsed := time.Since(start); elapsed != tc.want || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("ask elapsed = %s, error = %v, want deadline after %s", elapsed, err, tc.want)
				}
			})
		})
	}
}

type authorizationBots struct {
	record *lobslawv1.BotRecord
	writes int
}

type messagingProfiles map[string]*compute.BotProfile

func (p messagingProfiles) ResolveBot(_ context.Context, id string) (*compute.BotProfile, error) {
	return p[id], nil
}

func TestMessagingEdgeDoesNotGrantAnotherOwnersAuthority(t *testing.T) {
	t.Parallel()
	for _, owner := range []string{"user:alice", "user:bob", ""} {
		profiles := messagingProfiles{
			"source": {ID: "source", Owner: "user:alice", MayMessage: []string{"target"}},
			"target": {ID: "target", Owner: owner},
		}
		err := checkMayMessage(context.Background(), profiles, "source", "target")
		if (err == nil) != (owner == "user:alice") {
			t.Fatalf("recipient owner %q: %v", owner, err)
		}
	}
}

func (r *authorizationBots) Get(context.Context, string) (*lobslawv1.BotRecord, error) {
	return r.record, nil
}
func (r *authorizationBots) List(context.Context) ([]*lobslawv1.BotRecord, error) {
	return []*lobslawv1.BotRecord{r.record}, nil
}
func (r *authorizationBots) Put(_ context.Context, rec *lobslawv1.BotRecord, _ uint64) (*lobslawv1.BotRecord, error) {
	r.writes++
	return rec, nil
}

func TestBotUpdateRejectsDifferentOwner(t *testing.T) {
	t.Parallel()
	reg := &authorizationBots{record: &lobslawv1.BotRecord{Id: "worker", Owner: "user:bob", Enabled: true}}
	ctx := turn.WithIdentity(context.Background(), turn.Identity{Principal: identity.User("alice"), UserID: "alice"})
	_, _, err := newBotUpdateHandler(reg)(ctx, map[string]string{"bot_id": "worker", "enabled": "false"})
	if err == nil || reg.writes != 0 || !reg.record.Enabled {
		t.Fatal("cross-owner update was not rejected before mutation")
	}
}
