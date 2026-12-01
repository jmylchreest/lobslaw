package scheduler_test

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/scheduler"
	"github.com/jmylchreest/lobslaw/internal/watch"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const watchID = "w1"

// watchProbe stands in for the agent turn: it reports a fixed state and records what it saw and sent.
type watchProbe struct {
	state   string
	mu      sync.Mutex
	prompts []string
	sent    []string
}

func (p *watchProbe) handler() scheduler.CommitmentHandler {
	return watch.Runner{
		Probe: func(_ context.Context, _ *lobslawv1.AgentCommitment, prompt string) (watch.Report, error) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.prompts = append(p.prompts, prompt)
			return watch.NewReport(p.state, "")
		},
		Notify: func(_ context.Context, _ *lobslawv1.AgentCommitment, body string) error {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.sent = append(p.sent, body)
			return nil
		},
		Active: func() bool { return true },
		Log:    slog.New(slog.DiscardHandler),
	}.Handle
}

func (p *watchProbe) counts() (probes, sent int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.prompts), len(p.sent)
}

func newWatchScheduler(t *testing.T, node *memory.RaftNode, nodeID string, p *watchProbe) *scheduler.Scheduler {
	t.Helper()
	reg := scheduler.NewHandlerRegistry()
	if err := reg.RegisterCommitment(watch.HandlerRef, p.handler(), scheduler.Idempotent()); err != nil {
		t.Fatal(err)
	}
	s, err := scheduler.NewScheduler(scheduler.Config{NodeID: nodeID, MaxSleep: 20 * time.Millisecond, ClaimTTL: time.Minute}, node, reg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func seedDueWatch(t *testing.T, node *memory.RaftNode) {
	t.Helper()
	memorytest.ActivateContracts(t, node, 4)
	spec, err := watch.NewSpec(time.Hour, time.Time{}, 0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]string{watch.ParamPrompt: "check the fare"}
	spec.SetParams(params)
	scheduler.SeedCommitmentForTest(t, node, &lobslawv1.AgentCommitment{
		Id: watchID, Reason: "the fare", Status: "pending", HandlerRef: watch.HandlerRef,
		Owner: "user:alice", Params: params, DueAt: timestamppb.New(time.Now().Add(-time.Second)),
	})
}

// rearmed reports whether the watch has been released for a check at least half an interval away.
func rearmed(node *memory.RaftNode) func() bool {
	return func() bool {
		c := scheduler.LoadCommitmentIfPresentForTest(node, watchID)
		return c.GetWatch() != nil && c.ClaimedBy == "" && c.DueAt.AsTime().After(time.Now().Add(30*time.Minute))
	}
}

// runUntil runs every scheduler until settled holds, then stops them all.
func runUntil(t *testing.T, settled func() bool, schedulers ...*scheduler.Scheduler) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for _, s := range schedulers {
		wg.Go(func() { _ = s.Run(ctx) })
	}
	defer wg.Wait()
	defer cancel()
	waitUntil(t, settled)
}

func waitUntil(t *testing.T, settled func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !settled() {
		if time.Now().After(deadline) {
			t.Fatal("the watch did not reach the expected state in 5s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The claim CAS is what keeps a watch single-fire across nodes; this names it rather than assuming it.
func TestWatchFiresOnceAcrossTwoNodes(t *testing.T) {
	t.Parallel()
	node, _ := scheduler.SingleNodeRaftForTest(t, "n1")
	p := &watchProbe{state: "£212.00"}
	seedDueWatch(t, node)

	// Both nodes saw the same due record; A fires first, then B claims from that same stale read.
	seen := scheduler.LoadCommitmentIfPresentForTest(node, watchID)
	now := time.Now()
	newWatchScheduler(t, node, "node-a", p).FireCommitmentForTest(t.Context(), proto.Clone(seen).(*lobslawv1.AgentCommitment), now)
	waitUntil(t, rearmed(node))
	before := scheduler.LoadCommitmentIfPresentForTest(node, watchID)
	newWatchScheduler(t, node, "node-b", p).FireCommitmentForTest(t.Context(), proto.Clone(seen).(*lobslawv1.AgentCommitment), now)

	// B's claim is synchronous, so a claim that got through would already show here.
	if after := scheduler.LoadCommitmentIfPresentForTest(node, watchID); after.ClaimedBy != "" || after.Revision != before.Revision {
		t.Fatalf("a claim from a stale read was accepted (claimed_by=%q, revision %d→%d)", after.ClaimedBy, before.Revision, after.Revision)
	}
	if probes, sent := p.counts(); probes != 1 || sent != 1 {
		t.Errorf("two nodes with the same watch due ran %d checks and sent %d messages; want one of each", probes, sent)
	}
	if got := scheduler.LoadCommitmentIfPresentForTest(node, watchID).GetWatch().GetObservation(); got != "£212.00" {
		t.Errorf("stored observation = %q", got)
	}
}

// A restarted node has nothing but the record; it must carry on from it rather than start blank.
func TestWatchResumesFromStoredStateAfterRestart(t *testing.T) {
	t.Parallel()
	node, _ := scheduler.SingleNodeRaftForTest(t, "n1")
	seedDueWatch(t, node)
	runUntil(t, rearmed(node), newWatchScheduler(t, node, "node-a", &watchProbe{state: "£212.00"}))

	// Bring the next check forward rather than wait an hour for it.
	c := scheduler.LoadCommitmentIfPresentForTest(node, watchID)
	c.DueAt = timestamppb.New(time.Now().Add(-time.Second))
	scheduler.SeedCommitmentForTest(t, node, c)

	restarted := &watchProbe{state: "£212.00"}
	runUntil(t, func() bool {
		c := scheduler.LoadCommitmentIfPresentForTest(node, watchID)
		return c.GetWatch().GetUnchangedRuns() == 1 && c.ClaimedBy == ""
	}, newWatchScheduler(t, node, "node-b", restarted))

	if probes, sent := restarted.counts(); probes != 1 || sent != 0 {
		t.Errorf("after restart: %d checks, %d messages; an unchanged value is not news, even to a fresh process", probes, sent)
	}
	if !strings.Contains(restarted.prompts[0], "£212.00") {
		t.Error("the restarted probe was not shown the stored observation")
	}
}
