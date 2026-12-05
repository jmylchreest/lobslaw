package node

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func audienceRead() compute.MockResponse {
	return compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "github", Name: "github_pull_requests", Arguments: `{"owner":"acme","repo":"repo"}`}}}
}

func assertAudienceReceipt(t *testing.T, calls []*pb.TurnToolInvocation, shared bool) {
	t.Helper()
	for _, call := range calls {
		if call.ToolName != "github_pull_requests" {
			continue
		}
		if shared {
			if call.ExitCode == 0 || !strings.Contains(call.Output, "private conversation required") {
				t.Fatalf("shared connector escaped: %v", call)
			}
		} else if call.ExitCode != 0 || !strings.Contains(call.Output, "Owner's PR") {
			t.Fatalf("private connector refused: %v", call)
		}
		return
	}
	t.Fatal("connector was not invoked")
}

func TestWorkAudienceHandoffs(t *testing.T) {
	for _, path := range []string{"ask_bot", "tell_bot", "inbox_post", "task_create", "bot_chat", "schedule_bot", "schedule_user", "schedule_update", "schedule_checkpoint", "legacy_inbox", "legacy_routine", "legacy_private_inbox", "conflicting_inbox", "resume_approval", "resume_budget", "legacy_task_private", "legacy_task_unknown"} {
		for _, shared := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/shared=%v", path, shared), func(t *testing.T) {
				n, requests, resuming := newAudienceHandoffNode(t, path)
				claims := &types.Claims{UserID: "alice"}
				caller := turn.Identity{Principal: identity.Bot("chief"), BotID: "chief", BotOwner: identity.User("alice"), UserID: "alice", OriginalClaims: claims, Shared: shared, Channel: "bot", ChannelID: "chief"}
				ctx := turn.WithIdentity(t.Context(), caller)
				recipient := "worker"
				wantShared := shared
				switch path {
				case "resume_approval", "resume_budget", "legacy_task_private", "legacy_task_unknown":
					wantShared = exerciseAudienceTaskResume(ctx, t, n, recipient, path, shared)
				case "ask_bot", "tell_bot", "inbox_post":
					invokeAudienceBuiltin(ctx, t, n, path, map[string]string{"bot_id": "worker", "question": "Read PRs", "body": "Read PRs"})
				case "task_create":
					recipient = "chief"
					invokeAudienceBuiltin(ctx, t, n, path, map[string]string{"body": "Read PRs"})
				case "bot_chat":
					recipient = "chief"
					if _, err := n.startBotChatTask(t.Context(), turn.Request{BotID: recipient, Message: "Read PRs", Claims: claims, SharedConversation: shared, Channel: "bot", ChannelID: recipient}); err != nil {
						t.Fatal(err)
					}
				case "legacy_inbox", "legacy_private_inbox", "conflicting_inbox":
					item := &pb.BotInboxItem{Recipient: recipient, RequestedBy: "user:alice", TaskClaims: turn.ClaimsToProto(claims), Body: "Read PRs", Kind: pb.InboxKind_INBOX_KIND_TASK}
					wantShared = true
					if path == "legacy_private_inbox" {
						item.PrivateReviewOrigin = true
						wantShared = false
					}
					if path == "conflicting_inbox" {
						item.PrivateReviewOrigin = true
						item.SharedConversation = new(shared)
						wantShared = shared
					}
					if _, err := n.inboxSvc.Post(t.Context(), item); err != nil {
						t.Fatal(err)
					}
				default:
					var direct bool
					recipient, wantShared, direct = exerciseAudienceSchedule(ctx, t, n, path, shared)
					if direct {
						if (requests.Load() == 0) != wantShared {
							t.Fatalf("routine shared=%v: GitHub received %d requests", wantShared, requests.Load())
						}
						return
					}
				}
				if path != "ask_bot" && path != "bot_chat" && !resuming {
					if err := n.drainOneInboxItem(t.Context(), recipient); err != nil {
						t.Fatal(err)
					}
				}
				items, err := n.inboxSvc.List(t.Context(), recipient, memory.InboxFilter{})
				if err != nil || len(items) == 0 {
					t.Fatalf("inbox: %v %v", items, err)
				}
				task, err := n.taskApprovalAPI().GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: items[0].TaskId, Owner: "user:alice"})
				if err != nil {
					t.Fatal(err)
				}
				assertAudienceReceipt(t, task.Record.Receipts, wantShared)
				if (requests.Load() == 0) != wantShared {
					t.Fatalf("shared=%v: GitHub received %d requests", wantShared, requests.Load())
				}
			})
		}
	}
}

func TestWorkAudienceContinuations(t *testing.T) {
	for _, codec := range []string{"turn", "compute"} {
		for _, pause := range []string{"approval", "budget"} {
			for _, audience := range []string{"shared", "private", "legacy"} {
				t.Run(codec+"/"+pause+"/"+audience, func(t *testing.T) {
					n, executor, requests := newHobGitHubFixture(t)
					n.policyEngine.SetDefaults([]types.PolicyRule{{ID: "read", Subject: "*", Action: "tool:exec", Resource: "*", Effect: types.EffectAllow}, {ID: "pause", Subject: "*", Action: compute.MemoryWriteAction, Resource: "*", Effect: types.EffectRequireConfirmation, Priority: 100}})
					if err := n.toolRegistry.Register(&types.ToolDef{Name: "echo", Path: compute.BuiltinScheme + "echo", RiskTier: types.RiskReversible}); err != nil {
						t.Fatal(err)
					}
					if err := n.builtinsRegistry.Register("echo", func(context.Context, map[string]string) ([]byte, int, error) { return []byte("ok"), 0, nil }); err != nil {
						t.Fatal(err)
					}
					if pause == "approval" {
						executor.RequireApproval("echo", "effect", compute.MemoryWriteSummary)
					}
					first := compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "pause", Name: "echo", Arguments: `{}`}}}
					provider := compute.NewMockProvider(first, audienceRead(), compute.MockResponse{Content: "done"})
					a, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor})
					if err != nil {
						t.Fatal(err)
					}
					budget, err := compute.NewTurnBudget(compute.BudgetCaps{MaxToolCalls: 1})
					if err != nil {
						t.Fatal(err)
					}
					if pause == "budget" {
						budget.RecordToolCall()
					}
					req := compute.ProcessMessageRequest{Message: "Read PRs", TurnID: "audience-turn", Claims: &types.Claims{UserID: "alice"}, Budget: budget, SharedConversation: audience == "shared"}
					resp, err := a.RunToolCallLoop(t.Context(), req)
					if err != nil || !resp.NeedsConfirmation {
						t.Fatalf("did not pause: %+v %v", resp, err)
					}
					var wire *pb.Continuation
					if codec == "compute" {
						wire = compute.EncodeContinuation(&compute.TaskContinuation{Request: req, Messages: resp.Messages})
					} else {
						wire = turn.EncodeContinuation(&turn.Continuation{Request: turn.Request{Message: req.Message, Claims: req.Claims, SharedConversation: req.SharedConversation, Spent: resp.BudgetState}, Messages: resp.Messages})
					}
					if audience == "legacy" {
						wire.SharedConversation = nil
					}
					raw, err := proto.Marshal(wire)
					if err != nil {
						t.Fatal(err)
					}
					wire = new(pb.Continuation)
					if err := proto.Unmarshal(raw, wire); err != nil {
						t.Fatal(err)
					}
					ctx := compute.WithTurnApproval(t.Context(), resp.ConfirmationAction, resp.ConfirmationResource)
					var receipts []*pb.TurnToolInvocation
					if codec == "compute" {
						restored, err := compute.DecodeContinuation(wire, compute.BudgetCaps{})
						if err != nil {
							t.Fatal(err)
						}
						restored.Request.TurnID = req.TurnID
						resumed, err := a.ResumeFromConfirmation(ctx, restored.Request, restored.Messages)
						if err != nil {
							t.Fatal(err)
						}
						for _, call := range resumed.ToolCalls {
							receipts = append(receipts, &pb.TurnToolInvocation{ToolName: call.ToolName, Output: call.Output, ExitCode: int32(call.ExitCode)})
						}
					} else {
						restored, err := turn.DecodeContinuation(wire, turn.BudgetCaps{})
						if err != nil {
							t.Fatal(err)
						}
						restored.Request.TurnID = req.TurnID
						resumed, err := a.Resume(ctx, restored.Request, restored.Messages)
						if err != nil {
							t.Fatal(err)
						}
						for _, call := range resumed.ToolCalls {
							receipts = append(receipts, &pb.TurnToolInvocation{ToolName: call.ToolName, Output: call.Output, ExitCode: int32(call.ExitCode)})
						}
					}
					shared := audience != "private"
					assertAudienceReceipt(t, receipts, shared)
					if (requests.Load() == 0) != shared {
						t.Fatalf("shared=%v: GitHub received %d requests", shared, requests.Load())
					}
				})
			}
		}
	}
}

func TestWorkAudienceAskRequest(t *testing.T) {
	for _, shared := range []bool{true, false} {
		t.Run(fmt.Sprint(shared), func(t *testing.T) {
			n, executor, requests := newHobGitHubFixture(t)
			record := &pb.BotRecord{Id: "coordinator", Owner: "user:alice", Enabled: true, MayMessage: []string{"alice-reviewer"}}
			raw, err := proto.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := n.store.Put(memory.BucketBots, record.Id, raw); err != nil {
				t.Fatal(err)
			}
			a, err := compute.NewAgent(compute.AgentConfig{Provider: compute.NewMockProvider(audienceRead(), compute.MockResponse{Content: "done"}), Registry: n.toolRegistry, Executor: executor})
			if err != nil {
				t.Fatal(err)
			}
			builtins := tools.NewBuiltins()
			if err := tools.RegisterBotBuiltins(builtins, tools.BotConfig{Registry: n.botSvc, Resolver: botResolverOrNil(n.botSvc), Runner: a}); err != nil {
				t.Fatal(err)
			}
			ctx := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.Bot(record.Id), BotID: record.Id, BotOwner: identity.User("alice"), UserID: "alice", Shared: shared})
			ask, _ := builtins.Get("ask_bot")
			if out, code, err := ask(ctx, map[string]string{"bot_id": "alice-reviewer", "question": "Read PRs"}); err != nil || code != 0 {
				t.Fatalf("ask_bot: %s %d %v", out, code, err)
			}
			if (requests.Load() == 0) != shared {
				t.Fatalf("child shared=%v: GitHub received %d requests", shared, requests.Load())
			}
		})
	}
}

func newAudienceHandoffNode(t *testing.T, path string) (*Node, *atomic.Int32, bool) {
	t.Helper()
	source, executor, requests := newHobGitHubFixture(t)
	responses := []compute.MockResponse{audienceRead(), {Content: "done"}}
	resuming := strings.HasPrefix(path, "resume_") || strings.HasPrefix(path, "legacy_task_")
	if resuming {
		responses = append([]compute.MockResponse{{ToolCalls: []compute.ToolCall{{ID: "pause", Name: "echo", Arguments: `{}`}}}}, responses...)
	}
	provider := compute.NewMockProvider(responses...)
	n := source
	n.cfg = Config{NodeID: "audience", Users: []config.UserConfig{{ID: "alice"}}}
	n.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	_, transport := raft.NewInmemTransport("audience")
	var err error
	n.raft, err = memory.NewRaft(memory.RaftConfig{NodeID: "audience", LocalAddr: "audience", DataDir: t.TempDir(), Bootstrap: true, Transport: transport, Logger: n.log}, memory.NewFSM(n.store))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := n.raft.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if err := n.raft.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	n.botSvc = memory.NewBotService(n.raft, n.store)
	n.inboxSvc = memory.NewInboxService(n.raft, n.store, 0)
	backend, err := memory.NewTaskApprovalStore(n.raft, n.store)
	if err != nil {
		t.Fatal(err)
	}
	n.taskApprovals = &taskApprovalServer{n: n, store: backend}
	n.policyEngine.SetDefaults([]types.PolicyRule{{ID: "allow", Subject: "*", Action: "tool:exec", Resource: "*", Effect: types.EffectAllow}})
	if resuming {
		if err := n.toolRegistry.Register(&types.ToolDef{Name: "echo", Path: compute.BuiltinScheme + "echo", RiskTier: types.RiskReversible}); err != nil {
			t.Fatal(err)
		}
		if err := n.builtinsRegistry.Register("echo", func(context.Context, map[string]string) ([]byte, int, error) { return []byte("ok"), 0, nil }); err != nil {
			t.Fatal(err)
		}
		if path != "resume_budget" {
			executor.RequireApproval("echo", "effect", compute.MemoryWriteSummary)
			n.policyEngine.SetDefaults([]types.PolicyRule{compute.MemoryWriteApprovalDefault(), {ID: "allow", Subject: "*", Action: "tool:exec", Resource: "*", Effect: types.EffectAllow}})
		}
	}
	n.agent, err = compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.wireComputeTeamsStage(); err != nil {
		t.Fatal(err)
	}
	if err := n.wireScheduleTools(n.builtinsRegistry); err != nil {
		t.Fatal(err)
	}
	for _, bot := range []*pb.BotRecord{{Id: "chief", Owner: "user:alice", Enabled: true, MayMessage: []string{"worker"}}, {Id: "worker", Owner: "user:alice", Enabled: true}} {
		if _, err := n.botSvc.Put(t.Context(), bot, 0); err != nil {
			t.Fatal(err)
		}
	}
	return n, requests, resuming
}

func exerciseAudienceTaskResume(ctx context.Context, t *testing.T, n *Node, recipient, path string, shared bool) bool {
	t.Helper()
	wantShared := shared
	claims := &types.Claims{UserID: "alice"}
	profile, err := botResolverOrNil(n.botSvc).ResolveBot(ctx, recipient)
	if err != nil {
		t.Fatal(err)
	}
	req := compute.ProcessMessageRequest{BotID: recipient, Bot: profile, Claims: claims, Message: "Read PRs", SharedConversation: shared}
	if path == "resume_budget" {
		req.Budget, err = compute.NewTurnBudget(compute.BudgetCaps{MaxToolCalls: 1})
		if err != nil {
			t.Fatal(err)
		}
		req.Budget.RecordToolCall()
	}
	paused, err := n.startTeamTask(ctx, req, nil)
	if err != nil || !paused.NeedsConfirmation {
		t.Fatalf("task did not pause: %+v %v", paused, err)
	}
	if strings.HasPrefix(path, "legacy_task_") {
		raw, err := n.store.Get(memory.BucketTaskApprovals, paused.TaskID)
		if err != nil {
			t.Fatal(err)
		}
		var task pb.TaskApprovalRecord
		if err := proto.Unmarshal(raw, &task); err != nil {
			t.Fatal(err)
		}
		task.Continuation.SharedConversation = nil
		task.PrivateReviewOrigin = path == "legacy_task_private"
		wantShared = !task.PrivateReviewOrigin
		raw, err = proto.Marshal(&task)
		if err != nil {
			t.Fatal(err)
		}
		if err := n.store.Put(memory.BucketTaskApprovals, task.Id, raw); err != nil {
			t.Fatal(err)
		}
	}
	backend := n.taskApprovalAPI()
	got, err := backend.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: paused.TaskID, Owner: "user:alice"})
	if err != nil {
		t.Fatal(err)
	}
	decision := &pb.DecideTaskApprovalRequest{Id: paused.TaskID, Owner: "user:alice", Revision: got.Record.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE}
	if path == "resume_budget" {
		decision.Choice = pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_BUDGET_EXTENSION
		decision.ExtraBudget = &pb.TaskBudget{ToolCalls: 10}
	}
	if _, err := backend.DecideTaskApproval(ctx, decision); err != nil {
		t.Fatal(err)
	}
	if err := n.resumeTeamTasks(t.Context(), recipient); err != nil {
		t.Fatal(err)
	}
	return wantShared
}

func exerciseAudienceSchedule(ctx context.Context, t *testing.T, n *Node, path string, shared bool) (string, bool, bool) {
	t.Helper()
	caller, _ := turn.IdentityFrom(ctx)
	recipient := "worker"
	wantShared := shared
	if path == "schedule_user" || path == "legacy_routine" {
		caller.BotID = ""
		caller.Principal = identity.User("alice")
		ctx = turn.WithIdentity(t.Context(), caller)
	} else {
		recipient = "chief"
	}
	// Shared prompt/checkpoint edits must taint a previously private routine.
	if path == "schedule_update" || path == "schedule_checkpoint" {
		caller.Shared = false
		ctx = turn.WithIdentity(t.Context(), caller)
	}
	out := invokeAudienceBuiltin(ctx, t, n, "schedule_create", map[string]string{"name": "PRs", "when": "hourly", "prompt": "Read PRs"})
	var result struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal(err)
	}
	if path == "schedule_update" || path == "schedule_checkpoint" {
		caller.Shared = shared
		ctx = turn.WithIdentity(t.Context(), caller)
		field := "prompt"
		if path == "schedule_checkpoint" {
			field = "checkpoint"
		}
		invokeAudienceBuiltin(ctx, t, n, "schedule_update", map[string]string{"id": result.ID, field: "Read PRs"})
		// A later private edit must never restore private connector authority.
		caller.Shared = false
		ctx = turn.WithIdentity(t.Context(), caller)
		invokeAudienceBuiltin(ctx, t, n, "schedule_update", map[string]string{"id": result.ID, field: "Read PRs again"})
	}
	task := scheduleRecord(t, n, result.ID)
	if path == "legacy_routine" {
		task.SharedConversation = nil
		wantShared = true
	}
	if err := n.runTaskAsAgentTurn(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	return recipient, wantShared, path == "schedule_user" || path == "legacy_routine"
}

func invokeAudienceBuiltin(ctx context.Context, t *testing.T, n *Node, name string, args map[string]string) []byte {
	t.Helper()
	fn, ok := n.builtinsRegistry.Get(name)
	if !ok {
		t.Fatalf("missing %s", name)
	}
	out, code, err := fn(ctx, args)
	if err != nil || code != 0 {
		t.Fatalf("%s: %s %d %v", name, out, code, err)
	}
	return out
}
