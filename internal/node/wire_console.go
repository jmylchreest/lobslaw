package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/scheduler"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// A compute backend serves the browser channel over cluster mTLS even when its
// public HTTP channels are disabled. It neither binds a listener nor starts
// Telegram/Slack; the web node owns those transport and login concerns.
func (n *Node) wireConsoleBackend() error {
	if n.cfg.RestoreMode || n.gatewaySrv != nil || n.agent == nil || n.server == nil {
		return nil
	}
	if err := n.wirePrompts(); err != nil {
		return err
	}
	server := gateway.NewServer(gateway.RESTConfig{
		RequireAuth: true, Identity: n.identityResolver(), Logger: n.log,
		DefaultScope:  n.cfg.Gateway.UnknownUserScope,
		DefaultBudget: n.budgetSource(),
		QueueMode:     gateway.ParseQueueMode(n.cfg.Gateway.QueueMode),
		QueueDebounce: n.cfg.Gateway.QueueDebounce, Leaser: n.newSessionLeaser(),
		TypingInterval: n.cfg.Gateway.TypingInterval, HardTimeout: n.cfg.Gateway.HardTimeout,
		Prompts: n.promptRegistry, ConfirmationTTL: n.cfg.Gateway.ConfirmationTimeout,
		TaskApprovals: n.taskApprovalAPI(), TaskIdentity: n.identityResolver(), StartBotTask: n.botTaskStarter(),
		Config:     n.consoleConfigView(),
		TeamsReady: n.teamsActive,
		Bots:       n.teamBotsOrNil(), Groups: n.teamGroupsOrNil(), Inbox: n.teamInboxOrNil(),
		TeamRouter: n.teamRouterOrNil(), Tools: n.toolCatalogueOrNil(),
		Sessions: n.newSessionStore(), Compactor: n.newSessionCompactor(), Conversation: n.conversationConfig(),
		Transcripts: n.newSessionBrowser(), Routines: n.newRoutineLister(), Memory: n.newMemoryLister(),
		Reviews: n.reviewStoreOrNil(), ReviewSkills: n.reviewSkillsOrNil(),
		Plan:    planServiceOrNil(n.planSvc),
		Learned: n.learnedReviews(), Notices: n.notices,
	}, compute.Adapt(n.agent))
	lobslawv1.RegisterConsoleServiceServer(n.server, server)
	return nil
}

// Console wiring for the full web console's read-only views.
//
// Each adapter is a gateway-local interface satisfied here at the
// wiring layer, for the same reason sessionStoreAdapter is: the
// gateway must not import memory, the scheduler or compute to render a
// list. The node translates shapes; the gateway only speaks HTTP.

// consoleSessionBrowser exposes the read side of the session service
// to /v1/bots/{id}/sessions and /v1/sessions/{id}. Distinct from
// sessionBrowserAdapter, which serves the agent's session_search tools
// with a visibility predicate. The gateway authorizes the session metadata
// before calling this adapter's transcript reader.
type consoleSessionBrowser struct {
	inner *memory.SessionService
	store *memory.Store
}

func (a *consoleSessionBrowser) ListFiltered(ctx context.Context, channel, userID string) ([]*lobslawv1.SessionRecord, error) {
	records, err := a.inner.ListFiltered(ctx, channel, userID)
	if err != nil || a.store == nil {
		return records, err
	}
	tasks, err := memory.TaskSessionRecords(a.store, channel, userID)
	return append(records, tasks...), err
}

func (a *consoleSessionBrowser) LoadMessages(ctx context.Context, id string) ([]*lobslawv1.SessionMessage, error) {
	if a.store != nil && strings.HasPrefix(id, "bot:") && strings.Contains(id, ".task.") {
		return memory.TaskSessionMessages(a.store, id)
	}
	return a.inner.LoadMessages(ctx, id)
}

// newSessionBrowser returns a gateway.SessionBrowser backed by this
// node's transcript store, or nil when it hosts none.
func (n *Node) newSessionBrowser() gateway.SessionBrowser {
	if n.raft == nil || n.store == nil {
		return nil
	}
	return &consoleSessionBrowser{store: n.store, inner: memory.NewSessionService(n.raft, n.store, memory.SessionConfig{
		MaxMessages: n.cfg.Gateway.SessionMaxMessages,
	})}
}

// routineAdapter reads replicated tasks and changes enabled state through Raft.
type routineAdapter struct {
	store *memory.Store
	apply func(context.Context, []byte, time.Duration) (any, error)
}

func (a *routineAdapter) SetRoutineEnabled(ctx context.Context, owner, bot, id string, enabled bool) error {
	if a.apply == nil {
		return console.ErrUnavailable
	}
	for attempt := range 3 {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := a.store.Get(memory.BucketScheduledTasks, id)
		var rec lobslawv1.ScheduledTaskRecord
		if err != nil || proto.Unmarshal(raw, &rec) != nil || rec.Owner != "bot:"+bot || rec.HandlerRef != tools.ScheduleHandlerRef || rec.Params["requested_by"] != owner {
			return console.ErrForbidden
		}
		// Even a no-op must check the leader's revision: a follower may
		// still see the requested state after the leader changed it.
		// A resumed routine starts from now and does not replay paused ticks.
		if enabled && !rec.Enabled {
			parsed, err := scheduler.ParseAgentSchedule(rec.Schedule)
			if err != nil {
				return err
			}
			rec.NextRun = timestamppb.New(parsed.Next(time.Now()))
		}
		rec.Enabled = enabled
		entry := &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_CLAIM, Id: rec.Id, ExpectedRevision: &rec.Revision, ExpectedClaimer: rec.ClaimedBy, Payload: &lobslawv1.LogEntry_ScheduledTask{ScheduledTask: &rec}}
		data, err := proto.Marshal(entry)
		if err != nil {
			return err
		}
		resp, err := a.apply(ctx, data, 5*time.Second)
		if err == nil {
			err, _ = resp.(error)
		}
		if !errors.Is(err, memory.ErrClaimConflict) {
			return err
		}
		if attempt < 2 {
			if err := awaitReplica(ctx); err != nil {
				return err
			}
		}
	}
	return console.ErrConflict
}

// awaitReplica gives a follower time to apply the winning revision before rereading.
func awaitReplica(ctx context.Context) error {
	timer := time.NewTimer(50 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// zonedSchedule reports whether a schedule names a real time zone, so it never runs on the server's clock.
func zonedSchedule(schedule string) bool {
	head, _, _ := strings.Cut(schedule, " ")
	name, ok := strings.CutPrefix(head, "CRON_TZ=")
	if !ok {
		name, ok = strings.CutPrefix(head, "TZ=")
	}
	if !ok || name == "" || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

func (a *routineAdapter) EditRoutine(ctx context.Context, owner, bot, id string, in console.RoutineEdit, remove bool) error {
	if a.apply == nil {
		return console.ErrUnavailable
	}
	for attempt := range 3 {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := a.store.Get(memory.BucketScheduledTasks, id)
		if err != nil {
			return console.ErrForbidden
		}
		var rec lobslawv1.ScheduledTaskRecord
		if err := proto.Unmarshal(raw, &rec); err != nil {
			return console.ErrForbidden
		}
		if rec.Owner != "bot:"+bot || rec.HandlerRef != tools.ScheduleHandlerRef || (rec.Params["requested_by"] != "" && rec.Params["requested_by"] != owner) {
			return console.ErrForbidden
		}
		entry := &lobslawv1.LogEntry{Id: id, Op: lobslawv1.LogOp_LOG_OP_DELETE, Payload: &lobslawv1.LogEntry_ScheduledTask{ScheduledTask: &rec}}
		if !remove {
			if strings.TrimSpace(in.Name) == "" || len(in.Name) > routineNameLimit || strings.TrimSpace(in.Prompt) == "" || len(in.Prompt) > routinePromptLimit {
				return console.ErrInvalid
			}
			parsed, err := scheduler.ParseAgentSchedule(in.Schedule)
			if err != nil {
				return console.ErrInvalid
			}
			if rec.Schedule != in.Schedule {
				if !zonedSchedule(in.Schedule) {
					return console.ErrInvalid
				}
				rec.NextRun = timestamppb.New(parsed.Next(time.Now()))
			}
			if in.Bot != bot {
				moveRoutineChat(&rec)
			}
			rec.Name, rec.Schedule, rec.Owner = in.Name, in.Schedule, "bot:"+in.Bot
			if rec.Params == nil {
				rec.Params = map[string]string{}
			}
			rec.Params["prompt"] = in.Prompt
			entry.Op, entry.ExpectedRevision, entry.ExpectedClaimer = lobslawv1.LogOp_LOG_OP_CLAIM, &rec.Revision, rec.ClaimedBy
		}
		data, err := proto.Marshal(entry)
		if err != nil {
			return err
		}
		result, err := a.apply(ctx, data, routineApplyTimeout)
		if err == nil {
			err, _ = result.(error)
		}
		if !errors.Is(err, memory.ErrClaimConflict) {
			return err
		}
		if attempt < 2 {
			if err := awaitReplica(ctx); err != nil {
				return err
			}
		}
	}
	return console.ErrConflict
}

// moveRoutineChat drops the chat a routine was made in, as that turn lives in the old hob's conversation, and keeps its audience as it was.
func moveRoutineChat(rec *lobslawv1.ScheduledTaskRecord) {
	if rec.SharedConversation == nil {
		rec.SharedConversation = new(turn.RestoreSharedConversation(nil, rec.Params[turn.ChatScheduleTurnParam] != ""))
	}
	delete(rec.Params, turn.ChatScheduleTurnParam)
}

func (a *routineAdapter) TasksForOwner(owner string) ([]*lobslawv1.ScheduledTaskRecord, error) {
	byOwner, err := a.TasksForOwners([]string{owner})
	return byOwner[owner], err
}

func (a *routineAdapter) TasksForOwners(owners []string) (map[string][]*lobslawv1.ScheduledTaskRecord, error) {
	out := make(map[string][]*lobslawv1.ScheduledTaskRecord, len(owners))
	for _, owner := range owners {
		out[owner] = nil
	}
	if len(out) == 0 {
		return out, nil
	}
	err := a.store.ForEach(memory.BucketScheduledTasks, func(_ string, raw []byte) error {
		var rec lobslawv1.ScheduledTaskRecord
		if err := proto.Unmarshal(raw, &rec); err != nil {
			return nil
		}
		if _, ok := out[rec.GetOwner()]; !ok {
			return nil
		}
		out[rec.GetOwner()] = append(out[rec.GetOwner()], &rec)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, tasks := range out {
		sort.Slice(tasks, func(i, j int) bool { return tasks[i].GetId() < tasks[j].GetId() })
	}
	return out, nil
}

// newRoutineLister returns a gateway.RoutineAPI, or nil on a node with
// no replicated store to read.
func (n *Node) newRoutineLister() gateway.RoutineAPI {
	if n.store == nil {
		return nil
	}
	a := &routineAdapter{store: n.store}
	if n.raft != nil && n.scheduler != nil {
		a.apply = n.raft.ApplyOrForward
	}
	return a
}

// memoryAdapter answers "what does this principal remember" by
// scanning the episodic bucket. Same read-only reasoning as routines.
type memoryAdapter struct {
	store    *memory.Store
	raft     memory.RaftApplier
	embedder memory.Embedder
}

func (a *memoryAdapter) RecordsForOwner(ctx context.Context, owner string, limit int) ([]gateway.MemoryRecordView, int, error) {
	type row struct {
		view gateway.MemoryRecordView
		at   time.Time
	}
	var all []row
	err := a.store.ForEach(memory.BucketEpisodicRecords, func(_ string, raw []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var rec lobslawv1.EpisodicRecord
		if err := proto.Unmarshal(raw, &rec); err != nil {
			return nil
		}
		if rec.GetOwner() != owner || rec.GetRetention() == lobslawv1.Retention_RETENTION_SESSION {
			return nil
		}
		view := gateway.MemoryRecordView{
			ID:    rec.GetId(),
			Kind:  "episodic",
			Text:  rec.GetEvent(),
			Tags:  rec.GetTags(),
			Scope: types.RetentionString(rec.GetRetention()),
		}
		var at time.Time
		if ts := rec.GetTimestamp(); ts != nil {
			at = ts.AsTime()
			view.CreatedAt = at.UTC().Format(time.RFC3339)
		}
		all = append(all, row{view: view, at: at})
		return nil
	})
	if err != nil {
		return nil, 0, a.memoryFailure(err)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	total := len(all)
	out := make([]gateway.MemoryRecordView, 0, len(all))
	for _, r := range all {
		out = append(out, r.view)
		if limit > 0 && len(out) == limit {
			break
		}
	}
	return out, total, nil
}

// newMemoryLister returns a gateway.MemoryAPI, or nil on a node with
// no replicated store.
func (n *Node) newMemoryLister() gateway.MemoryAPI {
	if n.store == nil {
		return nil
	}
	a := &memoryAdapter{store: n.store, embedder: n.embedder}
	if n.raft != nil {
		a.raft = n.raft
	}
	return a
}

// ChangeMemory removes derived recall copies as well as the saved fact being changed.
func (a *memoryAdapter) ChangeMemory(ctx context.Context, owner, id string, text *string) error {
	raw, err := a.store.Get(memory.BucketEpisodicRecords, id)
	if errors.Is(err, types.ErrNotFound) {
		return types.ErrNotFound
	}
	if err != nil {
		return a.memoryFailure(err)
	}
	var rec lobslawv1.EpisodicRecord
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return a.memoryFailure(err)
	}
	// Someone else's record answers as missing, so an ID's existence is not disclosed.
	if owner == "" || rec.Owner != owner || rec.Retention == lobslawv1.Retention_RETENTION_SESSION {
		return types.ErrNotFound
	}
	if a.raft == nil {
		return console.ErrUnavailable
	}
	plan, err := memory.PlanForgetFor(a.store, memory.ForgetQuery{IDs: []string{id}}, memory.Everyone())
	if err != nil {
		return a.memoryFailure(err)
	}
	replacementID := ""
	if text != nil {
		// The same edit always writes the same replacement, so a retry after a failed delete adds no copy.
		rec.Id = memoryReplacementID(rec.Timestamp, id, strings.TrimSpace(*text))
		rec.Event = strings.TrimSpace(*text)
		rec.Context = ""
		rec.SourceIds = nil
		rec.Timestamp = nil
		if _, err := memory.Remember(ctx, a.raft, a.embedder, 0, &rec); err != nil {
			return a.memoryFailure(err)
		}
		replacementID = rec.Id
	}
	removed := slices.Concat(plan.Matched, plan.Swept)
	for _, target := range removed {
		for _, entry := range []*lobslawv1.LogEntry{
			{Op: lobslawv1.LogOp_LOG_OP_DELETE, Id: target, Payload: &lobslawv1.LogEntry_VectorRecord{VectorRecord: &lobslawv1.VectorRecord{Id: target}}},
			{Op: lobslawv1.LogOp_LOG_OP_DELETE, Id: target, Payload: &lobslawv1.LogEntry_EpisodicRecord{EpisodicRecord: &lobslawv1.EpisodicRecord{Id: target}}},
		} {
			raw, err := proto.Marshal(entry)
			if err != nil {
				return a.memoryFailure(err)
			}
			result, err := a.raft.ApplyOrForward(ctx, raw, memory.DefaultRememberTimeout)
			if err != nil {
				return a.memoryFailure(err)
			}
			if err, ok := result.(error); ok && err != nil {
				return a.memoryFailure(err)
			}
		}
	}
	// Forwarded writes commit on the leader before this node's memory list sees them.
	if err := a.waitForMemoryChange(ctx, replacementID, removed); err != nil {
		return a.memoryFailure(err)
	}
	return nil
}

func memoryReplacementID(when *timestamppb.Timestamp, id, text string) string {
	sum := sha256.Sum256([]byte(id + "\x00" + text))
	at := time.Now()
	if when != nil {
		at = when.AsTime()
	}
	out, err := ulid.New(ulid.Timestamp(at), bytes.NewReader(sum[:]))
	if err != nil {
		return ids.New()
	}
	return out.String()
}

func (a *memoryAdapter) waitForMemoryChange(ctx context.Context, replacementID string, removed []string) error {
	ctx, cancel := context.WithTimeout(ctx, memoryChangeWaitTimeout)
	defer cancel()
	ticker := time.NewTicker(memoryChangePollInterval)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ready := true
		if replacementID != "" {
			if _, err := a.store.Get(memory.BucketEpisodicRecords, replacementID); errors.Is(err, types.ErrNotFound) {
				ready = false
			} else if err != nil {
				return err
			}
		}
		for _, id := range removed {
			if err := ctx.Err(); err != nil {
				return err
			}
			for _, bucket := range []string{memory.BucketEpisodicRecords, memory.BucketVectorRecords} {
				if _, err := a.store.Get(bucket, id); err == nil {
					ready = false
				} else if !errors.Is(err, types.ErrNotFound) {
					return err
				}
			}
		}
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (*memoryAdapter) memoryFailure(err error) error {
	slog.Error("console memory change failed", "error", err)
	return console.ErrUnavailable
}

// consoleConfigView assembles the allowlisted view /v1/config serves.
//
// Field by field, deliberately: a denylist over the marshalled config
// leaks whatever nobody remembered to redact, and endpoints,
// credentials and secret references are exactly the things nobody is
// thinking about when they add a field.
func (n *Node) consoleConfigView() *gateway.ConfigView {
	functions := make([]string, 0, len(n.cfg.Functions))
	for _, f := range n.cfg.Functions {
		functions = append(functions, string(f))
	}

	roles := providerRolesByLabel(n.cfg.Compute.Roles)
	providers := make([]gateway.ConfigProviderRow, 0, len(n.cfg.Compute.Providers))
	for _, p := range n.cfg.Compute.Providers {
		providers = append(providers, gateway.ConfigProviderRow{
			Label:     p.Label,
			TrustTier: p.TrustTier.String(),
			Roles:     roles[p.Label],
		})
	}

	chains := make([]string, 0, len(n.cfg.Compute.Chains))
	for _, c := range n.cfg.Compute.Chains {
		chains = append(chains, c.Label)
	}

	channels := make([]gateway.ConfigChannelRow, 0, len(n.cfg.Gateway.Channels))
	for _, ch := range n.cfg.Gateway.Channels {
		channels = append(channels, gateway.ConfigChannelRow{Type: ch.Type, Enabled: true})
	}

	memoryOn := slices.Contains(n.cfg.Functions, types.FunctionMemory)
	teamsOn := slices.Contains(n.cfg.Functions, types.FunctionComputeTeams)

	return &gateway.ConfigView{
		NodeID:    n.cfg.NodeID,
		Version:   n.cfg.Version,
		Functions: functions,
		Gateway: gateway.ConfigGatewayView{
			Enabled:         n.cfg.Gateway.Enabled,
			HTTPPort:        n.cfg.Gateway.HTTPPort,
			RequireAuth:     n.cfg.Auth.RequireAuth,
			UIEnabled:       slices.Contains(n.cfg.Functions, types.FunctionUIWeb),
			DefaultTimezone: n.cfg.Gateway.DefaultTimezone,
			QueueMode:       n.cfg.Gateway.QueueMode,
		},
		Compute: gateway.ConfigComputeView{
			Providers:        providers,
			Chains:           chains,
			MaxToolCalls:     n.cfg.Compute.Limits.MaxToolCallsPerTurn,
			SelfLearningMode: n.cfg.SelfLearningMode,
		},
		Memory: gateway.ConfigMemoryView{
			Enabled:        memoryOn,
			DreamSchedule:  n.cfg.MemoryDream.Schedule,
			EmbeddingModel: n.cfg.Compute.Embeddings.Model,
		},
		Bots: gateway.ConfigBotsView{
			MaxPending:   memory.DefaultInboxMaxPending,
			DrainEnabled: teamsOn,
		},
		Channels: channels,
		Snapshot: n.snapshotConfigView(),
		SnapshotLive: func() (bool, *gateway.ConfigSnapshotRun) {
			e := n.snapshotExp.Load()
			if e == nil {
				return false, nil
			}
			return n.leaderGate != nil && n.leaderGate.Owned(snapshotExporterName), e.last.Load()
		},
	}
}

// providerRolesByLabel inverts [compute.roles] so each provider row can
// list the roles it serves. Labels only — never the endpoints.
func providerRolesByLabel(r config.RolesConfig) map[string][]string {
	out := map[string][]string{}
	add := func(role, label string) {
		if label == "" {
			return
		}
		out[label] = append(out[label], role)
	}
	add("main", r.Main.Provider)
	add("preflight", r.Preflight.Provider)
	add("summariser", r.Summariser.Provider)
	add("review", r.Review.Provider)
	add("command_risk", r.CommandRisk.Provider)
	for label := range out {
		sort.Strings(out[label])
	}
	return out
}
