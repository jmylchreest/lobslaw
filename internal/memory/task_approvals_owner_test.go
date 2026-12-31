package memory

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const ownerArguments = `{ "api_key":"hidden-value", "level":1.0 }`

// pauseForOwner saves a call for approval, with its transcript.
func pauseForOwner(t *testing.T, s *TaskApprovalStore, params map[string]string, resource, summary string) *pb.TaskApprovalRecord {
	t.Helper()
	r := createTask(t, s, "")
	paused, err := s.PauseTaskApproval(t.Context(), &pb.PauseTaskApprovalRequest{
		Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision, ClaimToken: r.ClaimedBy, TurnId: "turn",
		Operation: &pb.TaskOperation{CallId: "call", ToolName: "shell_command", Action: "shell:exec", Resource: resource, Summary: summary},
		Continuation: &pb.Continuation{Messages: []*pb.SessionMessage{
			{Role: "assistant", ToolCalls: []*pb.SessionToolCall{{Id: "call", Name: "shell_command", Arguments: ownerArguments}}},
			{Role: "tool", PreparedToolCall: &pb.PreparedToolCall{CallId: "call", ToolName: "shell_command", TurnId: "turn", Params: params}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return paused.Record
}

func TestOwnerViewCoversEverythingDecidedOn(t *testing.T) {
	const plain, secret, shown = "list files | sort", "TOKEN=hidden-value; list files", "TOKEN=[REDACTED]; list files"
	s := taskStore(t)
	for _, tc := range []struct {
		name                       string
		command, resource, summary string
		hidden                     bool
	}{
		{"nothing hidden", plain, plain, plain, false},
		{"parameter", secret, plain, plain, true},
		{"resource", plain, secret, plain, true},
		{"summary", plain, plain, secret, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paused := pauseForOwner(t, s, map[string]string{"command": tc.command}, tc.resource, tc.summary)
			got, err := s.GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner})
			if err != nil {
				t.Fatal(err)
			}
			listed, err := s.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: paused.Owner})
			if err != nil {
				t.Fatal(err)
			}
			views := map[string]*pb.TaskApprovalRecord{"paused": paused, "read": got.Record}
			for _, r := range listed.Records {
				if r.Id == paused.Id {
					views["listed"] = r
				}
			}
			if len(views) != 3 {
				t.Fatal("task is not listed")
			}
			want := strings.NewReplacer(secret, shown)
			for name, view := range views {
				op := view.Operation
				if op.Parameters["command"] != want.Replace(tc.command) || op.Resource != want.Replace(tc.resource) || op.Summary != want.Replace(tc.summary) || op.HasHiddenParts != tc.hidden {
					t.Errorf("%s: operation: %v", name, op)
				}
				if arguments := view.Transcript[0].ToolCalls[0].Arguments; arguments != ownerArguments {
					t.Errorf("%s: transcript changed: %s", name, arguments)
				}
			}
		})
	}
}

func TestOwnerViewLeavesTheSavedCallExact(t *testing.T) {
	s := taskStore(t)
	secret := hiddenFixture("value")
	command := "TOKEN=" + secret + " list"
	params := map[string]string{"command": command, "api_key": secret}
	paused := pauseForOwner(t, s, params, command, "Run "+command)
	before, err := s.store.Get(BucketTaskApprovals, paused.Id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: paused.Owner}); err != nil {
		t.Fatal(err)
	}
	after, err := s.store.Get(BucketTaskApprovals, paused.Id)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("reading the request changed the saved record")
	}
	decided, err := s.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Revision: paused.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE})
	if err != nil {
		t.Fatal(err)
	}
	claimed := claimApprovalTask(t, s, decided.Record)
	call := claimed.Continuation.Messages[0].ToolCalls[0]
	prepared := claimed.Continuation.Messages[1].PreparedToolCall
	if call.Arguments != ownerArguments || claimed.Operation.Resource != command {
		t.Errorf("saved call changed: %s, %s", call.Arguments, claimed.Operation.Resource)
	}
	if !proto.Equal(prepared, &pb.PreparedToolCall{CallId: "call", ToolName: "shell_command", TurnId: "turn", Params: params}) {
		t.Errorf("saved parameters changed: %v", prepared)
	}
	want, err := turn.PreparedFingerprint(prepared)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.Operation.PreparedFingerprint != want {
		t.Error("approval no longer matches the saved call")
	}
}

func TestOwnerViewCorrectsOlderRecords(t *testing.T) {
	s := taskStore(t)
	paused := pauseForOwner(t, s, map[string]string{"command": "TOKEN=hidden-value; list files"}, "shell_command", "Run a command")
	saved, err := s.store.loadStoredTask(paused.Id)
	if err != nil {
		t.Fatal(err)
	}
	// Earlier versions saved the shortened text and no report.
	saved.Operation.Parameters = map[string]string{"command": "[REDACTED]"}
	saved.Operation.HasHiddenParts = false
	view := taskMetadata(saved)
	if !view.Operation.HasHiddenParts || view.Operation.Parameters["command"] != "TOKEN=[REDACTED]; list files" {
		t.Fatalf("older record shown as %v", view.Operation)
	}
}

func TestTaskListCountsTheOwnerView(t *testing.T) {
	s := taskStore(t)
	const records = 6
	for i := range records {
		raw, err := proto.Marshal(&pb.TaskApprovalRecord{
			Id: fmt.Sprintf("task-%d", i), Owner: "user:alice", State: pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING, ExpiresAt: timestamppb.New(s.now().Add(time.Hour)),
			Operation:  &pb.TaskOperation{Summary: strings.Repeat("pwd=a;", 10<<10)},
			Transcript: []*pb.SessionMessage{{Role: "tool", Content: strings.Repeat("x", (types.MaxTaskApprovalResponseBytes-3<<18)/records)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store.Put(BucketTaskApprovals, fmt.Sprintf("task-%d", i), raw); err != nil {
			t.Fatal(err)
		}
	}
	after, seen := "", 0
	for pages := 1; ; pages++ {
		page, err := s.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: "user:alice", AfterId: after})
		if err != nil {
			t.Fatal(err)
		}
		if size := proto.Size(page); size > types.MaxTaskApprovalResponseBytes {
			t.Fatalf("page %d is %d bytes, over the limit of %d", pages, size, types.MaxTaskApprovalResponseBytes)
		}
		seen += len(page.Records)
		if after = page.NextAfterId; after == "" {
			if seen != records || pages != 2 {
				t.Fatalf("saw %d tasks on %d pages, want %d on 2", seen, pages, records)
			}
			return
		}
	}
}
