package node

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/pkg/config"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const policyConfigSeederName = "policy-config-seeder"

func (n *Node) startPolicyConfigSeeding(ctx context.Context, startupTerm uint64) {
	if n.policySvc == nil {
		return
	}
	if n.cfg.Policy.RulesRevision == 0 {
		if len(n.cfg.Policy.Rules) > 0 {
			n.log.Info("policy: set policy.rules_revision to enable seeding on leadership changes")
		}
		return
	}
	if n.leaderGate == nil {
		return
	}
	go func() {
		err := singleton.Run(ctx, n.leaderGate, policyConfigSeederName, n.log, func(ctx context.Context) error {
			// Startup already ran the seeder if we still lead in that term.
			// Reconciliation stays on the startup path.
			if n.raft.Raft.CurrentTerm() != startupTerm {
				if _, err := n.seedPolicyRulesFromConfig(ctx); err != nil && ctx.Err() == nil {
					n.log.Warn("policy: seed from config failed", "err", err)
				}
			}
			<-ctx.Done()
			return nil
		})
		if err != nil && ctx.Err() == nil {
			n.log.Warn("policy config seeder stopped", "err", err)
		}
	}()
}

func (n *Node) seedDefaultPolicyRules(ctx context.Context) error {
	if n.raft == nil || n.store == nil || n.policySvc == nil {
		return nil
	}
	if !n.raft.IsLeader() {
		return nil
	}
	// Seed for every registered builtin — includes web_search when
	// Exa is configured, plus any future builtin registrations. We
	// iterate the live registry rather than the static StdlibToolDefs
	// so additive wiring in node.New doesn't need to update a second
	// list here.
	// A Raft-hosting node without the compute function has no
	// tool registry — nothing to seed. Skip cleanly.
	if n.toolRegistry == nil {
		return nil
	}
	configIDs, err := n.seedPolicyRulesFromConfig(ctx)
	if err != nil || configIDs == nil {
		return err
	}
	revision := uint64(n.cfg.Policy.RulesRevision)
	// defaultDenyBuiltins = builtins that need an explicit operator
	// allow before the agent can call them. The priority=10 deny
	// seed beats the priority=1 allow seed below; operators open
	// per-scope with an allow rule at priority ≥20.
	//
	// Currently empty. soul_* + oauth_* + credentials_* +
	// clawhub_install moved to noSeedTools (see below) because
	// the stacked deny+allow design tripped models — the LLM saw the
	// deny rule on introspection and refused to call the tool even
	// when an allow existed. research_start was here originally but
	// got the same treatment after operators reported the agent
	// refusing legitimate research requests on policy-blocked
	// systems with no override.
	defaultDenyBuiltins := map[string]bool{}

	// noSeedTools: tools (builtin, skill, or MCP) that get NEITHER
	// a default-allow nor a default-deny seed. The engine returns
	// "default-deny (no rule matched)" when scanned, so strangers
	// can't call them — but an operator [[policy.rules]] allow for
	// a specific scope passes cleanly without fighting a stacked
	// deny seed at priority 10. Used for sensitive owner-scoped
	// tools where "permission lives entirely in the operator
	// config" is the cleanest model. Currently builtin-only; future
	// skills with destructive actions (e.g. clear_workspace) extend
	// this map.
	noSeedTools := map[string]bool{
		"calendar_settings": true, "calendar_settings_update": true, "calendar_agenda": true, "calendar_list": true, "calendar_events": true, "calendar_event": true, "calendar_event_create": true, "calendar_event_update": true,
		"soul_get":              true,
		"soul_reset":            true,
		"soul_tune":             true,
		"soul_fragment_add":     true,
		"soul_fragment_remove":  true,
		"soul_history_rollback": true,
		"oauth_start":           true,
		"oauth_status":          true,
		"oauth_revoke":          true,
		"credentials_grant":     true,
		"credentials_revoke":    true,
		"clawhub_install":       true,
		// remote_ssh runs commands the MODEL composed, on a host that
		// holds a git push token. The default-allow seed exists because
		// builtins are lobslaw-curated with a well-understood blast
		// radius; here the blast radius is whatever the agent decides
		// to type. That the devbox is disposable bounds the damage and
		// does not make the decision ours to make for the operator.
		"remote_ssh": true,
		// remote_scp is the same argument plus one: it also touches the
		// LOCAL filesystem, which is where the cluster CA and the memory
		// key live. The fs guards refuse those paths, and the policy
		// question is still the operator's.
		"remote_scp": true,
		// Reading a workspace's Slack history is not in the same class
		// as read_file. Builtins are seeded default-allow because they
		// are lobslaw-curated with a well-understood blast radius; the
		// blast radius here is however much of a company's conversation
		// the bot has been invited to. The channel's allowed_channels
		// bounds WHICH conversations, and this leaves WHETHER AT ALL
		// entirely in the operator's [[policy.rules]].
		"slack_read_channel": true,
		"slack_search":       true,
	}
	// The team tools (bot_list, bot_create, bot_update, ask_bot,
	// tell_bot, inbox_*) are deliberately NOT here. A team whose
	// coordinator cannot list, add or reach its own bots is not a team,
	// and seeding them default-deny made the first "create a bot" fail
	// with "no rule matched". They are curated builtins like any other;
	// an operator tightens them with [[policy.rules]].

	// Seed tier-based rules ONLY for builtins (Path prefix
	// BuiltinScheme). Builtins are lobslaw-curated — operators get
	// them by virtue of running the binary, and they have well-
	// understood blast radius. Skills and MCP tools are unbounded
	// (a skill subprocess can do whatever its handler binary
	// allows; an MCP server can call any external API), so they
	// require an explicit operator [[policy.rules]] allow before
	// the agent can call them.
	//
	// Operators express "agent can use minimax for owner scope":
	//
	//   [[policy.rules]]
	//   id       = "owner-allow-minimax"
	//   subject  = "scope:owner"
	//   action   = "tool:exec"
	//   resource = "minimax.*"   # glob; matches all minimax.* tools
	//   effect   = "allow"
	//   priority = 10
	//
	// Skills get the same treatment — explicit allow per skill name.
	seedTargets := []*types.ToolDef{}
	for _, td := range n.toolRegistry.Registered() {
		if !strings.HasPrefix(td.Path, compute.BuiltinScheme) {
			continue
		}
		if noSeedTools[td.Name] {
			continue
		}
		seedTargets = append(seedTargets, td)
	}
	// Every id the builtin pass would legitimately write, so the
	// reconcile below can tell a live seed from one left behind by a
	// tool that is no longer registered.
	seedIDs := make(map[string]bool, len(seedTargets)*2)
	for _, td := range seedTargets {
		seedIDs["lobslaw-builtin-"+td.Name] = true
		if defaultDenyBuiltins[td.Name] {
			seedIDs["lobslaw-builtin-deny-"+td.Name] = true
		}
	}

	seeded := []string{}
	for _, td := range seedTargets {
		effect := seedEffect(td)
		priority := builtinAllowSeedPriority
		ruleID := "lobslaw-builtin-" + td.Name
		if defaultDenyBuiltins[td.Name] {
			effect = "deny"
			priority = builtinDenySeedPriority
			ruleID = "lobslaw-builtin-deny-" + td.Name
		}
		if configIDs[ruleID] {
			continue
		}
		want := &lobslawv1.PolicyRule{
			Id:        ruleID,
			CreatedBy: policy.RuleSourceSeed,
			Subject:   "*",
			Action:    "tool:exec",
			Resource:  td.Name,
			Effect:    effect,
			Priority:  priority,
		}
		// Rewritten when it differs, which on the boot that introduces
		// provenance means every existing seed gets stamped. Skipping
		// on presence would leave them unprovenanced forever, and a
		// rule nothing claims is one the reconcile below cannot judge.
		if cur, err := storedRule(n, ruleID); err == nil && sameRule(cur, want) {
			continue
		}
		result, err := n.policySvc.AddRuleLeaderOnly(ctx, want, revision, false)
		if err != nil {
			return fmt.Errorf("seed %q: %w", ruleID, err)
		}
		if n.policyConfigIsStale(result.ClusterRevision) {
			return nil
		}
		if !result.Written {
			continue
		}
		n.log.Debug("policy: seeded default builtin rule",
			"tool", td.Name, "rule_id", ruleID, "effect", effect)
		seeded = append(seeded, td.Name)
	}
	if len(seeded) > 0 {
		n.log.Info("policy: seeded default builtin rules", "count", len(seeded))
	}

	// Garbage-collect stale seed rules:
	//   1. Tools now in noSeedTools — both their allow and deny
	//      seeds get removed (operator config only).
	//   2. Tools previously in defaultDenyBuiltins but moved out —
	//      their deny seed must be removed or it keeps fighting the
	//      priority=1 allow seed at scan time. The lobslaw-builtin-deny-*
	//      prefix is the recognisable signature.
	//
	// DELETE via raft so the change replicates across the cluster.
	var stale bool
	gcRule := func(id string, removable func(*lobslawv1.PolicyRule) bool) {
		if stale || configIDs[id] {
			return
		}
		if _, err := n.store.Get(memory.BucketPolicyRules, id); errors.Is(err, types.ErrNotFound) {
			return
		}
		if err := n.deleteStalePolicyRule(ctx, id, removable, &stale); err != nil {
			n.log.Warn("policy: GC stale seed rule failed", "id", id, "err", err)
		}
	}
	for name := range noSeedTools {
		for _, prefix := range []string{"lobslaw-builtin-", "lobslaw-builtin-deny-"} {
			gcRule(prefix+name, isBuiltinSeed)
		}
	}
	for _, td := range seedTargets {
		if defaultDenyBuiltins[td.Name] {
			continue
		}
		gcRule("lobslaw-builtin-deny-"+td.Name, isBuiltinSeed)
	}

	n.reconcilePolicyRules(configIDs, seedIDs, gcRule)
	return nil
}

func isBuiltinSeed(rule *lobslawv1.PolicyRule) bool {
	return rule.CreatedBy == "" || rule.CreatedBy == policy.RuleSourceSeed
}

func (n *Node) deleteStalePolicyRule(ctx context.Context, id string, removable func(*lobslawv1.PolicyRule) bool, stale *bool) error {
	entry := &lobslawv1.LogEntry{
		Op:      lobslawv1.LogOp_LOG_OP_DELETE,
		Id:      id,
		Payload: &lobslawv1.LogEntry_PolicyRule{PolicyRule: &lobslawv1.PolicyRule{Id: id}},
	}
	data, err := proto.Marshal(entry)
	if err != nil {
		return err
	}
	var remove bool
	var source string
	result, err := n.raft.ApplyContextIf(ctx, data, nodeProposalTimeout, func() (bool, error) {
		cur, err := n.policySvc.GetRule(id)
		if errors.Is(err, types.ErrNotFound) {
			return false, nil
		}
		if err != nil || !removable(cur) {
			return false, err
		}
		cluster, err := n.policySvc.ConfigRulesRevision()
		if err != nil {
			return false, err
		}
		*stale = n.policyConfigIsStale(cluster)
		remove = !*stale
		source = cur.CreatedBy
		return remove, nil
	})
	if err != nil {
		return err
	}
	if err, ok := result.(error); ok && err != nil {
		return err
	}
	if !remove {
		return nil
	}
	switch source {
	case policy.RuleSourceConfig:
		n.log.Info("policy: removed rule deleted from config", "id", id)
	case "":
		n.log.Warn("policy: removed unstamped rule absent from config and builtin seeds", "id", id)
	default:
		n.log.Info("policy: removed stale seed rule", "id", id)
	}
	return nil
}

func (n *Node) checkPolicyConfigRevision(ctx context.Context) (bool, error) {
	var allowed bool
	_, err := n.raft.ApplyContextIf(ctx, nil, nodeProposalTimeout, func() (bool, error) {
		cluster, err := n.policySvc.ConfigRulesRevision()
		allowed = err == nil && !n.policyConfigIsStale(cluster)
		return false, err
	})
	return allowed, err
}

func (n *Node) policyConfigIsStale(cluster uint64) bool {
	local := uint64(n.cfg.Policy.RulesRevision)
	if local >= cluster {
		return false
	}
	n.log.Warn("config older than cluster; not seeding policy rules",
		"rules_revision", local, "cluster_revision", cluster)
	return true
}

// seedPolicyRulesFromConfig adds missing rules and refreshes config-owned rules.
// It returns the configured IDs for startup reconciliation, or nil if stale.
func (n *Node) seedPolicyRulesFromConfig(ctx context.Context) (map[string]bool, error) {
	configIDs := make(map[string]bool, len(n.cfg.Policy.Rules))
	var unstamped []string
	defer func() {
		if len(unstamped) > 0 {
			n.log.Warn("unstamped rule shares an id with config; set policy.adopt_unstamped to adopt", "ids", unstamped)
		}
	}()
	for _, r := range n.cfg.Policy.Rules {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if r.ID == "" {
			n.log.Warn("policy: skipping operator rule without id")
			continue
		}
		configIDs[r.ID] = true
		want := &lobslawv1.PolicyRule{
			Id:             r.ID,
			CreatedBy:      policy.RuleSourceConfig,
			ConfigRevision: uint64(n.cfg.Policy.RulesRevision),
			Subject:        r.Subject,
			Action:         r.Action,
			Resource:       r.Resource,
			Effect:         r.Effect,
			Priority:       r.Priority,
			Scope:          r.Scope,
		}
		result, err := n.policySvc.AddRuleLeaderOnly(ctx, want, want.ConfigRevision, n.cfg.Policy.AdoptUnstamped)
		if err != nil {
			return nil, fmt.Errorf("seed operator rule %q: %w", r.ID, err)
		}
		if n.policyConfigIsStale(result.ClusterRevision) {
			return nil, nil
		}
		if !result.Written {
			if result.Unstamped {
				unstamped = append(unstamped, r.ID)
			}
			continue
		}
		if result.Unstamped {
			n.log.Info("policy: adopted unstamped rule", "id", r.ID, "rules_revision", want.ConfigRevision)
		}
		n.log.Info("policy: seeded operator rule",
			"id", r.ID, "subject", r.Subject, "action", r.Action,
			"resource", r.Resource, "effect", r.Effect, "priority", r.Priority, "scope", r.Scope)
	}

	if len(configIDs) == 0 {
		if allowed, err := n.checkPolicyConfigRevision(ctx); err != nil || !allowed {
			return nil, err
		}
	}
	return configIDs, nil
}

// storedRule reads one rule back out of the store.
func storedRule(n *Node, id string) (*lobslawv1.PolicyRule, error) {
	raw, err := n.store.Get(memory.BucketPolicyRules, id)
	if err != nil {
		return nil, err
	}
	var r lobslawv1.PolicyRule
	if err := proto.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// sameRule reports whether the stored rule already says what config
// says, provenance included.
func sameRule(a, b *lobslawv1.PolicyRule) bool {
	return a.GetId() == b.GetId() &&
		a.GetCreatedBy() == b.GetCreatedBy() &&
		a.GetSubject() == b.GetSubject() &&
		a.GetAction() == b.GetAction() &&
		a.GetResource() == b.GetResource() &&
		a.GetEffect() == b.GetEffect() &&
		a.GetPriority() == b.GetPriority() &&
		a.GetScope() == b.GetScope()
}

// shouldRemoveRule reports whether a rule's reason for existing has
// gone.
//
// Kept separate from the walk so the decision can be tested without a
// store, a raft and a node behind it — the judgement is the part worth
// pinning, and it is the part that deletes things.
func shouldRemoveRule(r *lobslawv1.PolicyRule, configIDs, seedIDs map[string]bool) bool {
	switch {
	case r.CreatedBy != "" && r.CreatedBy != policy.RuleSourceConfig && r.CreatedBy != policy.RuleSourceSeed:
		// Includes approvals and other rules managed outside seeding.
		return false
	case configIDs[r.GetId()] || seedIDs[r.GetId()]:
		// Still justified by config or by a registered tool.
		return false
	default:
		return true
	}
}

// reconcilePolicyRules removes rules whose reason for existing has
// gone.
//
// Keep rules managed outside seeding and every ID still in config or
// in the registered builtin seeds.
func (n *Node) reconcilePolicyRules(configIDs, seedIDs map[string]bool, gcRule func(string, func(*lobslawv1.PolicyRule) bool)) {
	removable := func(rule *lobslawv1.PolicyRule) bool {
		return shouldRemoveRule(rule, configIDs, seedIDs)
	}
	var orphans []string
	_ = n.store.ForEach(memory.BucketPolicyRules, func(id string, raw []byte) error {
		var r lobslawv1.PolicyRule
		if err := proto.Unmarshal(raw, &r); err == nil && removable(&r) {
			orphans = append(orphans, id)
		}
		return nil
	})

	for _, id := range orphans {
		gcRule(id, removable)
	}
}

// seedUserPrefsFromConfig writes one BucketUserPrefs record per
// [[user]] entry in operator config, IF the bucket doesn't already
// hold a record with that id. Operator config is the source of
// truth on first boot; runtime edits via builtins win on subsequent
// boots. Leader-only — Put is a raft Apply.
func (n *Node) seedUserPrefsFromConfig(ctx context.Context) error {
	if n.cfg.RestoreMode {
		return nil
	}
	if n.userPrefsSvc == nil || n.raft == nil || !n.raft.IsLeader() {
		return nil
	}
	for _, u := range n.cfg.Users {
		if strings.TrimSpace(u.ID) == "" {
			n.log.Warn("user_prefs: skipping config entry with empty id")
			continue
		}
		// An existing record keeps its addresses, but a channel type
		// config declares and the record lacks is ADDED.
		//
		// Skipping the record wholesale meant a channel bound after
		// first boot never took effect. The comment above justified
		// that with "runtime edits via builtins win" — except no such
		// builtin exists, so operator config is the only source there
		// is, and it was being ignored on every boot after the first.
		//
		// The failure was silent and looked like something else
		// entirely: a reminder scheduled from Slack fired, found no
		// slack address in prefs, fell back to the originating
		// conversation id, and posted into channel_not_found. Adding
		// the binding to config and restarting changed nothing.
		if existing, err := n.userPrefsSvc.Get(ctx, u.ID); err == nil && existing != nil {
			added := mergeMissingChannels(existing, u.Channels)
			if len(added) == 0 {
				continue
			}
			if err := n.userPrefsSvc.Put(ctx, existing); err != nil {
				n.log.Warn("user_prefs: adding newly configured channels failed",
					"id", u.ID, "channels", added, "err", err)
				continue
			}
			n.log.Info("user_prefs: bound newly configured channels",
				"id", u.ID, "channels", added)
			continue
		}
		channels := make([]*lobslawv1.UserChannelAddress, 0, len(u.Channels))
		for _, c := range u.Channels {
			channels = append(channels, &lobslawv1.UserChannelAddress{
				Type:    c.Type,
				Address: c.Address,
			})
		}
		rec := &lobslawv1.UserPreferences{
			UserId:      u.ID,
			DisplayName: u.DisplayName,
			Timezone:    u.Timezone,
			Language:    u.Language,
			Channels:    channels,
		}
		if err := n.userPrefsSvc.Put(ctx, rec); err != nil {
			n.log.Warn("user_prefs: seed entry failed", "id", u.ID, "err", err)
			continue
		}
		n.log.Info("user_prefs: seeded from config", "id", u.ID,
			"timezone", u.Timezone, "channels", len(u.Channels))
	}
	return nil
}

// seedDreamTask installs a recurring memory:dream task in the
// scheduler if one isn't already present under the well-known
// "lobslaw-builtin-dream" ID. Default cadence: 02:00 daily. Operator
// turns it off via [memory.dream] enabled = false. Operators who
// want a different cadence override [memory.dream] schedule, or
// declare their own [[scheduler.tasks]] (different ID) for parallel
// passes. Idempotent — won't overwrite an existing entry, so a
// schedule change requires deleting the seeded task first (which
// the next boot will then re-seed at the new cadence).
func (n *Node) seedDreamTask(ctx context.Context) error {
	if n.raft == nil || n.store == nil || n.scheduler == nil || n.memorySvc == nil {
		return nil
	}
	if !n.raft.IsLeader() {
		return nil
	}
	// Operator opt-out. *bool default-nil → enabled.
	if n.cfg.MemoryDream.Enabled != nil && !*n.cfg.MemoryDream.Enabled {
		return nil
	}
	const dreamTaskID = "lobslaw-builtin-dream"
	if _, err := n.store.Get(memory.BucketScheduledTasks, dreamTaskID); err == nil {
		return nil
	}
	schedule := strings.TrimSpace(n.cfg.MemoryDream.Schedule)
	if schedule == "" {
		schedule = defaultDreamSchedule
	}
	task := &lobslawv1.ScheduledTaskRecord{
		Id:         dreamTaskID,
		Name:       "memory.dream (builtin)",
		Schedule:   schedule,
		HandlerRef: DreamHandlerRef,
		Enabled:    true,
		CreatedAt:  timestamppb.Now(),
	}
	entry := &lobslawv1.LogEntry{
		Op:      lobslawv1.LogOp_LOG_OP_PUT,
		Id:      dreamTaskID,
		Payload: &lobslawv1.LogEntry_ScheduledTask{ScheduledTask: task},
	}
	data, err := proto.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal dream task: %w", err)
	}
	if _, err := n.raft.ApplyLeaderOnly(data, nodeProposalTimeout); err != nil {
		return fmt.Errorf("apply dream task: %w", err)
	}
	n.log.Info("memory: seeded dream task", "id", dreamTaskID, "schedule", schedule)
	return nil
}

// mergeMissingChannels adds any channel type declared in config that
// the stored record does not already carry, and returns the types it
// added.
//
// Matched on TYPE, not on the pair: a record that already binds
// "telegram" keeps whatever address it holds, because that address may
// have been corrected at runtime and config is not entitled to
// overwrite it. A type that is absent entirely was never a decision
// anybody made — it is a binding the operator has just written down.
func mergeMissingChannels(rec *lobslawv1.UserPreferences, configured []config.UserChannelAddrConfig) []string {
	if rec == nil {
		return nil
	}
	// Types are compared and stored lowercased. notify's
	// findChannelAddress matches c.Type against the channel constants
	// exactly, and those are lowercase, so a config entry reading
	// type = "Slack" would bind an address that nothing can ever look
	// up — the same silent no-op this function exists to end, wearing a
	// different hat. Folding case also stops "Slack" being added
	// alongside an existing "slack" as a second, shadowed binding.
	have := make(map[string]struct{}, len(rec.Channels))
	for _, c := range rec.Channels {
		have[normaliseChannelType(c.GetType())] = struct{}{}
	}
	var added []string
	for _, c := range configured {
		t := normaliseChannelType(c.Type)
		if t == "" || strings.TrimSpace(c.Address) == "" {
			continue
		}
		if _, ok := have[t]; ok {
			continue
		}
		rec.Channels = append(rec.Channels, &lobslawv1.UserChannelAddress{
			Type:    t,
			Address: c.Address,
		})
		have[t] = struct{}{}
		added = append(added, t)
	}
	return added
}

func normaliseChannelType(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// seedEffect is a builtin's default by risk tier.
func seedEffect(td *types.ToolDef) string {
	// Shell approval modes classify each command; a tool-level gate would prompt twice.
	// GitHub builtin writes likewise have a repository/action gate; names on other paths do not borrow it.
	if td.RiskTier == types.RiskIrreversible && td.Name != "shell_command" && !(compute.GitHubWriteTool(td.Name) && td.Path == compute.BuiltinScheme+td.Name) {
		return "require_confirmation"
	}
	return "allow"
}
