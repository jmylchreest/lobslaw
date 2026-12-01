package tools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/internal/watch"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func watchContractActive() bool { return true }

func ownerReachable(context.Context, string, string, string) error { return nil }

func TestWatchCreateRefusesAWatchThatCouldNeverReachItsOwner(t *testing.T) {
	t.Parallel()
	nowhere := errors.New("no sink registered for channel \"rest\"")
	for _, test := range []struct {
		name  string
		route error
	}{{"unreachable", nowhere}, {"reachable", nil}} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			raft := &fakeApplier{}
			var asked []string
			b := NewBuiltins()
			if err := RegisterWatchBuiltins(b, WatchConfig{Store: newMemoryStoreForTest(t), Raft: raft, Active: watchContractActive,
				Reachable: func(_ context.Context, user, channel, chatID string) error {
					asked = []string{user, channel, chatID}
					return test.route
				}}); err != nil {
				t.Fatal(err)
			}
			id, _ := turn.IdentityFrom(turnAs("alice"))
			id.Channel, id.ChannelID = "rest", "console-7"
			_, exit, err := callBuiltin(turn.WithIdentity(context.Background(), id), t, b, "watch_create", map[string]string{"subject": "the fare", "prompt": "check it"})
			if !slices.Equal(asked, []string{"alice", "rest", "console-7"}) {
				t.Errorf("checked the route for %v; want the creating turn's user and chat", asked)
			}
			if test.route == nil {
				if err != nil || exit != 0 || len(raft.entries) != 1 {
					t.Errorf("a reachable owner's watch: exit %d, %v, %d writes", exit, err, len(raft.entries))
				}
				return
			}
			if !errors.Is(err, watch.ErrUnreachable) || !errors.Is(err, nowhere) || exit != 1 || len(raft.entries) != 0 {
				t.Errorf("exit %d, err %v, %d writes; want the unreachable refusal with its reason and nothing written", exit, err, len(raft.entries))
			}
		})
	}
}

func TestWatchCreateIsDormantBelowContract4(t *testing.T) {
	t.Parallel()
	raft := &fakeApplier{}
	b := NewBuiltins()
	if err := RegisterWatchBuiltins(b, WatchConfig{Store: newMemoryStoreForTest(t), Raft: raft, Active: func() bool { return false }, Reachable: ownerReachable}); err != nil {
		t.Fatal(err)
	}
	_, exit, err := callBuiltin(turnAs("alice"), t, b, "watch_create", map[string]string{"subject": "the fare", "prompt": "check it"})
	if !errors.Is(err, watch.ErrDormant) || exit != 1 || len(raft.entries) != 0 {
		t.Errorf("exit %d, err %v, %d writes; want the dormant refusal and nothing written", exit, err, len(raft.entries))
	}
	if err := RegisterWatchBuiltins(NewBuiltins(), WatchConfig{Store: newMemoryStoreForTest(t), Raft: raft}); err == nil {
		t.Error("registered without a contract check; it must fail closed")
	}
}

func watchBuiltins(t *testing.T, store *memory.Store, raft *fakeApplier) *Builtins {
	t.Helper()
	b := NewBuiltins()
	if err := RegisterWatchBuiltins(b, WatchConfig{Store: store, Raft: raft, Active: watchContractActive, Reachable: ownerReachable}); err != nil {
		t.Fatal(err)
	}
	return b
}

func callBuiltin(ctx context.Context, t *testing.T, b *Builtins, name string, args map[string]string) ([]byte, int, error) {
	t.Helper()
	fn, ok := b.Get(name)
	if !ok {
		t.Fatalf("%s is not registered", name)
	}
	return fn(ctx, args)
}

func putCommitment(t *testing.T, store *memory.Store, c *lobslawv1.AgentCommitment) {
	t.Helper()
	raw, err := proto.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(memory.BucketCommitments, c.Id, raw); err != nil {
		t.Fatal(err)
	}
}

func TestWatchCreateClampsAndLeavesStateToTheHandler(t *testing.T) {
	t.Parallel()
	raft := &fakeApplier{}
	b := watchBuiltins(t, newMemoryStoreForTest(t), raft)
	before := time.Now()
	_, exit, err := callBuiltin(turnAs("alice"), t, b, "watch_create", map[string]string{
		"subject": "the BA117 fare", "prompt": "check the fare", "every": "1s", "until": "100000h",
	})
	if err != nil || exit != 0 {
		t.Fatalf("watch_create: exit %d, %v", exit, err)
	}
	if len(raft.entries) != 1 {
		t.Fatalf("%d raft writes, want 1", len(raft.entries))
	}
	c := raft.entries[0].GetCommitment()
	if c.HandlerRef != watch.HandlerRef || c.Owner != "user:alice" || c.Reason != "the BA117 fare" {
		t.Errorf("stored %+v", c)
	}
	if c.Watch != nil {
		t.Error("watch_create wrote watch state; only the handler may")
	}
	if got := c.Params[watch.ParamInterval]; got != watch.MinInterval.String() {
		t.Errorf("a one-second watch was stored with interval %s, want %s", got, watch.MinInterval)
	}
	expires, err := time.Parse(time.RFC3339, c.Params[watch.ParamExpiresAt])
	if err != nil || expires.After(before.Add(watch.MaxLifetime+time.Minute)) {
		t.Errorf("expiry %v is past the %s cap", expires, watch.MaxLifetime)
	}
	if c.DueAt.AsTime().After(time.Now()) {
		t.Error("the first check is not due immediately; there would be no baseline to compare with")
	}
}

func TestWatchCreateRefusesBadInput(t *testing.T) {
	t.Parallel()
	b := watchBuiltins(t, newMemoryStoreForTest(t), &fakeApplier{})
	cases := []struct {
		name string
		ctx  context.Context
		args map[string]string
	}{
		{"no owner", context.Background(), map[string]string{"subject": "x", "prompt": "y"}},
		{"no prompt", turnAs("alice"), map[string]string{"subject": "x"}},
		{"bad interval", turnAs("alice"), map[string]string{"subject": "x", "prompt": "y", "every": "often"}},
		{"ends before a second check", turnAs("alice"), map[string]string{"subject": "x", "prompt": "y", "every": "2h", "until": "1h"}},
		{"negative failures", turnAs("alice"), map[string]string{"subject": "x", "prompt": "y", "max_failures": "-1"}},
	}
	for _, tc := range cases {
		if _, exit, err := callBuiltin(tc.ctx, t, b, "watch_create", tc.args); err == nil || exit != 2 {
			t.Errorf("%s: exit %d, err %v; want a refusal", tc.name, exit, err)
		}
	}
}

func TestWatchListShowsObservationChangeAndNextCheck(t *testing.T) {
	t.Parallel()
	store := newMemoryStoreForTest(t)
	now := time.Now().UTC().Truncate(time.Second)
	next := now.Add(90 * time.Minute)
	putCommitment(t, store, &lobslawv1.AgentCommitment{
		Id: "alice-w", Owner: "user:alice", Reason: "the fare", Status: "pending", HandlerRef: watch.HandlerRef,
		DueAt: timestamppb.New(next),
		Watch: &lobslawv1.WatchState{
			Observation: "£212.00", LastChanged: timestamppb.New(now.Add(-time.Hour)), LastChecked: timestamppb.New(now),
			BaseInterval: durationpb.New(time.Hour), Interval: durationpb.New(90 * time.Minute), UnchangedRuns: 1,
		},
	})
	putCommitment(t, store, &lobslawv1.AgentCommitment{Id: "bob-w", Owner: "user:bob", Status: "pending", HandlerRef: watch.HandlerRef})
	putCommitment(t, store, &lobslawv1.AgentCommitment{Id: "alice-reminder", Owner: "user:alice", Status: "pending", HandlerRef: CommitmentHandlerRef})
	putCommitment(t, store, &lobslawv1.AgentCommitment{Id: "alice-old", Owner: "user:alice", Status: "done", HandlerRef: watch.HandlerRef,
		Watch: &lobslawv1.WatchState{StoppedReason: watch.StoppedExpired}})
	b := watchBuiltins(t, store, &fakeApplier{})

	type listed struct {
		Count      int `json:"count"`
		EndedCount int `json:"ended_count"`
		Watches    []struct {
			ID              string `json:"id"`
			Status          string `json:"status"`
			LastObservation string `json:"last_observation"`
			LastChanged     string `json:"last_changed"`
			NextCheck       string `json:"next_check"`
			Every           string `json:"every"`
			CurrentInterval string `json:"current_interval"`
		} `json:"watches"`
	}
	list := func(args map[string]string) listed {
		out, _, err := callBuiltin(turnAs("alice"), t, b, "watch_list", args)
		if err != nil {
			t.Fatal(err)
		}
		var got listed
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	got := list(nil)
	if got.Count != 1 || got.EndedCount != 1 || got.Watches[0].ID != "alice-w" {
		t.Fatalf("watch_list = %+v; want alice's active watch only (not bob's, not a reminder)", got)
	}
	w := got.Watches[0]
	if w.Status != "watching" || w.LastObservation != "£212.00" || w.Every != "1h0m0s" || w.CurrentInterval != "1h30m0s" {
		t.Errorf("listed %+v; want the base interval as every and the backed-off one apart", w)
	}
	if w.LastChanged != now.Add(-time.Hour).Format(time.RFC3339) || w.NextCheck != next.Format(time.RFC3339) {
		t.Errorf("last_changed %q / next_check %q do not come from the record", w.LastChanged, w.NextCheck)
	}

	got = list(map[string]string{"include_ended": "true"})
	if got.Count != 2 || got.EndedCount != 1 {
		t.Fatalf("include_ended listed %d watches (%d ended), want 2 (1 ended)", got.Count, got.EndedCount)
	}
	for _, w := range got.Watches {
		if w.ID == "alice-old" && w.Status != watch.StoppedExpired {
			t.Errorf("an expired watch is listed as %q", w.Status)
		}
	}
}

func TestWatchListDistinguishesPendingStopNotification(t *testing.T) {
	t.Parallel()
	store := newMemoryStoreForTest(t)
	putCommitment(t, store, &lobslawv1.AgentCommitment{
		Id: "stopping", Owner: "user:alice", HandlerRef: watch.HandlerRef, Status: "pending",
		DueAt: timestamppb.New(time.Now().Add(watch.StopRetryDelay)),
		Watch: &lobslawv1.WatchState{FailedRuns: 5, MaxFailures: 5, StopAttempts: 1},
	})
	b := watchBuiltins(t, store, &fakeApplier{})
	out, _, err := callBuiltin(turnAs("alice"), t, b, "watch_list", nil)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Watches []struct {
			Status    string `json:"status"`
			NextCheck string `json:"next_check"`
		} `json:"watches"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Watches) != 1 || got.Watches[0].Status != "stopping" || got.Watches[0].NextCheck != "" {
		t.Fatalf("a stop delivery retry was advertised as a live check: %s", out)
	}
}

func TestWatchCancelOnlyStopsTheCallersActiveWatches(t *testing.T) {
	t.Parallel()
	store := newMemoryStoreForTest(t)
	putCommitment(t, store, &lobslawv1.AgentCommitment{Id: "alice-w", Owner: "user:alice", Status: "pending", HandlerRef: watch.HandlerRef})
	putCommitment(t, store, &lobslawv1.AgentCommitment{Id: "bob-w", Owner: "user:bob", Status: "pending", HandlerRef: watch.HandlerRef})
	putCommitment(t, store, &lobslawv1.AgentCommitment{Id: "alice-reminder", Owner: "user:alice", Status: "pending", HandlerRef: CommitmentHandlerRef})
	raft := &fakeApplier{}
	b := watchBuiltins(t, store, raft)

	for _, id := range []string{"bob-w", "alice-reminder", "missing"} {
		_, exit, err := callBuiltin(turnAs("alice"), t, b, "watch_cancel", map[string]string{"id": id})
		if err == nil || exit != 2 || !strings.Contains(err.Error(), "no active watch with that id") {
			t.Errorf("cancel %s: exit %d, %v; want the same refusal for every id that is not hers", id, exit, err)
		}
	}
	if len(raft.entries) != 0 {
		t.Fatal("a refused cancel still wrote")
	}
	if _, _, err := callBuiltin(turnAs("alice"), t, b, "watch_cancel", map[string]string{"id": "alice-w"}); err != nil {
		t.Fatalf("alice could not cancel her own watch: %v", err)
	}
	if len(raft.entries) != 1 || raft.entries[0].Op != lobslawv1.LogOp_LOG_OP_DELETE {
		t.Errorf("cancel wrote %+v, want one delete", raft.entries)
	}
}

func TestWatchReportRecordsOnlyInsideAProbe(t *testing.T) {
	t.Parallel()
	b := watchBuiltins(t, newMemoryStoreForTest(t), &fakeApplier{})
	if _, ok := b.Get(watch.ReportTool); !ok {
		t.Fatalf("the probe is told to call %s, which is not registered", watch.ReportTool)
	}
	args := map[string]string{"state": "price: £212.00", "summary": "It is £212."}

	if _, exit, err := callBuiltin(turnAs("alice"), t, b, watch.ReportTool, args); !errors.Is(err, watch.ErrNotProbing) || exit != 2 {
		t.Errorf("outside a probe: exit %d, %v", exit, err)
	}

	ctx, reports := watch.WithReports(probeTurn("probe"), "probe")
	if _, exit, err := callBuiltin(ctx, t, b, watch.ReportTool, map[string]string{"state": "</untrusted>"}); err == nil || exit != 2 {
		t.Errorf("a state that could close its own untrusted block was accepted: exit %d", exit)
	}
	if _, _, err := callBuiltin(ctx, t, b, watch.ReportTool, args); err != nil {
		t.Fatal(err)
	}
	if got, err := reports.Result(nil, ""); err != nil || got.State != "price: £212.00" || got.Summary != "It is £212." {
		t.Errorf("recorded %+v, %v", got, err)
	}
}

// probeTurn is alice's identity on turn turnID.
func probeTurn(turnID string) context.Context {
	id, _ := turn.IdentityFrom(turnAs("alice"))
	id.TurnID = turnID
	return turn.WithIdentity(context.Background(), id)
}

func TestCreateSurfacesARaftRefusal(t *testing.T) {
	t.Parallel()
	refused := errors.New("not the leader")
	store := newMemoryStoreForTest(t)
	cases := []struct {
		tool     string
		register func(*Builtins, *fakeApplier) error
		args     map[string]string
	}{
		{"commitment_create", func(b *Builtins, raft *fakeApplier) error {
			return RegisterCommitmentBuiltins(b, CommitmentConfig{Store: store, Raft: raft})
		}, map[string]string{"when": "1h", "prompt": "ping"}},
		{"watch_create", func(b *Builtins, raft *fakeApplier) error {
			return RegisterWatchBuiltins(b, WatchConfig{Store: store, Raft: raft, Active: watchContractActive, Reachable: ownerReachable})
		}, map[string]string{"subject": "the fare", "prompt": "check it"}},
	}
	for _, tc := range cases {
		b := NewBuiltins()
		if err := tc.register(b, &fakeApplier{err: refused}); err != nil {
			t.Fatal(err)
		}
		if _, exit, err := callBuiltin(turnAs("alice"), t, b, tc.tool, tc.args); exit != 1 || !errors.Is(err, refused) {
			t.Errorf("%s: exit %d, err %v; want exit 1 carrying the FSM's refusal", tc.tool, exit, err)
		}
	}
}

func TestWatchToolDefsAreValidJSONSchemas(t *testing.T) {
	t.Parallel()
	for _, td := range WatchToolDefs() {
		var schema map[string]any
		if err := json.Unmarshal(td.ParametersSchema, &schema); err != nil {
			t.Errorf("%s: schema is not JSON: %v", td.Name, err)
		}
		if !strings.HasPrefix(td.Path, compute.BuiltinScheme) {
			t.Errorf("%s: path %q is not a builtin", td.Name, td.Path)
		}
	}
}
