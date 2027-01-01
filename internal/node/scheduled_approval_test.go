package node

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/notify"
	"github.com/jmylchreest/lobslaw/internal/scheduler"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type approvalNoteSink struct {
	mu     sync.Mutex
	bodies []string
}

func (*approvalNoteSink) ChannelType() string { return "telegram" }

func (s *approvalNoteSink) Deliver(_ context.Context, _ string, body string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies = append(s.bodies, body)
	return nil
}

func (s *approvalNoteSink) notes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

func TestCommitmentApprovalOutcomeAndOwnerNote(t *testing.T) {
	provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "effect", Name: "echo", Arguments: `{}`}}})
	n := bootHearthProgressNode(t, provider)
	n.cfg.Gateway.DefaultTimezone = "Asia/Tokyo"
	sink := &approvalNoteSink{}
	n.notifySvc = notify.NewService(prefsByUser{"alice": {UserId: "alice", Channels: []*pb.UserChannelAddress{{Type: "telegram", Address: "42"}}}}, n.log)
	if err := n.notifySvc.RegisterSink(sink); err != nil {
		t.Fatal(err)
	}
	if err := n.scheduler.Handlers().RegisterCommitment(AgentTurnHandlerRef, n.runCommitmentAsAgentTurn); err != nil {
		t.Fatal(err)
	}
	c := &pb.AgentCommitment{Id: ids.New(), Owner: "bot:fern", CreatedFor: "alice", HandlerRef: AgentTurnHandlerRef, Status: "pending", UntrustedExposure: true,
		DueAt:  timestamppb.New(time.Date(2020, 1, 1, 10, 57, 0, 0, time.UTC)),
		Params: map[string]string{"channel": "bot", "chat_id": "fern", "prompt": "Check the page title", "requested_by": "user:alice", turn.ChatScheduleTurnParam: "chat-turn"}}
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: c.Id, Payload: &pb.LogEntry_Commitment{Commitment: c}})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := n.raft.Apply(raw, 5*time.Second); err != nil || result != nil {
		t.Fatalf("seed commitment: %v, %v", result, err)
	}
	n.scheduler.Notify()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := n.store.Get(memory.BucketCommitments, c.Id)
		if err != nil {
			t.Fatal(err)
		}
		if err := proto.Unmarshal(raw, c); err != nil {
			t.Fatal(err)
		}
		if c.Params["last_run_outcome"] == scheduler.OutcomeNeedsApproval {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if c.Status != "done" || c.Params["last_run_outcome"] != scheduler.OutcomeNeedsApproval || c.ClaimedBy != "" {
		t.Fatalf("missing terminal approval outcome: %v", c)
	}
	rows, err := (&routineAdapter{store: n.store}).ScheduleReceipts(t.Context(), "user:alice", "fern")
	if err != nil || len(rows) != 1 || rows[0].Status != scheduler.OutcomeNeedsApproval {
		t.Fatalf("receipt lost approval outcome: %+v, %v", rows, err)
	}
	w := httptest.NewRecorder()
	n.hearth.Serve(w, httptest.NewRequest("GET", "/v1/hearth", nil), "user:alice")
	var snap hearth.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	const note = "Fern's 19:57 reminder didn't run: it needed your approval, and scheduled work can't ask yet."
	if len(snap.Deliveries) != 1 || snap.Deliveries[0].Text != note || snap.Deliveries[0].Bot != "fern" || snap.Deliveries[0].Kind != "reminder" {
		t.Fatalf("missing Hob conversation note: %+v", snap.Deliveries)
	}
	n.scheduler.Notify()
	time.Sleep(150 * time.Millisecond)
	if got := sink.notes(); len(got) != 1 || got[0] != note || provider.CallCount() != 1 {
		t.Fatalf("owner note missing or run repeated: notes=%v calls=%d", got, provider.CallCount())
	}
}

func TestUserScheduleApprovalSendsOwnerNote(t *testing.T) {
	provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "effect", Name: "echo", Arguments: `{}`}}})
	n := bootHearthProgressNode(t, provider)
	n.cfg.Gateway.DefaultTimezone = "Asia/Tokyo"
	sink := &approvalNoteSink{}
	n.notifySvc = notify.NewService(prefsByUser{"alice": {UserId: "alice", Channels: []*pb.UserChannelAddress{{Type: "telegram", Address: "42"}}}}, n.log)
	if err := n.notifySvc.RegisterSink(sink); err != nil {
		t.Fatal(err)
	}
	err := n.runTaskAsAgentTurn(t.Context(), &pb.ScheduledTaskRecord{Id: "user-task", Owner: "user:alice", NextRun: timestamppb.New(time.Date(2020, 1, 1, 10, 57, 0, 0, time.UTC)), Params: map[string]string{"prompt": "check"}})
	if !errors.Is(err, scheduler.ErrNeedsApproval) || provider.CallCount() != 1 {
		t.Fatalf("expected a single blocked turn: err=%v calls=%d", err, provider.CallCount())
	}
	const note = "Your 19:57 scheduled task didn't run: it needed your approval, and scheduled work can't ask yet."
	if got := sink.notes(); len(got) != 1 || got[0] != note {
		t.Fatalf("missing owner note: %v", got)
	}
}
