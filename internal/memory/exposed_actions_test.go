package memory

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestExposedActionsContractWrites(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 8)
	entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "research", Payload: &pb.LogEntry_Bot{Bot: &pb.BotRecord{Id: "research", Owner: "user:alice", ExposedActions: "deny"}}}
	for _, active := range []uint32{8, 9} {
		if active == 9 {
			activateProvenanceContract(t, svc, 9)
		}
		if err := validateContractEntry(entry, dataformat.ContractState{Active: active}); (err == nil) != (active == 9) {
			t.Fatalf("strict contract-%d validation: %v", active, err)
		}
		raw, err := proto.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		prepared, err := svc.store.prepareWorkAudience(raw)
		if err != nil {
			t.Fatal(err)
		}
		var got pb.LogEntry
		if err := proto.Unmarshal(prepared, &got); err != nil {
			t.Fatal(err)
		}
		want := ""
		if active == 9 {
			want = "deny"
		}
		if got.GetBot().ExposedActions != want {
			t.Fatalf("contract %d did not clear unsupported field: %v", active, &got)
		}
		if err := svc.applyEntry(t.Context(), entry); err != nil {
			t.Fatal(err)
		}
		stored, err := NewBotService(svc.raft, svc.store).Get(t.Context(), "research")
		if err != nil {
			t.Fatal(err)
		}
		if stored.ExposedActions != want {
			t.Fatalf("contract %d persisted %q, want %q", active, stored.ExposedActions, want)
		}
	}
	if step, _ := (dataformat.ContractState{Active: 8}).AutomaticStep(); step.Target != 0 {
		t.Fatal("contract 9 must be manual")
	}
}

func TestExposedActionsValidationWarnsUnknown(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	rec := &pb.BotRecord{Id: "research", ExposedActions: "typo"}
	if err := validateBot(rec); err != nil {
		t.Fatalf("unknown must fall back to approve: %v", err)
	}
	if !strings.Contains(logs.String(), "unknown exposed_actions; using approve") {
		t.Fatal("unknown setting was not warned about")
	}
}
