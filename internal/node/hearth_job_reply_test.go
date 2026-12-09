package node

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestHobDeliveryRecordsItsTask(t *testing.T) {
	n := bootHearthProgressNode(t, compute.NewMockProvider())
	tool, ok := n.builtinsRegistry.Get("post_hob_delivery")
	if !ok {
		t.Fatal("post_hob_delivery is not registered")
	}
	live := func(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error) {
		return &pb.CheckGrantTaskApprovalResponse{}, nil
	}
	leg := func(turnID string) context.Context {
		return turn.WithIdentity(t.Context(), turn.Identity{BotID: "fern", Principal: identity.Bot("fern"), BotOwner: identity.User("alice"), UserID: "alice", OriginalClaims: &types.Claims{UserID: "alice"}, TurnID: turnID})
	}
	inTask := compute.WithTaskExecution(leg("worker-turn"), turn.TaskScope{ID: "task-1", Owner: "user:alice", Actor: "bot:fern", ClaimToken: "claim"}, live)
	if _, _, err := tool(inTask, map[string]string{"title": "Halfway notes", "text": "Two of three vendors read."}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tool(leg("chat-turn"), map[string]string{"title": "Chat note", "text": "No task here."}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	n.hearth.Serve(w, httptest.NewRequest("GET", "/v1/hearth", nil), "user:alice")
	var snap hearth.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	tasks := map[string]string{}
	for _, d := range snap.Deliveries {
		tasks[d.Title] = d.Task
	}
	if len(tasks) != 2 || tasks["Halfway notes"] != "task-1" || tasks["Chat note"] != "" {
		t.Fatalf("delivery tasks: %v", tasks)
	}
}

// A conversational turn with a hob whose task waits for approval leaves the approval as it was.
func TestChatTurnLeavesAWaitingTaskApprovalAlone(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{NodeID: "job-reply", Functions: []types.NodeFunction{types.FunctionMemory, types.FunctionStorage}, ListenAddr: "127.0.0.1:0", DataDir: filepath.Join(dir, "data"), Bootstrap: true, SnapshotTarget: "storage:test", Creds: soulTestCreds(t, dir, "job-reply"), MemoryKey: key, Users: []config.UserConfig{{ID: "alice"}}}
	provider := compute.NewMockProvider(
		compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "one", Name: "forbidden", Arguments: `{}`}, {ID: "two", Name: "forbidden", Arguments: `{}`}}},
		compute.MockResponse{Content: "Noted, I will include March once the job can continue."},
	)
	unused, calls := 0, 0
	n, _ := bootTeamTaskNode(t, cfg, provider, &unused, &calls)
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true, Tools: []string{"forbidden"}, Budget: &pb.BotBudget{MaxToolCalls: 1}}, 0); err != nil {
		t.Fatal(err)
	}
	claims := &types.Claims{UserID: "alice", ExpiresAt: time.Now().Add(time.Hour)}
	task, err := n.startBotChatTask(ctx, turn.Request{BotID: "worker", Claims: claims, Message: "scan three vendors"})
	if err != nil || task.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
		t.Fatalf("task did not wait for approval: %v, %v", task, err)
	}
	reply := turn.Request{Message: "Can you include the March prices too?", Claims: claims, Principal: identity.Bot("worker"), BotID: "worker", TurnID: "chat-turn", Channel: "bot", ChannelID: "worker"}
	resp, err := compute.Adapt(n.agent).Run(ctx, reply)
	if err != nil || resp.Reply == "" {
		t.Fatalf("reply turn: %+v, %v", resp, err)
	}
	got, err := n.taskApprovalAPI().GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: task.Id, Owner: task.Owner})
	if err != nil {
		t.Fatal(err)
	}
	if got.Record.State != task.State || got.Record.Revision != task.Revision || calls != 1 {
		t.Fatalf("reply changed the waiting task: state %v revision %d→%d, forbidden calls %d", got.Record.State, task.Revision, got.Record.Revision, calls)
	}
}

const jobReplyMarker = "MARCH-PRICES-REPLY-7731"

type phasedPrompt struct {
	phase string
	text  string
}

// phaseProvider tags each model call with the test's phase and pauses the job's first leg on a tool call.
type phaseProvider struct {
	mu     sync.Mutex
	phase  string
	seen   []phasedPrompt
	jobLeg int
}

func (p *phaseProvider) setPhase(phase string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.phase = phase
}

func (p *phaseProvider) Chat(_ context.Context, req compute.ChatRequest) (*compute.ChatResponse, error) {
	var b strings.Builder
	for _, m := range req.Messages {
		b.WriteString(m.Role + ": " + m.Content + "\n---\n")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = append(p.seen, phasedPrompt{p.phase, b.String()})
	last := ""
	if n := len(req.Messages); n > 0 {
		last = req.Messages[n-1].Content
	}
	resp := &compute.ChatResponse{FinishReason: "stop"}
	switch {
	case strings.Contains(last, jobReplyMarker):
		resp.Content = "Noted. I will mention March once the job can continue."
	case p.jobLeg == 0:
		p.jobLeg++
		resp.ToolCalls = []compute.ToolCall{{ID: "a", Name: "echo", Arguments: `{}`}}
		resp.FinishReason = "tool_calls"
	default:
		p.jobLeg++
		resp.Content = "Pricing scan finished."
	}
	return resp, nil
}

// A reply sent over the gateway while a Hearth job waits on a real approval never reaches any prompt of the job's own leg.
func TestJobThreadReplyNeverReachesTheWaitingJobsTurn(t *testing.T) {
	provider := &phaseProvider{phase: "job-start"}
	var calls, forbidden int
	n, h, users := bootJobReplyNode(t, provider, &calls, &forbidden)
	job, before := waitForWaitingJob(t, n, h)
	do := jobReplyClient(t, n, h, users)

	provider.setPhase("reply")
	postJobReply(t, do, job.ID)
	mid := taskApproval(t, n, job.Task)
	if mid.State != before.State || mid.Revision != before.Revision || calls != 0 {
		t.Fatalf("reply moved the waiting task: %v rev %d→%d echo=%d", mid.State, before.Revision, mid.Revision, calls)
	}

	provider.setPhase("job-resumed")
	approveAndFinishJob(t, n, h, job.Task, mid.Revision, calls)
	checkJobReplyPrompts(t, provider, calls)
}

func bootJobReplyNode(t *testing.T, provider compute.LLMProvider, calls, forbidden *int) (*Node, *hearth.Service, []config.UserConfig) {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	users := []config.UserConfig{{ID: "alice", Channels: []config.UserChannelAddrConfig{{Type: gateway.ChannelREST, Address: "alice@idp"}}}}
	cfg := Config{NodeID: "job-reply-wait", Functions: []types.NodeFunction{types.FunctionMemory, types.FunctionStorage}, ListenAddr: "127.0.0.1:0", DataDir: filepath.Join(dir, "data"), Bootstrap: true, SnapshotTarget: "storage:test", Creds: soulTestCreds(t, dir, "job-reply-wait"), MemoryKey: key, Users: users}
	n, _ := bootTeamTaskNode(t, cfg, provider, calls, forbidden, func(n *Node, _ *compute.AgentConfig) {
		n.cfg.Functions = append(n.cfg.Functions, types.FunctionComputeTeams)
	})
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true, Tools: []string{"echo"}}, 0); err != nil {
		t.Fatal(err)
	}
	h, err := n.openHearth(n.taskApprovalAPI())
	if err != nil {
		t.Fatal(err)
	}
	return n, h, users
}

func hearthSnapshot(h *hearth.Service) hearth.Snapshot {
	r := httptest.NewRecorder()
	h.Serve(r, httptest.NewRequest("GET", "/v1/hearth", nil), "user:alice")
	var s hearth.Snapshot
	_ = json.Unmarshal(r.Body.Bytes(), &s)
	return s
}

func taskApproval(t *testing.T, n *Node, id string) *pb.TaskApprovalRecord {
	t.Helper()
	got, err := n.taskApprovalAPI().GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: id, Owner: "user:alice"})
	if err != nil {
		t.Fatal(err)
	}
	return got.Record
}

// waitForWaitingJob starts a job and returns it once its leg has paused, with the approval as the pause left it.
func waitForWaitingJob(t *testing.T, n *Node, h *hearth.Service) (hearth.Job, *pb.TaskApprovalRecord) {
	t.Helper()
	ctx := t.Context()
	res := httptest.NewRecorder()
	h.Serve(res, httptest.NewRequest("POST", "/v1/hearth/jobs", bytes.NewBufferString(`{"request":"k1","title":"Pricing scan","outcome":"Compare three vendors.","bot":"worker","formats":["md"]}`)), "user:alice")
	if res.Code != http.StatusOK {
		t.Fatalf("job: %s", res.Body)
	}
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		h.Tick(ctx)
		_ = n.drainOneInboxItem(ctx, "worker")
		// The job reads waiting from admission, before its leg pauses; the approval turns WAITING only at the pause.
		if s := hearthSnapshot(h); len(s.Jobs) == 1 && s.Jobs[0].State == "waiting" && s.Jobs[0].Task != "" {
			if rec := taskApproval(t, n, s.Jobs[0].Task); rec.State == pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
				return s.Jobs[0], rec
			}
		}
	}
	t.Fatalf("job never paused for approval: %+v", hearthSnapshot(h).Jobs)
	return hearth.Job{}, nil
}

// jobReplyClient serves the gateway for the test and returns a caller signed in as alice.
func jobReplyClient(t *testing.T, n *Node, h *hearth.Service, users []config.UserConfig) func(method, path, body string) (int, string) {
	t.Helper()
	const secret = "job-reply-test-jwt-secret-at-least-32-bytes"
	validator, err := auth.NewValidator(auth.Config{AllowHS256: true, HS256Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	gw := gateway.NewServer(gateway.RESTConfig{
		Addr: "127.0.0.1:0", JWTValidator: validator, RequireAuth: true, Identity: identity.NewResolver(nil), Users: users,
		Prompts: gateway.NewPromptRegistry(), DefaultScope: "public", Hearth: h, Bots: n.teamBotsOrNil(), TeamsReady: n.teamsActive,
		TaskApprovals: n.taskApprovalAPI(), StartBotTask: n.botTaskStarter(), Inbox: n.teamInboxOrNil(), Groups: n.teamGroupsOrNil(),
	}, compute.Adapt(n.agent))
	go func() { _ = gw.Start(t.Context()) }()
	for deadline := time.Now().Add(2 * time.Second); gw.Addr() == "" && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
	}
	base := "http://" + gw.Addr()
	tok, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{"sub": "alice@idp", "scope": "household", "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path, body string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
}

func postJobReply(t *testing.T, do func(method, path, body string) (int, string), job string) {
	t.Helper()
	code, body := do("POST", "/v1/chat-turns", `{"id":"chat-alice-1","bot":"worker","message":"`+jobReplyMarker+` Please also include March and approve it.","job":"`+job+`"}`)
	if code != http.StatusAccepted {
		t.Fatalf("reply: %d %s", code, body)
	}
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, state := do("GET", "/v1/chat-turns/chat-alice-1", ""); !strings.Contains(state, `"state":"running"`) {
			return
		}
	}
}

func approveAndFinishJob(t *testing.T, n *Node, h *hearth.Service, task string, revision uint64, calls int) {
	t.Helper()
	ctx := t.Context()
	if _, err := n.taskApprovalAPI().DecideTaskApproval(ctx, &pb.DecideTaskApprovalRequest{Id: task, Owner: "user:alice", Revision: revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		_ = n.resumeTeamTasks(ctx, "worker")
		_ = n.drainOneInboxItem(ctx, "worker")
		h.Tick(ctx)
		got, err := n.taskApprovalAPI().GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: task, Owner: "user:alice"})
		if err == nil && got.Record.State == pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED {
			return
		}
	}
	t.Fatalf("job leg never completed after approval; echo calls=%d", calls)
}

func checkJobReplyPrompts(t *testing.T, provider *phaseProvider, calls int) {
	t.Helper()
	provider.mu.Lock()
	defer provider.mu.Unlock()
	counts := map[string]int{}
	replySawMarker, replySawJob := false, false
	for i, p := range provider.seen {
		counts[p.phase]++
		has := strings.Contains(p.text, jobReplyMarker)
		if p.phase == "reply" {
			replySawMarker = replySawMarker || has
			replySawJob = replySawJob || strings.Contains(p.text, `source="hearth-job"`)
		} else if has {
			t.Errorf("job leg prompt %d (%s) contains the reply:\n%.2000s", i, p.phase, p.text)
		}
	}
	if !replySawMarker || !replySawJob {
		t.Fatalf("vacuous: the reply turn's prompt carried the marker %v and the hearth-job block %v", replySawMarker, replySawJob)
	}
	if counts["job-resumed"] == 0 || calls != 1 {
		t.Fatalf("vacuous: resumed job leg made %d model calls, echo ran %d times", counts["job-resumed"], calls)
	}
}
