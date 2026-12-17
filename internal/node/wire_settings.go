package node

import (
	"context"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/settings"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

// wireLiveSettings builds the config.toml view of the live limits and, on a raft node, follows the stored overrides.
func (n *Node) wireLiveSettings() error {
	var src settings.Source
	if n.store != nil {
		src = memory.NewClusterSettingsStore(n.raft, n.store, n.cfg.MemoryKey)
	}
	live := settings.NewLive(n.cfg.Compute, src, n.log)
	n.liveSettings = live
	if src == nil {
		return nil
	}
	// Hook first, so an entry applied during the first read still queues a reload.
	n.fsm.SetIntegrationSettingsChangeCallback(live.OnSettingsChange)
	if err := live.Reload(); err != nil {
		n.log.Warn("settings: stored overrides unreadable; using config.toml values", "err", err)
	}
	n.background.Go(context.Background(), live.Run)
	return nil
}

// budgetSource yields the per-turn caps as each turn starts; without live settings it serves the file values.
func (n *Node) budgetSource() turn.BudgetSource {
	if n.liveSettings != nil {
		return n.liveSettings.Caps
	}
	caps := compute.FromComputeConfig(n.cfg.Compute)
	return func() turn.BudgetCaps { return caps }
}

// contextBudgetSource yields the history budget as each turn starts, or nil to keep the file value.
func (n *Node) contextBudgetSource() func() compute.ContextBudget {
	if n.liveSettings == nil {
		return nil
	}
	return n.liveSettings.ContextBudget
}

// recallLimitsSource yields the passive recall bounds as each turn starts, or nil to keep the file values.
func (n *Node) recallLimitsSource() func() (int, int) {
	if n.liveSettings == nil {
		return nil
	}
	return n.liveSettings.RecallLimits
}
