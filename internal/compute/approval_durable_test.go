package compute

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// The cluster half of "approved for the rest of this conversation".
// A process-local map was defensible against restarts and was never
// defensible against a second node: the user answered in one
// conversation and got asked again because the next message landed
// somewhere else.

// fakeGrants stands in for the replicated store, so this package can
// exercise the wiring without a raft.
type fakeGrants struct {
	granted map[string]string // key -> grantedBy
	err     error
	calls   int
}

func newFakeGrants() *fakeGrants { return &fakeGrants{granted: map[string]string{}} }

func (f *fakeGrants) Grant(_ context.Context, sessionID, action, resource, by string) error {
	f.calls++
	if f.err != nil {
		return f.err
	}
	f.granted[sessionID+"|"+action+"|"+resource] = by
	return nil
}

func (f *fakeGrants) Granted(sessionID, action, resource string) bool {
	_, ok := f.granted[sessionID+"|"+action+"|"+resource]
	return ok
}

func turnCtx(channel, channelID string) context.Context {
	return turn.WithIdentity(context.Background(), turn.Identity{
		UserID:    "tg-alice",
		Principal: identity.Principal("user:alice"),
		Channel:   channel,
		ChannelID: channelID,
	})
}

func TestAGrantReachesTheDurableStore(t *testing.T) {
	t.Parallel()
	fake := newFakeGrants()
	s := NewSessionApprovals()
	s.SetDurable(fake)

	if !s.Grant(turnCtx("telegram", "42"), "tool:exec", "shell") {
		t.Fatal("the grant was not recorded")
	}
	if by := fake.granted["telegram:42|tool:exec|shell"]; by != "user:alice" {
		t.Errorf("durable store has %q; the grant did not replicate with its principal", by)
	}
}

// The case the whole change exists for: this process never saw the
// approval, and honours it anyway.
func TestAGrantFromElsewhereIsHonouredHere(t *testing.T) {
	t.Parallel()
	fake := newFakeGrants()
	fake.granted["telegram:42|tool:exec|shell"] = "user:alice"

	s := NewSessionApprovals()
	s.SetDurable(fake)
	if !s.Granted(turnCtx("telegram", "42"), "tool:exec", "shell") {
		t.Error("a grant given on another node was not honoured")
	}
}

func TestAFailedReplicationDoesNotGrantLocally(t *testing.T) {
	t.Parallel()
	fake := newFakeGrants()
	fake.err = errors.New("not the leader")
	s := NewSessionApprovals()
	s.SetDurable(fake)
	ctx := turnCtx("telegram", "42")
	if s.Grant(ctx, "tool:exec", "shell") {
		t.Error("a failed replication reported a recorded grant")
	}
	if s.Granted(ctx, "tool:exec", "shell") {
		t.Error("a failed replication left a local grant")
	}
	if err := s.DurableGrantErr(ctx, "tool:exec", "shell"); !errors.Is(err, fake.err) {
		t.Errorf("DurableGrantErr = %v; want %v", err, fake.err)
	}
}

func TestWiringADurableStoreDiscardsLocalGrants(t *testing.T) {
	t.Parallel()
	s := NewSessionApprovals()
	ctx := turnCtx("telegram", "42")
	if !s.Grant(ctx, "tool:exec", "shell") {
		t.Fatal("the local grant was not recorded")
	}
	s.SetDurable(newFakeGrants())
	if s.Granted(ctx, "tool:exec", "shell") {
		t.Error("a local grant bypassed the durable store")
	}
	s.SetDurable(nil)
	if s.Granted(ctx, "tool:exec", "shell") {
		t.Error("an obsolete local grant reappeared after detaching the store")
	}
}

// Without a durable store it is the process-local map it always was —
// the behaviour a node with no raft gets, rather than a silently
// missing feature.
func TestWithoutADurableStoreItIsStillProcessLocal(t *testing.T) {
	t.Parallel()
	s := NewSessionApprovals()
	ctx := turnCtx("telegram", "42")
	if !s.Grant(ctx, "tool:exec", "shell") {
		t.Fatal("the grant was not recorded")
	}
	if !s.Granted(ctx, "tool:exec", "shell") {
		t.Error("the process-local grant was not honoured")
	}
	if s.DurableGrantErr(ctx, "tool:exec", "shell") != nil {
		t.Error("DurableGrantErr errored with no store wired")
	}
}

// A turn with no conversation identity has nothing to scope a grant
// to, and a key derived from nothing matches everything.
func TestAnAnonymousTurnCannotGrant(t *testing.T) {
	t.Parallel()
	fake := newFakeGrants()
	s := NewSessionApprovals()
	s.SetDurable(fake)

	if s.Grant(context.Background(), "tool:exec", "shell") {
		t.Error("an anonymous turn recorded a grant")
	}
	if fake.calls != 0 {
		t.Error("an anonymous turn reached the durable store")
	}
	if s.Granted(context.Background(), "tool:exec", "shell") {
		t.Error("an anonymous turn was granted")
	}
}

// The durable lookup is scoped the same way the local one is.
func TestTheDurableLookupIsPerConversation(t *testing.T) {
	t.Parallel()
	fake := newFakeGrants()
	fake.granted["telegram:42|tool:exec|shell"] = "user:alice"
	s := NewSessionApprovals()
	s.SetDurable(fake)

	if s.Granted(turnCtx("telegram", "99"), "tool:exec", "shell") {
		t.Error("a durable grant reached another conversation")
	}
	if s.Granted(turnCtx("rest", "42"), "tool:exec", "shell") {
		t.Error("a durable grant reached the same id on another channel")
	}
}

// A nil store grants nothing, so the zero value is the safe one.
func TestANilApprovalStoreGrantsNothing(t *testing.T) {
	t.Parallel()
	var s *SessionApprovals
	if s.Granted(turnCtx("telegram", "42"), "tool:exec", "shell") {
		t.Error("a nil store granted")
	}
}

type durableTestGrants struct{ *memory.SessionGrantStore }

func (d durableTestGrants) Grant(ctx context.Context, sessionID, action, resource, by string) error {
	_, err := d.SessionGrantStore.Grant(ctx, memory.GrantRequest{
		SessionID: sessionID, Action: action, Resource: resource, GrantedBy: by,
	})
	return err
}

func TestSameNodeGrantHonoursDurableRevocation(t *testing.T) {
	t.Parallel()
	for _, bySession := range []bool{false, true} {
		name := "by ID"
		if bySession {
			name = "by conversation"
		}
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t)
			durable, err := memory.NewSessionGrantStore(&taskTestLog{fsm: memory.NewFSM(env.store)}, env.store, 0)
			if err != nil {
				t.Fatal(err)
			}
			s := NewSessionApprovals()
			s.SetDurable(durableTestGrants{SessionGrantStore: durable})
			ctx := turnCtx("telegram", "42")
			if !s.Grant(ctx, "tool:exec", "shell") || !s.Granted(ctx, "tool:exec", "shell") {
				t.Fatal("the durable grant was not honoured")
			}
			service := policy.NewServiceWithEngine(nil, env.policy)
			service.SetSessionGrants(durable)
			req := &pb.RevokeSessionGrantsRequest{Ids: []string{memory.GrantKey("telegram:42", "tool:exec", "shell")}}
			if bySession {
				req = &pb.RevokeSessionGrantsRequest{SessionId: "telegram:42"}
			}
			revoked, err := service.RevokeSessionGrants(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if len(revoked.GetRevoked()) != 1 {
				t.Fatalf("revoked %v; want one grant", revoked)
			}
			if s.Granted(ctx, "tool:exec", "shell") {
				t.Error("the granting node still honoured a revoked grant")
			}
			s.SetDurable(nil)
			if s.Granted(ctx, "tool:exec", "shell") {
				t.Error("a durable grant left a local copy")
			}
		})
	}
}

func TestSameNodeGrantExpiresWithoutASweep(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	durable, err := memory.NewSessionGrantStore(&taskTestLog{fsm: memory.NewFSM(env.store)}, env.store, 0)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		s := NewSessionApprovals()
		s.SetDurable(durableTestGrants{SessionGrantStore: durable})
		ctx := turnCtx("telegram", "42")
		if !s.Grant(ctx, "tool:exec", "shell") {
			t.Fatal("the grant was not recorded")
		}
		synctest.Sleep(memory.DefaultSessionGrantTTL - time.Nanosecond)
		if !s.Granted(ctx, "tool:exec", "shell") {
			t.Fatal("the grant expired before its TTL")
		}
		synctest.Sleep(time.Nanosecond)
		if s.Granted(ctx, "tool:exec", "shell") {
			t.Error("the granting node honoured an expired grant")
		}
		if _, err := env.store.Get(memory.BucketSessionGrants, memory.GrantKey("telegram:42", "tool:exec", "shell")); err != nil {
			t.Fatalf("expiry required removing the durable record: %v", err)
		}
	})
}
