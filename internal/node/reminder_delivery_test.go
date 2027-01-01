package node

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/notify"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/scheduler"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestReminderVisibleAcrossConsoleServices(t *testing.T) {
	n := scheduledContextNode(t, compute.NewMockProvider())
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "fern", Owner: "user:alice", Enabled: true, GroupId: "workshop"}, 0); err != nil {
		t.Fatal(err)
	}
	open := func() *hearth.Service {
		t.Helper()
		h, err := hearth.OpenReplicated(t.TempDir(), hearth.Options{}, hearthStore{store: n.store, raft: n.raft, key: key})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	n.hearth = open()
	consoleView := open()
	snapshot := func(h *hearth.Service) hearth.Snapshot {
		t.Helper()
		w := httptest.NewRecorder()
		h.Serve(w, httptest.NewRequest("GET", "/v1/hearth", nil), "user:alice")
		var snap hearth.Snapshot
		if w.Code != 200 {
			t.Fatalf("snapshot: %d %s", w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		return snap
	}
	if len(snapshot(consoleView).Deliveries) != 0 {
		t.Fatal("unexpected initial delivery")
	}
	prefs := memory.NewUserPrefsService(n.raft, n.store)
	if err := prefs.Put(t.Context(), &pb.UserPreferences{UserId: "alice", Channels: []*pb.UserChannelAddress{{Type: "telegram", Address: "111"}}}); err != nil {
		t.Fatal(err)
	}
	n.notifySvc = notify.NewService(prefs, n.log)
	sink := &chatSink{}
	if err := n.notifySvc.RegisterSink(sink); err != nil {
		t.Fatal(err)
	}
	c := &pb.AgentCommitment{Id: ids.New(), Owner: "bot:fern", CreatedFor: "alice", Params: map[string]string{"channel": "bot", "chat_id": "fern", "reminder": "Time to stretch."}}
	if err := n.runCommitmentAsAgentTurn(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	// Another node rereads shared state at most every couple of seconds.
	settled := func(h *hearth.Service, want int) hearth.Snapshot {
		deadline := time.Now().Add(3 * time.Second)
		for {
			snap := snapshot(h)
			if len(snap.Deliveries) == want || time.Now().After(deadline) {
				return snap
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	snap := settled(consoleView, 1)
	if len(snap.Deliveries) != 1 || snap.Deliveries[0].Text != "Time to stretch." {
		t.Errorf("other console lost reminder: %+v", snap.Deliveries)
	}
	if sink.count() != 1 {
		t.Errorf("bound notification channel received %d reminders", sink.count())
	}
	// Reloads and a new service must retain the same publication without using a chat session.
	for _, h := range []*hearth.Service{consoleView, open()} {
		if got := snapshot(h); len(got.Deliveries) != 1 {
			t.Errorf("reload lost reminder: %+v", got.Deliveries)
		}
	}
	checkReminderNotResent(t, n, c, sink)
	if got := settled(consoleView, 2); len(got.Deliveries) != 2 {
		t.Fatalf("exposed reminder missing from Hearth: %+v", got.Deliveries)
	}
	if err := n.notifySvc.RegisterSink(failingSink{}); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"missing", "empty", "failing", "partial"} {
		t.Run(state, func(t *testing.T) {
			if state == "missing" {
				if err := prefs.Delete(t.Context(), "alice"); err != nil {
					t.Fatal(err)
				}
			} else {
				p := &pb.UserPreferences{UserId: "alice"}
				if state == "failing" || state == "partial" {
					p.Channels = append(p.Channels, &pb.UserChannelAddress{Type: "slack", Address: "U1"})
				}
				if state == "partial" {
					p.Channels = append(p.Channels, &pb.UserChannelAddress{Type: "telegram", Address: "111"})
				}
				if err := prefs.Put(t.Context(), p); err != nil {
					t.Fatal(err)
				}
			}
			before := len(snapshot(consoleView).Deliveries)
			c.Id = ids.New()
			err := n.runCommitmentAsAgentTurn(t.Context(), c)
			if (err != nil) != (state == "failing" || state == "partial") {
				t.Fatalf("notification outcome for %s: %v", state, err)
			}
			if got := settled(consoleView, before+1); len(got.Deliveries) != before+1 {
				t.Fatalf("channel outcome lost the chat reminder: %+v", got.Deliveries)
			}
		})
	}

}

func TestReminderApprovalKeepsRequestTimeAndHistory(t *testing.T) {
	for _, age := range []time.Duration{time.Minute, 4 * time.Minute} {
		t.Run(age.String(), func(t *testing.T) {
			n := scheduledContextNode(t, compute.NewMockProvider())
			if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "fern", Owner: "user:alice", Enabled: true, GroupId: "workshop"}, 0); err != nil {
				t.Fatal(err)
			}
			if err := tools.RegisterCommitmentBuiltins(n.builtinsRegistry, tools.CommitmentConfig{Store: n.store, Raft: n.raft, HearthReminders: true}); err != nil {
				t.Fatal(err)
			}
			for _, def := range tools.CommitmentToolDefs() {
				if err := n.toolRegistry.Register(def); err != nil {
					t.Fatal(err)
				}
			}
			engine := policy.NewEngine(n.store, n.log)
			engine.SetDefaults([]types.PolicyRule{{ID: "confirm", Subject: "*", Action: "tool:exec", Resource: "commitment_create", Effect: types.EffectRequireConfirmation}})
			executor := compute.NewExecutor(n.toolRegistry, engine, nil, compute.ExecutorConfig{}, n.log)
			executor.SetBuiltins(n.builtinsRegistry)
			provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "remind", Name: "commitment_create", Arguments: `{"when":"3m","reminder":"Time to stretch."}`}}}, compute.MockResponse{Content: "Set."})
			agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor})
			if err != nil {
				t.Fatal(err)
			}
			started := time.Now().Add(-age).Truncate(time.Millisecond)
			stamp := ulid.MustNew(ulid.Timestamp(started), strings.NewReader(strings.Repeat("x", 16))).String()
			budget, err := compute.NewTurnBudget(compute.BudgetCaps{})
			if err != nil {
				t.Fatal(err)
			}
			req := compute.ProcessMessageRequest{Message: "Remind me in 3 minutes to stretch", TurnID: stamp, Claims: &types.Claims{UserID: "alice"}, Principal: identity.Bot("fern"), BotID: "fern", Bot: &compute.BotProfile{ID: "fern", Owner: "user:alice"}, Channel: "bot", ChannelID: "fern", Budget: budget}
			first, err := agent.RunToolCallLoop(t.Context(), req)
			if err != nil || !first.NeedsConfirmation {
				t.Fatalf("approval: %+v, %v", first, err)
			}
			// Approval keeps the trusted turn ID and survives the actual continuation codec.
			saved, err := compute.DecodeContinuation(compute.EncodeContinuation(&compute.TaskContinuation{Request: req, Messages: first.Messages}), compute.BudgetCaps{})
			if err != nil {
				t.Fatal(err)
			}
			response, err := agent.ResumeFromConfirmation(turn.WithTurnApproval(t.Context(), first.ConfirmationAction, first.ConfirmationResource), req, saved.Messages)
			if err != nil || response.NeedsConfirmation {
				t.Fatalf("resume: %+v, %v", response, err)
			}
			a := &routineAdapter{store: n.store, apply: n.raft.ApplyOrForward}
			svc := console.New(console.Config{Bots: n.botSvc, Routines: a})
			rows, err := svc.RoutineHistory(t.Context(), &types.Claims{UserID: "alice"})
			if err != nil || len(rows) != 1 {
				t.Fatalf("coming up: %+v, %v", rows, err)
			}
			want := started.Add(3 * time.Minute)
			if rows[0].Source != "commitment" || rows[0].NextRun != want.UTC().Format(time.RFC3339Nano) {
				t.Errorf("relative reminder moved at approval: %+v, want %s", rows[0], want)
			}
			if age > 3*time.Minute {
				found := false
				for _, m := range response.Messages {
					if m.Role == "tool" && strings.Contains(m.Content, "The requested time has passed") {
						found = true
					}
				}
				if !found {
					t.Error("late approval did not say the reminder will run now")
				}
			}
			foreign, err := svc.RoutineHistory(t.Context(), &types.Claims{UserID: "bob"})
			if err != nil || len(foreign) != 0 {
				t.Fatalf("foreign reminders: %+v, %v", foreign, err)
			}
			assertReminderFailedHistory(t, n, svc, rows[0].ID)
		})
	}
}

func assertReminderFailedHistory(t *testing.T, n *Node, svc *console.Service, id string) {
	t.Helper()
	var rows []types.RoutineHistory
	var c pb.AgentCommitment
	raw, err := n.store.Get(memory.BucketCommitments, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	// An overdue reminder must fire without rewriting the tool’s original saved due time.
	if c.DueAt.AsTime().After(time.Now()) {
		c.DueAt = timestamppb.New(time.Now().Add(-time.Second))
		raw, err = proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: c.Id, Payload: &pb.LogEntry_Commitment{Commitment: &c}})
		if err != nil {
			t.Fatal(err)
		}
		if result, err := n.raft.ApplyOrForward(t.Context(), raw, time.Second); err != nil || result != nil {
			t.Fatalf("due: %v, %v", result, err)
		}
	}
	handlers := scheduler.NewHandlerRegistry()
	// The actual handler refuses delivery without Hearth, giving a real failed outcome.
	if err := handlers.RegisterCommitment(scheduler.AgentTurnHandlerRef, n.runCommitmentAsAgentTurn); err != nil {
		t.Fatal(err)
	}
	sch, err := scheduler.NewScheduler(scheduler.Config{NodeID: n.cfg.NodeID}, n.raft, handlers)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- sch.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for deadline := time.Now().Add(5 * time.Second); ; {
		rows, err = svc.RoutineHistory(t.Context(), &types.Claims{UserID: "alice"})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 && len(rows[0].History) == 1 && (rows[0].History[0].Outcome == "done" || rows[0].History[0].Outcome == "failed") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reminder never finished: %+v", rows)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if rows[0].NextRun != "" || rows[0].History[0].Outcome != "failed" {
		t.Fatalf("failed delivery shown as done: %+v", rows)
	}
}

// checkReminderNotResent covers a retried delivery and untrusted-exposed text, neither of which may reach the channel.
func checkReminderNotResent(t *testing.T, n *Node, c *pb.AgentCommitment, sink *chatSink) {
	t.Helper()
	if err := n.runCommitmentAsAgentTurn(t.Context(), c); err != nil || sink.count() != 1 {
		t.Fatalf("retried reminder sent %d times: %v", sink.count(), err)
	}
	exposed := &pb.AgentCommitment{Id: ids.New(), Owner: "bot:fern", CreatedFor: "alice", UntrustedExposure: true, Params: c.Params}
	if err := n.runCommitmentAsAgentTurn(t.Context(), exposed); err != nil || sink.count() != 1 {
		t.Fatalf("exposed reminder reached the channel: %d %v", sink.count(), err)
	}
}
