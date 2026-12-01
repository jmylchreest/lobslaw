package node

import (
	"context"
	"fmt"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/scheduler"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/watch"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// watchProbeClaimShare keeps a probe to half its claim so a slow turn cannot let a second node start it.
const watchProbeClaimShare = 2

// wireWatchTools registers watch_create / list / cancel / report, dormant until data contract 4 is active.
func (n *Node) wireWatchTools(builtins *tools.Builtins) error {
	if err := tools.RegisterWatchBuiltins(builtins, tools.WatchConfig{Store: n.store, Raft: n.raft, Active: n.watchContractActive, Reachable: n.commitmentReachable}); err != nil {
		return fmt.Errorf("register watch builtins: %w", err)
	}
	for _, td := range tools.WatchToolDefs() {
		n.toolRegistry.SetAvailability(td.Name, n.watchContractActive)
		if err := n.toolRegistry.Register(td); err != nil {
			return fmt.Errorf("register watch tool %q: %w", td.Name, err)
		}
	}
	return nil
}

// registerWatchHandler installs agent:watch Idempotent, the only ordering that can re-arm; a crash mid-fire may repeat a message.
func (n *Node) registerWatchHandler() {
	runner := watch.Runner{Probe: n.runWatchProbe, Notify: n.notifyWatch, Active: n.watchContractActive, Log: n.log}
	// Boot registers each fixed handler once, so a duplicate cannot arise.
	_ = n.scheduler.Handlers().RegisterCommitment(watch.HandlerRef, runner.Handle, scheduler.Idempotent())
}

func (n *Node) watchContractActive() bool { return n.store != nil && n.store.WatchStateActive() }

// runWatchProbe runs one check as the watch's owner and returns its watch_report.
func (n *Node) runWatchProbe(ctx context.Context, c *lobslawv1.AgentCommitment, prompt string) (watch.Report, error) {
	req, err := n.commitmentTurnRequest(c, prompt, memory.WatchTurnPrefix)
	if err != nil {
		return watch.Report{}, err
	}
	// The observation lives on the record; an hourly probe in episodic memory is noise.
	req.SkipEpisodicIngest = true

	ctx, cancel := context.WithTimeout(ctx, n.scheduler.ClaimTTL()/watchProbeClaimShare)
	defer cancel()
	ctx, reports := watch.WithReports(ctx, req.TurnID)
	resp, err := n.agent.RunToolCallLoop(ctx, req)
	var approval string
	if resp != nil && resp.NeedsConfirmation {
		approval = resp.ConfirmationReason
	}
	return reports.Result(err, approval)
}

func (n *Node) notifyWatch(ctx context.Context, c *lobslawv1.AgentCommitment, body string) error {
	return n.notifyCommitment(ctx, c, c.Params[watch.ParamChannel], c.Params[watch.ParamChatID], "watch", body)
}
