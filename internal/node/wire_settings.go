package node

import (
	"context"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/settings"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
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

// settingsPolicyDefaults lets the operator role change live settings; with no rule the change is refused.
func settingsPolicyDefaults() []types.PolicyRule {
	return []types.PolicyRule{
		{ID: "default-operator-settings-write", Subject: "role:operator", Action: settings.ActionWrite, Resource: settings.ResourcePrefix + "*", Effect: types.EffectAllow, Priority: -1 << 30},
	}
}

// wireSettingsService builds the settings admin and serves the leader's side of forwarded writes.
func (n *Node) wireSettingsService() error {
	if n.liveSettings == nil || n.store == nil || n.raft == nil || n.policyEngine == nil || n.auditLog == nil || n.cfg.File == nil {
		return nil
	}
	n.settingsAdmin = &settings.Admin{
		File:      n.cfg.File,
		Live:      n.liveSettings,
		Store:     memory.NewClusterSettingsStore(n.raft, n.store, n.cfg.MemoryKey),
		Authorize: n.policyEngine.Evaluate,
		Audit:     n.auditLog.Append,
		Log:       n.log,
		IsLeader:  n.raft.IsLeader,
		Forward:   settings.NewForwarder(n.raft.LeaderConn),
		Ready:     func() bool { return len(n.auditLog.Sinks()) > 0 },
	}
	pb.RegisterSettingsServiceServer(n.server, &settings.Server{Admin: n.settingsAdmin})
	return nil
}

// settingsAdminOrNil serves the settings routes on a node that wired the settings admin.
func (n *Node) settingsAdminOrNil() gateway.SettingsAdmin {
	if n.settingsAdmin == nil {
		return nil
	}
	return n.settingsAdmin
}
