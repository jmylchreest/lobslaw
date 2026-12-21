package node

import (
	"fmt"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/skills"
	"github.com/jmylchreest/lobslaw/internal/tools"
)

func (n *Node) wireComputeTeamsStage() error {
	if n.botSvc != nil && n.groupSvc == nil {
		n.groupSvc = memory.NewGroupService(n.raft, n.store)
	}
	if n.inboxSvc == nil && n.raft != nil && n.store != nil {
		n.inboxSvc = memory.NewInboxService(n.raft, n.store, 0)
	}
	if n.inboxWake == nil {
		n.inboxWake = make(chan struct{}, 1)
	}
	if n.inboxSvc != nil {
		n.inboxAPI = wakingInbox{InboxService: n.inboxSvc, wake: n.wakeInboxDrain}
	}
	return n.wireTeamTools()
}

// toolCatalogueOrNil exposes the registered tools to the gateway's
// picker. Nil on a node with no registry, which the endpoint reports as
// 503 rather than an empty list.
func (n *Node) toolCatalogueOrNil() gateway.ToolCatalogue {
	if n.toolRegistry == nil {
		return nil
	}
	return toolCatalogueAdapter{reg: n.toolRegistry, skills: n.skillRegistry}
}

type toolCatalogueAdapter struct {
	reg    *tools.Registry
	skills *skills.Registry
}

func (a toolCatalogueAdapter) List() []gateway.ToolInfo {
	defs := a.reg.List()
	out := make([]gateway.ToolInfo, 0, len(defs))
	for _, d := range defs {
		out = append(out, gateway.ToolInfo{Name: d.Name, Description: d.Description})
	}
	return append(out, a.proseSkills(out)...)
}

// proseSkills lists shared prose skills whose names no tool already uses; listing grants nothing.
func (a toolCatalogueAdapter) proseSkills(taken []gateway.ToolInfo) []gateway.ToolInfo {
	if a.skills == nil {
		return nil
	}
	names := make(map[string]bool, len(taken))
	for _, t := range taken {
		names[t.Name] = true
	}
	var out []gateway.ToolInfo
	for _, s := range a.skills.List() {
		if s.Manifest.Runtime != skills.RuntimeProse || s.Tier == skills.TierAgent || names[s.Manifest.Name] {
			continue
		}
		out = append(out, gateway.ToolInfo{Name: s.Manifest.Name, Description: s.Manifest.Description, Kind: console.ToolKindProseSkill})
	}
	return out
}

func (n *Node) wireTeamTools() error {
	if n.builtinsRegistry == nil || n.toolRegistry == nil || n.botSvc == nil {
		return nil
	}
	if err := tools.RegisterBotBuiltins(n.builtinsRegistry, tools.BotConfig{
		Registry:   n.botSvc,
		Resolver:   botResolverOrNil(n.botSvc),
		Runner:     teamTaskRunner{n: n},
		Inbox:      n.inboxAPI,
		AskTimeout: n.cfg.ComputeTeams.AskTimeout,
	}); err != nil {
		return err
	}
	if err := tools.RegisterInboxBuiltins(n.builtinsRegistry, tools.InboxConfig{
		Service: n.inboxAPI,
		Bots:    botResolverOrNil(n.botSvc),
	}); err != nil {
		return err
	}
	for _, td := range append(tools.BotToolDefs(), tools.InboxToolDefs()...) {
		n.toolRegistry.SetAvailability(td.Name, n.teamContractActive)
		if err := n.toolRegistry.Register(td); err != nil {
			return fmt.Errorf("register team tool %q: %w", td.Name, err)
		}
	}
	return nil
}

func (n *Node) teamsActive() bool {
	return gateComputeTeams(n.cfg) && n.teamContractActive()
}

func (n *Node) teamContractActive() bool {
	if n.store == nil {
		return false
	}
	state, err := n.store.ContractState()
	return err == nil && state.Active >= 2
}
