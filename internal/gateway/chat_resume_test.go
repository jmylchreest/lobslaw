package gateway

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// resumeRecorder records which runner method a turn reached, with the
// request and prior messages it was given.
type resumeRecorder struct {
	runs    int
	resumes int
	request turn.Request
	prior   []turn.Message
}

func (r *resumeRecorder) Run(_ context.Context, request turn.Request) (*turn.Response, error) {
	r.runs++
	r.request = request
	return &turn.Response{Reply: "fresh reply"}, nil
}

func (r *resumeRecorder) Resume(_ context.Context, request turn.Request, prior []turn.Message) (*turn.Response, error) {
	r.resumes++
	r.request, r.prior = request, prior
	return &turn.Response{Reply: "resumed reply"}, nil
}

func TestRunOrResumeWithoutCheckpointStartsFresh(t *testing.T) {
	t.Parallel()
	runner := &resumeRecorder{}
	s := &Server{runner: runner}
	got, err := s.runOrResume(t.Context(), turn.Request{Message: "hello"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runner.runs != 1 || runner.resumes != 0 {
		t.Fatalf("fresh turn ran %d time(s), resumed %d time(s), want one Run and no Resume", runner.runs, runner.resumes)
	}
	if runner.prior != nil {
		t.Fatalf("Run received prior messages %v, want none", runner.prior)
	}
	if got.Reply != "fresh reply" || runner.request.Message != "hello" {
		t.Fatalf("fresh turn altered: reply %q, request %+v", got.Reply, runner.request)
	}
	if runner.request.CheckpointResume {
		t.Fatal("a fresh turn must not be marked as resuming a checkpoint")
	}
}

func TestRunOrResumeWithCheckpointResumesSavedTurn(t *testing.T) {
	t.Parallel()
	runner := &resumeRecorder{}
	s := &Server{runner: runner}
	savedMessages := []turn.Message{{Role: "assistant", Content: "halfway through the answer"}}
	saved := &turn.Continuation{
		Request: turn.Request{
			Spent:               turn.BudgetState{SpendUSD: 0.125, ToolCalls: 2},
			UntrustedExposure:   true,
			ConnectorProvenance: turn.ProvenanceDerived,
		},
		Messages: savedMessages,
	}
	got, err := s.runOrResume(t.Context(), turn.Request{Message: "continued"}, saved)
	if err != nil {
		t.Fatal(err)
	}
	if runner.resumes != 1 || runner.runs != 0 {
		t.Fatalf("resumed turn ran %d time(s), resumed %d time(s), want one Resume and no Run", runner.runs, runner.resumes)
	}
	if got.Reply != "resumed reply" {
		t.Fatalf("resume returned %q, want the resumed reply", got.Reply)
	}
	if !reflect.DeepEqual(runner.prior, savedMessages) {
		t.Fatalf("Resume prior = %v, want exactly the saved messages %v", runner.prior, savedMessages)
	}
	// The saved spend arrives on the request, and the fresh request's own
	// fields survive the copy.
	if runner.request.Spent != saved.Request.Spent {
		t.Fatalf("saved spend not carried: got %+v, want %+v", runner.request.Spent, saved.Request.Spent)
	}
	if runner.request.Message != "continued" {
		t.Fatalf("fresh request overwritten: message %q, want %q", runner.request.Message, "continued")
	}
	// A checkpoint resume is not an approval: it keeps the checkpoint's risk flags.
	if !runner.request.CheckpointResume {
		t.Fatal("checkpoint resume did not mark the request as a checkpoint resume")
	}
	if !runner.request.UntrustedExposure {
		t.Fatal("saved untrusted exposure not carried onto the resumed request")
	}
	if runner.request.ConnectorProvenance != turn.ProvenanceDerived {
		t.Fatalf("saved provenance not carried: got %v, want %v", runner.request.ConnectorProvenance, turn.ProvenanceDerived)
	}
}

func TestRunOrResumeRestrictionsOnlyNarrow(t *testing.T) {
	t.Parallel()
	savedRestrictions := &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"read"}}}, Flagged: true}
	freshRestrictions := &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"write"}}}}
	for _, tc := range []struct {
		name  string
		fresh *pb.WorkRestrictions
		want  *pb.WorkRestrictions
	}{
		{"saved survives an unrestricted fresh request", nil, savedRestrictions},
		{"both set combine to the narrowest", freshRestrictions, turn.CombineRestrictions(savedRestrictions, freshRestrictions)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner := &resumeRecorder{}
			s := &Server{runner: runner}
			saved := &turn.Continuation{Request: turn.Request{WorkRestrictions: savedRestrictions}}
			if _, err := s.runOrResume(t.Context(), turn.Request{WorkRestrictions: tc.fresh}, saved); err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(runner.request.WorkRestrictions, tc.want) {
				t.Fatalf("restrictions = %v, want %v", runner.request.WorkRestrictions, tc.want)
			}
		})
	}
}

func TestResumedBotTaskMessageStillResumes(t *testing.T) {
	t.Parallel()
	runner := &resumeRecorder{}
	taskStarted := false
	s := NewServer(RESTConfig{
		Bots:          &memBots{recs: map[string]*pb.BotRecord{"fern": {Id: "fern", Owner: "user:alice", Enabled: true}}},
		QueueMode:     QueueDebounce,
		QueueDebounce: time.Millisecond,
		StartBotTask: func(context.Context, turn.Request) (*pb.TaskApprovalRecord, error) {
			taskStarted = true
			return &pb.TaskApprovalRecord{Id: "task-1", State: pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING}, nil
		},
	}, runner)
	var events []string
	emit := func(name string, _ proto.Message) { events = append(events, name) }
	saved := &turn.Continuation{
		Request:  turn.Request{Spent: turn.BudgetState{SpendUSD: 0.125, ToolCalls: 2}},
		Messages: []turn.Message{{Role: "assistant", Content: "halfway through the answer"}},
	}
	err := s.runBotChat(t.Context(), &types.Claims{UserID: "alice"}, "fern", "/task finish the report", "", botChatJob{}, nil, func() (chatEmitter, error) { return emit, nil }, saved)
	if err != nil {
		t.Fatal(err)
	}
	if taskStarted {
		t.Fatal("a resumed /task turn started a durable task instead of resuming the conversation")
	}
	if runner.resumes != 1 || runner.runs != 0 {
		t.Fatalf("resumed bot turn ran %d time(s), resumed %d time(s), want one Resume and no Run", runner.runs, runner.resumes)
	}
	if runner.request.Spent != saved.Request.Spent {
		t.Fatalf("saved spend not carried: got %+v, want %+v", runner.request.Spent, saved.Request.Spent)
	}
	if !slices.Contains(events, "reply") {
		t.Fatalf("resumed turn never replied: events %v", events)
	}
}

func TestExplicitBotTaskNeverSeesTheChatCheckpointSink(t *testing.T) {
	t.Parallel()
	sinkSeen := true
	s := NewServer(RESTConfig{
		Bots: &memBots{recs: map[string]*pb.BotRecord{"fern": {Id: "fern", Owner: "user:alice", Enabled: true}}},
		StartBotTask: func(ctx context.Context, _ turn.Request) (*pb.TaskApprovalRecord, error) {
			_, sink := turn.TakeCheckpointSink(ctx)
			sinkSeen = sink != nil
			return &pb.TaskApprovalRecord{Id: "task-1", State: pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING}, nil
		},
	}, &resumeRecorder{})
	ctx := turn.WithCheckpointSink(t.Context(), func(*pb.Continuation) error { return nil })
	emit := func(string, proto.Message) {}
	if err := s.runBotChat(ctx, &types.Claims{UserID: "alice"}, "fern", "/task finish the report", "", botChatJob{}, nil, func() (chatEmitter, error) { return emit, nil }, nil); err != nil {
		t.Fatal(err)
	}
	if sinkSeen {
		t.Fatal("a delegated task could save into the chat turn's checkpoint")
	}
}
