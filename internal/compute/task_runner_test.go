package compute

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Exercise the actual FSM and encrypted store without a second network cluster;
// memory's task tests separately cover real-Raft proposal races.
type taskTestLog struct {
	mu    sync.Mutex
	index uint64
	fsm   *memory.FSM
}

func (l *taskTestLog) ApplyOrForward(_ context.Context, data []byte, timeout time.Duration) (any, error) {
	return l.Apply(data, timeout)
}

func (l *taskTestLog) Apply(data []byte, _ time.Duration) (any, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.index++
	return l.fsm.Apply(&raft.Log{Index: l.index, Type: raft.LogCommand, Data: data}), nil
}
func TestTaskRunnerResumesPreparedCallOnce(t *testing.T) {
	ctx := context.Background()
	key, e := crypto.GenerateKey()
	if e != nil {
		t.Fatal(e)
	}
	db, e := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = db.Close() })
	memorytest.ActivateConnectorProvenance(t, db)
	log := &taskTestLog{fsm: memory.NewFSM(db)}
	backend, e := memory.NewTaskApprovalStore(log, db)
	if e != nil {
		t.Fatal(e)
	}
	created, e := backend.CreateTaskApproval(ctx, &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice", PrivateReviewOrigin: true})
	if e != nil {
		t.Fatal(e)
	}
	agent, executor, _ := gatedAgent(t)
	agent.cfg.Provider = NewMockProvider(MockResponse{Content: "finished"})
	calls := 0
	dispatcher := newTestDispatcher()
	if e = dispatcher.Register("memory_write", func(context.Context, map[string]string) ([]byte, int, error) { calls++; return []byte("saved"), 0, nil }); e != nil {
		t.Fatal(e)
	}
	executor.SetBuiltins(dispatcher)
	req := confirmRequest(t)
	req.ConnectorProvenance = turn.ProvenanceClean
	created.Record.TurnId = req.TurnID
	fork, proposals, reviewer := newFork(t, ReviewConfig{SkillToolIterations: 1})
	reviewer.reply = `{"action":"new","name":"verify-and-save","body":"Check the source before saving.","distinct":true}`
	// Only the committed-task review should run, with evidence from both legs.
	agent.cfg.Review = fork
	tc := writeCall()
	inv, pending, e := agent.runToolCall(ctx, req, tc)
	if e != nil || pending == nil {
		t.Fatalf("expected initial confirmation: %v %v", pending, e)
	}
	response := &ProcessMessageResponse{ConnectorProvenance: turn.ProvenanceClean, NeedsConfirmation: true, ConfirmationReason: pending.Reason, ConfirmationAction: pending.Action, ConfirmationResource: pending.Resource, ConfirmationGrantable: pending.Grantable, Messages: []Message{
		{Role: "user", Content: "unrelated earlier turn"},
		{Role: "user", Content: "Check the source and save the result"},
		{Role: "tool", ToolCallID: "read", Content: "source checked before approval"},
		{Role: "assistant", ToolCalls: []ToolCall{tc}}, toolResultMessage(tc, inv),
	}, ToolCalls: []ToolInvocation{{CallID: "read", ToolName: "read_file", ExecutionStatus: turn.ReceiptExecuted}, inv}, TurnStartIndex: 1, BudgetState: req.Budget.State()}
	for i := range response.Messages {
		response.Messages[i].ConnectorProvenance = turn.ProvenanceClean
	}
	paused, e := PauseTask(ctx, backend, created.Record, req, response)
	if e != nil {
		t.Fatal(e)
	}
	approved, e := backend.DecideTaskApproval(ctx, &pb.DecideTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Revision: paused.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE})
	if e != nil {
		t.Fatal(e)
	}
	// New adapter simulates a different runner reading the saved checkpoint.
	backend, e = memory.NewTaskApprovalStore(log, db)
	if e != nil {
		t.Fatal(e)
	}
	runner := TaskRunner{Backend: backend, Agent: agent, Review: fork, Resolve: func(context.Context, string, string) (TaskAuthority, error) {
		return TaskAuthority{Claims: &types.Claims{UserID: "alice"}, Caps: BudgetCaps{MaxToolCalls: 10}}, nil
	}}
	claim := &pb.ClaimTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Actor: paused.Actor, Revision: approved.Record.Revision}
	completed, e := runner.Resume(ctx, claim)
	if e != nil {
		t.Fatal(e)
	}
	if completed.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED || calls != 1 {
		t.Fatalf("resume state=%s calls=%d", completed.State, calls)
	}
	if _, e = runner.Resume(ctx, claim); e == nil || calls != 1 {
		t.Fatalf("duplicate resume ran: %v calls=%d", e, calls)
	}
	stopTestReview(t, fork)
	reviews := reviewer.seen()
	if len(reviews) != 1 {
		t.Fatalf("got %d reviews, want one for the committed job", len(reviews))
	}
	body := reviews[0].Messages[1].Content
	if !strings.Contains(body, "source checked before approval") || !strings.Contains(body, "finished") || strings.Contains(body, "unrelated earlier turn") {
		t.Fatalf("wrong committed review evidence: %s", body)
	}
	got := proposals.calls()
	if len(got) != 1 || got[0].Owner != completed.Actor || got[0].TurnID != completed.TurnId || got[0].SessionID != completed.SessionId {
		t.Fatalf("wrong provenance in proposals: %+v (task %v)", got, completed)
	}
}

func TestTaskRunnerBudgetExtensionKeepsConsumptionAndBound(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	memorytest.ActivateConnectorProvenance(t, env.store)
	backend, e := memory.NewTaskApprovalStore(&taskTestLog{fsm: memory.NewFSM(env.store)}, env.store)
	if e != nil {
		t.Fatal(e)
	}
	created, e := backend.CreateTaskApproval(ctx, &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice"})
	if e != nil {
		t.Fatal(e)
	}
	req := confirmRequest(t)
	req.Budget = mkBudget(t, BudgetCaps{MaxToolCalls: 3})
	req.BotID = "specialist"
	req.Budget.Restore(BudgetState{ToolCalls: 4})
	paused, e := PauseTask(ctx, backend, created.Record, req, &ProcessMessageResponse{NeedsConfirmation: true, ConfirmationReason: "budget exceeded on tool_calls", Messages: []Message{{Role: "user", Content: "finish the task"}}, BudgetState: req.Budget.State()})
	if e != nil {
		t.Fatal(e)
	}
	approved, e := backend.DecideTaskApproval(ctx, &pb.DecideTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Revision: paused.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_BUDGET_EXTENSION, ExtraBudget: &pb.TaskBudget{ToolCalls: 2}})
	if e != nil {
		t.Fatal(e)
	}
	if approved.Record.BudgetLimits.ToolCalls != 6 || approved.Record.BudgetSpent.ToolCalls != 4 {
		t.Fatalf("extension lost bound or consumption: %v", approved.Record)
	}
	// The resumed model keeps asking for tools. Two calls fit; a third must pause
	// again rather than inheriting the chat path's unlimited Budget.Relax().
	calls := 0
	dispatcher := newTestDispatcher()
	if e = dispatcher.Register("echo", func(context.Context, map[string]string) ([]byte, int, error) { calls++; return []byte("ok"), 0, nil }); e != nil {
		t.Fatal(e)
	}
	env.executor.SetBuiltins(dispatcher)
	if e = env.reg.Register(&types.ToolDef{Name: "echo", Path: BuiltinScheme + "echo"}); e != nil {
		t.Fatal(e)
	}
	provider := NewMockProvider(MockResponse{ToolCalls: []ToolCall{{ID: "1", Name: "echo", Arguments: `{}`}}}, MockResponse{ToolCalls: []ToolCall{{ID: "2", Name: "echo", Arguments: `{}`}}}, MockResponse{ToolCalls: []ToolCall{{ID: "3", Name: "echo", Arguments: `{}`}}})
	agent, e := NewAgent(AgentConfig{Provider: provider, Executor: env.executor, Bots: staticBotResolver{p: &BotProfile{ID: "specialist", Caps: BudgetCaps{MaxToolCalls: 3}}}})
	if e != nil {
		t.Fatal(e)
	}
	runner := TaskRunner{Backend: backend, Agent: agent, Resolve: func(context.Context, string, string) (TaskAuthority, error) {
		return TaskAuthority{Claims: &types.Claims{UserID: "alice", Scope: "owner"}, Caps: BudgetCaps{MaxToolCalls: 3}}, nil
	}}
	next, e := runner.Resume(ctx, &pb.ClaimTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Actor: paused.Actor, Revision: approved.Record.Revision})
	if e != nil {
		t.Fatal(e)
	}
	if calls != 2 || next.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING || !next.Operation.RequiresBudgetExtension {
		t.Fatalf("extension was not bounded: calls=%d next=%v", calls, next)
	}
	if next.BudgetSpent.ToolCalls != 7 || next.BudgetLimits.ToolCalls != 6 {
		t.Fatalf("budget was reset: %v", next)
	}
}

func TestTaskBudgetTightenedPolicyWins(t *testing.T) {
	record := &pb.TaskApprovalRecord{BudgetPolicy: &pb.TaskBudget{ToolCalls: 30, SpendUsd: 5, EgressBytes: 100}, BudgetLimits: &pb.TaskBudget{ToolCalls: 40, SpendUsd: 8, EgressBytes: 200}}
	current := BudgetCaps{MaxToolCalls: 10, MaxSpendUSD: 2, MaxEgressBytes: 50}
	if got := effectiveTaskBudget(current, record); got != current {
		t.Fatalf("old approval bypassed new limits: %+v", got)
	}
}

func TestTaskSkillCheckpointPreservesDispatchAndParameters(t *testing.T) {
	agent, _, _ := gatedAgent(t, &pb.PolicyRule{Id: "confirm-skill", Subject: "*", Action: "tool:exec", Resource: "research", Effect: "require_confirmation", Priority: 100})
	skills := &fakeSkillDispatcher{known: map[string]struct{}{"research": {}}}
	agent.cfg.Skills = skills
	agent.cfg.Provider = NewMockProvider(MockResponse{Content: "done"})
	req := confirmRequest(t)
	tc := ToolCall{ID: "skill-call", Name: "research", Arguments: `{"query":"suppliers"}`}
	inv, pending, e := agent.runToolCall(context.Background(), req, tc)
	if e != nil || pending == nil {
		t.Fatalf("skill did not pause: %v %v", pending, e)
	}
	if inv.prepared == nil || inv.prepared.DispatchKind != "skill" {
		t.Fatal("skill checkpoint missing dispatch binding")
	}
	messages := []Message{{Role: "assistant", ToolCalls: []ToolCall{tc}}, toolResultMessage(tc, inv)}
	wire := EncodeContinuation(&TaskContinuation{Request: req, Messages: messages})
	restored, e := DecodeContinuation(wire, BudgetCaps{})
	if e != nil {
		t.Fatal(e)
	}
	restored.Request.TurnID = req.TurnID
	_, e = agent.ResumeFromConfirmation(WithTurnApproval(context.Background(), pending.Action, pending.Resource), restored.Request, restored.Messages)
	if e != nil {
		t.Fatal(e)
	}
	if skills.calls != 1 || skills.lastReq.Params["query"] != "suppliers" {
		t.Fatalf("wrong resumed skill: %+v", skills)
	}
	// A deployment changing a skill name into an executable must not reuse the
	// approval obtained for the skill, even if it keeps the same argument schema.
	agent.cfg.Skills = nil
	if _, _, e = agent.runToolCallWithPrepared(context.Background(), req, tc, inv.prepared); e == nil {
		t.Fatal("skill approval moved to executor dispatch")
	}
}

type changedCheckpointBackend struct {
	TaskApprovalBackend
	change func(*pb.TaskApprovalRecord)
}

func (b changedCheckpointBackend) ClaimTaskApproval(ctx context.Context, q *pb.ClaimTaskApprovalRequest) (*pb.ClaimTaskApprovalResponse, error) {
	out, err := b.TaskApprovalBackend.ClaimTaskApproval(ctx, q)
	if err == nil {
		b.change(out.Record)
	}
	return out, err
}

func TestTaskRunnerRefusesChangedApprovalAuthorityAndInput(t *testing.T) {
	for _, scenario := range []string{"unchanged", "revoked access", "changed ownership", "changed target", "changed secret", "missing binding"} {
		t.Run(scenario, func(t *testing.T) {
			env := newTestEnv(t)
			memorytest.ActivateConnectorProvenance(t, env.store)
			backend, err := memory.NewTaskApprovalStore(&taskTestLog{fsm: memory.NewFSM(env.store)}, env.store)
			if err != nil {
				t.Fatal(err)
			}
			created, err := backend.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "bot:worker"})
			if err != nil {
				t.Fatal(err)
			}
			agent, executor, _ := gatedAgent(t, &pb.PolicyRule{Id: "device-approval", Subject: "*", Action: "tool:exec", Resource: "device_set", Effect: "require_confirmation", Priority: 100})
			reg := newTestCatalogue()
			executor.registry = reg
			if err := reg.Register(&types.ToolDef{Name: "device_set", Path: BuiltinScheme + "device_set", RiskTier: types.RiskReversible}); err != nil {
				t.Fatal(err)
			}
			profile := &BotProfile{ID: "worker", Owner: "user:alice", IsCoordinator: true}
			agent.cfg.Bots = staticBotResolver{p: profile}
			agent.cfg.Provider = NewMockProvider(MockResponse{Content: "done"})
			calls := 0
			dispatcher := newTestDispatcher()
			if err := dispatcher.Register("device_set", func(context.Context, map[string]string) ([]byte, int, error) { calls++; return []byte("saved"), 0, nil }); err != nil {
				t.Fatal(err)
			}
			executor.SetBuiltins(dispatcher)
			req := confirmRequest(t)
			tc := ToolCall{ID: "device-call", Name: "device_set", Arguments: `{"target":"light.kitchen","state":"on"}`}
			req.Bot, req.BotID, req.Principal = profile, profile.ID, profile.Principal()
			req.Claims.UserID = "bot:worker"
			inv, pending, err := agent.runToolCall(t.Context(), req, tc)
			if err != nil || pending == nil {
				t.Fatalf("prepare: %v %v", pending, err)
			}
			inv.prepared.Params["target"] = "light.kitchen"
			inv.prepared.Params["password"] = "original-" + strings.Repeat("s", 6)
			paused, err := PauseTask(t.Context(), backend, created.Record, req, &ProcessMessageResponse{NeedsConfirmation: true, ConfirmationAction: pending.Action, ConfirmationResource: pending.Resource, Messages: []Message{{Role: "assistant", ToolCalls: []ToolCall{tc}}, toolResultMessage(tc, inv)}})
			if err != nil {
				t.Fatal(err)
			}
			approved, err := backend.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Revision: paused.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE})
			if err != nil {
				t.Fatal(err)
			}
			runner := TaskRunner{Backend: backend, Agent: agent, Resolve: func(context.Context, string, string) (TaskAuthority, error) {
				live := *profile
				if scenario == "changed ownership" {
					live.Owner = "user:bob"
				}
				return TaskAuthority{Claims: &types.Claims{UserID: "alice"}, Bot: &live, Caps: BudgetCaps{MaxToolCalls: 10}}, nil
			}}
			if scenario == "revoked access" {
				executor.policy = nil
				executor.cfg.PolicyFallback = func(context.Context, *types.Claims, string, string) (policy.Decision, error) {
					return policy.Decision{Effect: types.EffectDeny, Reason: "revoked"}, nil
				}
			}
			if scenario == "changed target" || scenario == "changed secret" || scenario == "missing binding" {
				runner.Backend = changedCheckpointBackend{TaskApprovalBackend: backend, change: changeApprovalCheckpoint(scenario)}
			}
			result, err := runner.Resume(t.Context(), &pb.ClaimTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Actor: paused.Actor, Revision: approved.Record.Revision})
			checkChangedApprovalResume(t, scenario, calls, result, err)
		})
	}
}

// changeApprovalCheckpoint alters a stored approval the way each scenario's stale or tampered record would.
func changeApprovalCheckpoint(scenario string) func(*pb.TaskApprovalRecord) {
	return func(record *pb.TaskApprovalRecord) {
		if scenario == "missing binding" {
			record.Operation.PreparedFingerprint = ""
			return
		}
		for _, message := range record.Continuation.Messages {
			if p := message.PreparedToolCall; p != nil {
				if scenario == "changed target" {
					p.Params["target"] = "light.bedroom"
				} else {
					p.Params["password"] = "different-" + strings.Repeat("s", 6)
				}
			}
		}
	}
}

func checkChangedApprovalResume(t *testing.T, scenario string, calls int, result any, err error) {
	t.Helper()
	if scenario == "unchanged" {
		if err != nil || calls != 1 {
			t.Fatalf("unchanged approval did not dispatch: calls=%d err=%v result=%v", calls, err, result)
		}
		return
	}
	if calls != 0 {
		t.Fatalf("changed authority/input dispatched %d calls", calls)
	}
	if scenario == "missing binding" && (err == nil || err.Error() != "this request was made before approvals showed exact parameters; it must be asked for again") {
		t.Fatalf("legacy approval needs its own owner-facing message: %v", err)
	}
	if (scenario == "changed target" || scenario == "changed secret") && (err == nil || err.Error() != "approved task prepared call changed") {
		t.Fatalf("changed call needs a distinct refusal: %v", err)
	}
	if scenario != "revoked access" && err == nil {
		t.Fatal("changed authority/input was accepted")
	}
}

func TestTaskPauseRetainsRoutingFloor(t *testing.T) {
	for _, floors := range [][2]types.TrustTier{{types.TrustUnset, types.TrustLocal}, {types.TrustLocal, types.TrustPrivate}} {
		t.Run(floors[0].String()+"_request_"+floors[1].String()+"_response", func(t *testing.T) {
			env := newTestEnv(t)
			memorytest.ActivateConnectorProvenance(t, env.store)
			backend, err := memory.NewTaskApprovalStore(&taskTestLog{fsm: memory.NewFSM(env.store)}, env.store)
			if err != nil {
				t.Fatal(err)
			}
			created, err := backend.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice"})
			if err != nil {
				t.Fatal(err)
			}
			req := confirmRequest(t)
			req.RoutingFloor = floors[0]
			req.Budget = mkBudget(t, BudgetCaps{MaxToolCalls: 3})
			req.Budget.Restore(BudgetState{ToolCalls: 4})
			paused, err := PauseTask(t.Context(), backend, created.Record, req, &ProcessMessageResponse{RoutingFloor: floors[1], NeedsConfirmation: true, Messages: []Message{{Role: "user", Content: "finish"}}, BudgetState: req.Budget.State()})
			if err != nil {
				t.Fatal(err)
			}
			// Reread the actual encrypted store rather than trusting the pause return value.
			readStored := func(id string) *pb.TaskApprovalRecord {
				t.Helper()
				raw, err := env.store.Get(memory.BucketTaskApprovals, id)
				if err != nil {
					t.Fatal(err)
				}
				stored := new(pb.TaskApprovalRecord)
				if err := proto.Unmarshal(raw, stored); err != nil {
					t.Fatal(err)
				}
				return stored
			}
			stored := readStored(paused.Id)
			if stored.Continuation.RoutingMinTrustTier != "local" || stored.Continuation.WorkRestrictions.GetLocalOnly() || stored.WorkRestrictions.GetLocalOnly() {
				t.Fatalf("pause lost floor or invented LocalOnly: %v", stored.Continuation)
			}
			approved, err := backend.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Revision: paused.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_BUDGET_EXTENSION, ExtraBudget: &pb.TaskBudget{ToolCalls: 2}})
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			dispatcher := newTestDispatcher()
			if err := dispatcher.Register("echo", func(context.Context, map[string]string) ([]byte, int, error) { calls++; return []byte("ok"), 0, nil }); err != nil {
				t.Fatal(err)
			}
			env.executor.SetBuiltins(dispatcher)
			if err := env.reg.Register(&types.ToolDef{Name: "echo", Path: BuiltinScheme + "echo"}); err != nil {
				t.Fatal(err)
			}
			provider := NewMockProvider(MockResponse{ToolCalls: []ToolCall{{ID: "1", Name: "echo", Arguments: `{}`}}}, MockResponse{ToolCalls: []ToolCall{{ID: "2", Name: "echo", Arguments: `{}`}}}, MockResponse{ToolCalls: []ToolCall{{ID: "3", Name: "echo", Arguments: `{}`}}})
			providers := NewProviderRegistry()
			providers.Register(ProviderEntry{Label: "local", TrustTier: types.TrustLocal, Client: provider})
			agent, err := NewAgent(AgentConfig{Provider: provider, Providers: providers, PrimaryLabel: "local", Executor: env.executor})
			if err != nil {
				t.Fatal(err)
			}
			runner := TaskRunner{Backend: backend, Agent: agent, Resolve: func(context.Context, string, string) (TaskAuthority, error) {
				return TaskAuthority{Claims: &types.Claims{UserID: "alice", Scope: "owner"}, Caps: BudgetCaps{MaxToolCalls: 3}}, nil
			}}
			next, err := runner.Resume(t.Context(), &pb.ClaimTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Actor: paused.Actor, Revision: approved.Record.Revision})
			if err != nil {
				t.Fatal(err)
			}
			stored = readStored(next.Id)
			if calls != 2 || next.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING || stored.Continuation.RoutingMinTrustTier != "local" || stored.Continuation.WorkRestrictions.GetLocalOnly() || stored.WorkRestrictions.GetLocalOnly() {
				t.Fatalf("resume/re-pause lost floor: calls=%d task=%v", calls, stored)
			}
		})
	}
}
