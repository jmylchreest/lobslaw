package node

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func bootHearthProgressNode(t *testing.T, provider compute.LLMProvider) *Node {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{NodeID: "hearth-progress", Functions: []types.NodeFunction{types.FunctionMemory, types.FunctionStorage}, ListenAddr: "127.0.0.1:0", DataDir: filepath.Join(dir, "data"), Bootstrap: true, SnapshotTarget: "storage:test", Creds: soulTestCreds(t, dir, "hearth-progress"), MemoryKey: key, Users: []config.UserConfig{{ID: "alice"}}}
	var calls, forbidden int
	n, _ := bootTeamTaskNode(t, cfg, provider, &calls, &forbidden, func(n *Node, _ *compute.AgentConfig) {
		n.cfg.Functions = append(n.cfg.Functions, types.FunctionComputeTeams)
	})
	for _, bot := range []*pb.BotRecord{
		{Id: "fern", DisplayName: "Fern", Owner: "user:alice", Enabled: true, GroupId: "workshop"},
		{Id: "pip", DisplayName: "Pip", Owner: "user:alice", Enabled: true, GroupId: "workshop"},
		{Id: "foreign", DisplayName: "Foreign", Owner: "user:bob", Enabled: true, GroupId: "elsewhere"},
	} {
		if _, err := n.botSvc.Put(t.Context(), bot, 0); err != nil {
			t.Fatal(err)
		}
	}
	n.hearth, err = n.openHearth(n.taskApprovalAPI())
	if err != nil {
		t.Fatal(err)
	}
	if err := n.registerHearthDelivery(n.hearth); err != nil {
		t.Fatal(err)
	}
	return n
}

func hearthProgress(t *testing.T, n *Node) []hearth.Progress {
	t.Helper()
	w := httptest.NewRecorder()
	n.hearth.Serve(w, httptest.NewRequest("GET", "/v1/hearth", nil), "user:alice")
	var snap hearth.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	return snap.Progress
}

func TestHobProgressToolChecksTheCaller(t *testing.T) {
	n := bootHearthProgressNode(t, compute.NewMockProvider())
	tool, ok := n.builtinsRegistry.Get(hearthProgressTool)
	if !ok {
		t.Fatal("post_hob_progress is not registered")
	}
	if def, ok := n.toolRegistry.Get(hearthProgressTool); !ok || def.RiskTier != types.RiskReversible {
		t.Fatalf("tool definition: %+v", def)
	}
	private := func() turn.Identity {
		return turn.Identity{BotID: "fern", Principal: identity.Bot("fern"), BotOwner: identity.User("alice"), UserID: "alice", OriginalClaims: &types.Claims{UserID: "alice"}, TurnID: "chat-turn", Channel: "bot", ChannelID: "fern"}
	}
	// live stands in for the durable task store: the task still holds authority.
	live := func(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error) {
		return &pb.CheckGrantTaskApprovalResponse{}, nil
	}
	inTaskChecked := func(ctx context.Context, owner, actor string, check func(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error)) context.Context {
		return compute.WithTaskExecution(ctx, turn.TaskScope{ID: "task-1", Owner: owner, Actor: actor, ClaimToken: "claim"}, check)
	}
	inTask := func(ctx context.Context, owner, actor string) context.Context {
		return inTaskChecked(ctx, owner, actor, live)
	}
	step := map[string]string{"step": "Reading your calendar"}
	for _, tc := range []struct {
		name string
		id   func() turn.Identity // nil means no identity
		task func(context.Context) context.Context
		args map[string]string
		want string
	}{
		{name: "no identity", args: step, want: "named hob acting for its owner"},
		{name: "not a hob", id: func() turn.Identity { id := private(); id.BotID = ""; return id }, args: step, want: "named hob acting for its owner"},
		{name: "shared conversation", id: func() turn.Identity { id := private(); id.Shared = true; return id }, args: step, want: "named hob acting for its owner"},
		{name: "no owner", id: func() turn.Identity { id := private(); id.BotOwner = ""; return id }, args: step, want: "named hob acting for its owner"},
		{name: "no original claims", id: func() turn.Identity { id := private(); id.OriginalClaims = nil; return id }, args: step, want: "named hob acting for its owner"},
		{name: "claims from another account", id: func() turn.Identity { id := private(); id.OriginalClaims = &types.Claims{UserID: "bob"}; return id }, args: step, want: "named hob acting for its owner"},
		{name: "another owner's hob", id: func() turn.Identity {
			id := private()
			id.BotID, id.Principal, id.ChannelID = "foreign", identity.Bot("foreign"), "foreign"
			return id
		}, args: step, want: "progress owner mismatch"},
		{name: "task claimed by another hob", id: private, task: func(ctx context.Context) context.Context { return inTask(ctx, "user:alice", "bot:pip") }, args: step, want: "belongs to another hob"},
		{name: "task for another owner", id: private, task: func(ctx context.Context) context.Context { return inTask(ctx, "user:bob", "bot:fern") }, args: step, want: "belongs to another hob"},
		{name: "task no longer live", id: private, task: func(ctx context.Context) context.Context {
			return inTaskChecked(ctx, "user:alice", "bot:fern", func(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error) {
				return nil, errors.New("task approval was cancelled")
			})
		}, args: step, want: "task approval was cancelled"},
		{name: "task without durable authority", id: private, task: func(ctx context.Context) context.Context { return inTaskChecked(ctx, "user:alice", "bot:fern", nil) }, args: step, want: "no durable authority"},
		{name: "no task and no private turn", id: func() turn.Identity { id := private(); id.Channel, id.ChannelID = "", ""; return id }, args: step, want: "only for a task or your private conversation"},
		{name: "another hob's conversation", id: func() turn.Identity { id := private(); id.ChannelID = "pip"; return id }, args: step, want: "only for a task or your private conversation"},
		{name: "unknown argument", id: private, args: map[string]string{"step": "Reading", "job": "job-1"}, want: "unknown argument"},
		{name: "fractional percent", id: private, args: map[string]string{"step": "Reading", "percent": "60.5"}, want: "whole number from 0 to 100"},
		{name: "percent over 100", id: private, args: map[string]string{"step": "Reading", "percent": "101"}, want: "whole number from 0 to 100"},
		{name: "step over the cap", id: private, args: map[string]string{"step": strings.Repeat("a", hearth.ProgressStepMaxRunes+1)}, want: "one line of up to 120 characters"},
		{name: "missing step", id: private, args: map[string]string{"percent": "10"}, want: "one line of up to 120 characters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.id != nil {
				ctx = turn.WithIdentity(ctx, tc.id())
			}
			if tc.task != nil {
				ctx = tc.task(ctx)
			}
			out, code, err := tool(ctx, tc.args)
			if err == nil || code != 2 || out != nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %q, %d, %v; want exit 2 and %q", out, code, err, tc.want)
			}
		})
	}
	if got := hearthProgress(t, n); len(got) != 0 {
		t.Fatalf("rejected calls left progress: %+v", got)
	}

	ctx := turn.WithIdentity(t.Context(), private())
	out, code, err := tool(ctx, map[string]string{"step": "Reading your calendar", "percent": "60"})
	if err != nil || code != 0 || string(out) != `{"recorded":true}` {
		t.Fatalf("private turn: %s, %d, %v", out, code, err)
	}
	if _, _, err := tool(inTask(ctx, "user:alice", "bot:fern"), map[string]string{"step": "Comparing three pricing pages"}); err != nil {
		t.Fatal(err)
	}
	got := hearthProgress(t, n)
	if len(got) != 2 {
		t.Fatalf("want a task entry and a turn entry: %+v", got)
	}
	for _, p := range got {
		switch {
		case p.Task == "task-1" && p.Turn == "" && p.Step == "Comparing three pricing pages":
		case p.Turn == "chat-turn" && p.Task == "" && p.Percent != nil && *p.Percent == 60:
		default:
			t.Fatalf("unexpected entry: %+v", p)
		}
		if p.Bot != "fern" || p.Team != "workshop" {
			t.Fatalf("entry not attributed to the calling hob: %+v", p)
		}
	}
}

// Pins the progress key per turn kind (chat by turn, /task by task) and how a JSON number arrives.
func TestHobProgressKeyForChatAndTaskTurns(t *testing.T) {
	progressCall := func(id, args string) compute.MockResponse {
		return compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: id, Name: hearthProgressTool, Arguments: args}}}
	}
	provider := compute.NewMockProvider(
		progressCall("chat", `{"step":"Reading your calendar","percent":60}`),
		compute.MockResponse{Content: "Here is your week."},
		progressCall("task", `{"step":"Comparing three pricing pages","percent":40}`),
		compute.MockResponse{Content: "Done."},
	)
	n := bootHearthProgressNode(t, provider)
	ctx := t.Context()
	claims := &types.Claims{UserID: "alice"}
	// The same request the console builds for a private hob chat turn.
	chat := turn.Request{Message: "What is on this week?", Claims: claims, Principal: identity.Bot("fern"), BotID: "fern", TurnID: "chat-turn", Channel: "bot", ChannelID: "fern"}
	if _, err := compute.Adapt(n.agent).Run(ctx, chat); err != nil {
		t.Fatal(err)
	}
	got := hearthProgress(t, n)
	if len(got) != 1 || got[0].Turn != "chat-turn" || got[0].Task != "" || got[0].Percent == nil || *got[0].Percent != 60 || got[0].Bot != "fern" {
		t.Fatalf("private chat turn progress: %+v", got)
	}
	task, err := n.startBotChatTask(ctx, turn.Request{Message: "Compare pricing", Claims: claims, BotID: "fern", TurnID: "task-turn", Channel: "bot", ChannelID: "fern"})
	if err != nil {
		t.Fatal(err)
	}
	got = hearthProgress(t, n)
	if len(got) != 2 || got[0].Task != task.Id || got[0].Turn != "" || got[0].Percent == nil || *got[0].Percent != 40 {
		t.Fatalf("task leg progress: %+v", got)
	}
}

// Progress is reversible but not read-only, so in promptguard-flagged work each call still needs approval.
func TestHobProgressNeedsApprovalInFlaggedWork(t *testing.T) {
	n := bootHearthProgressNode(t, compute.NewMockProvider())
	executor := compute.NewExecutor(n.toolRegistry, n.policyEngine, nil, compute.ExecutorConfig{}, n.log)
	executor.SetBuiltins(n.builtinsRegistry)
	claims := &types.Claims{UserID: "alice"}
	ctx := turn.WithIdentity(t.Context(), turn.Identity{BotID: "fern", Principal: identity.Bot("fern"), BotOwner: identity.User("alice"), UserID: "alice", OriginalClaims: claims, TurnID: "chat-turn", Channel: "bot", ChannelID: "fern"})
	call := compute.InvokeRequest{ToolName: hearthProgressTool, Params: map[string]string{"step": "Reading your calendar"}, Claims: claims, TurnID: "chat-turn"}
	if _, err := executor.Invoke(turn.WithRestrictions(ctx, &pb.WorkRestrictions{Flagged: true}), call); !errors.Is(err, compute.ErrRequireConfirm) {
		t.Fatalf("flagged work: got %v, want a confirmation request", err)
	}
	if got := hearthProgress(t, n); len(got) != 0 {
		t.Fatalf("unapproved flagged call recorded progress: %+v", got)
	}
	if _, err := executor.Invoke(ctx, call); err != nil {
		t.Fatalf("unflagged call: %v", err)
	}
	if got := hearthProgress(t, n); len(got) != 1 {
		t.Fatalf("unflagged call did not record progress: %+v", got)
	}
}
