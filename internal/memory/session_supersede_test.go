package memory

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestSessionSupersedeUsesAppendEntryAndSurvivesRestart(t *testing.T) {
	node, fsm := newTestRaft(t)
	store := fsm.Store()
	path, key := store.loadDB().Path(), store.key
	svc := NewSessionService(node, store, SessionConfig{})
	ctx := t.Context()
	ref := SessionRef{Channel: "telegram", ChannelID: "1", UserID: "alice"}
	other := SessionRef{Channel: "telegram", ChannelID: "10", UserID: "alice"}
	original := []TranscriptMessage{userMsg("original"), {Role: "assistant", ToolCalls: []TranscriptToolCall{{ID: "call", Name: "send_email", Arguments: `{}`}}}, {Role: "tool", ToolCallID: "call", Content: "sent"}, assistantMsg("original answer")}
	for _, target := range []SessionRef{ref, other} {
		if _, err := svc.Append(ctx, target, "tg-7", original); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Append(ctx, ref, "tg-8", []TranscriptMessage{userMsg("keep"), assistantMsg("keep answer")}); err != nil {
		t.Fatal(err)
	}
	if err := putTestSummary(t, svc, ref, "original in summary", 4, turn.ProvenanceClean, false); err != nil {
		t.Fatal(err)
	}
	for _, corrected := range []string{"first edit", "corrected"} {
		if _, err := svc.Supersede(ctx, ref, "tg-7", []TranscriptMessage{userMsg(corrected), assistantMsg("new answer")}); err != nil {
			t.Fatal(err)
		}
	}
	var entry lobslawv1.LogEntry
	var last raft.Log
	if err := node.logStore.GetLog(node.Raft.LastIndex(), &last); err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(last.Data, &entry); err != nil {
		t.Fatal(err)
	}
	appendEntry := entry.GetSessionAppend()
	if appendEntry == nil || len(appendEntry.EvictKeys) != 2 || len(appendEntry.Messages) != 2 {
		t.Fatalf("replacement was not one existing append entry: %v", &entry)
	}
	want := []TranscriptMessage{
		{Seq: 5, TurnID: "tg-8", Role: "user", Content: "keep"},
		{Seq: 6, TurnID: "tg-8", Role: "assistant", Content: "keep answer"},
		{Seq: 9, TurnID: "tg-7", Role: "user", Content: "corrected", ConnectorProvenance: turn.ProvenanceClean},
		{Seq: 10, TurnID: "tg-7", Role: "assistant", Content: "new answer", ConnectorProvenance: turn.ProvenanceClean},
	}
	assertTranscript := func(service *SessionService) {
		t.Helper()
		got, err := service.Load(ctx, ref)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("transcript = %+v, err = %v", got, err)
		}
		transcript, err := service.LoadTranscript(ctx, ref)
		if err != nil || transcript.Summary != "" || !reflect.DeepEqual(transcript.Messages, want) {
			t.Fatalf("stale summary: %+v, %v", transcript, err)
		}
		neighbour, err := service.Load(ctx, other)
		if err != nil || len(neighbour) != 4 || neighbour[0].Content != "original" {
			t.Fatalf("neighbouring session changed: %+v, %v", neighbour, err)
		}
	}
	assertTranscript(svc)
	if err := node.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	_, transport := raft.NewInmemTransport("test-node")
	restarted, err := NewRaft(RaftConfig{NodeID: "test-node", LocalAddr: "test-node", DataDir: filepath.Dir(path), Transport: transport}, NewFSM(reopened))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restarted.Shutdown() }()
	if err := restarted.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Raft.Barrier(5 * time.Second).Error(); err != nil {
		t.Fatal(err)
	}
	assertTranscript(NewSessionService(restarted, reopened, SessionConfig{}))
}

func TestSessionSupersedeRequiresTurnAndLeader(t *testing.T) {
	svc := testSessionService(t, 0)
	ref := SessionRef{Channel: "telegram", ChannelID: "1"}
	if _, err := svc.Supersede(t.Context(), ref, "", []TranscriptMessage{userMsg("edit")}); err == nil {
		t.Fatal("empty turn id accepted")
	}
	readOnly := NewSessionService(nil, svc.store, SessionConfig{})
	if _, err := readOnly.Supersede(context.Background(), ref, "tg-1", []TranscriptMessage{userMsg("edit")}); !errors.Is(err, ErrNotLeader) {
		t.Fatalf("without raft: %v", err)
	}
}

func TestSessionSupersedeClearsSummaryOfAlreadyTrimmedTurn(t *testing.T) {
	svc := testSessionService(t, 2)
	ref := SessionRef{Channel: "telegram", ChannelID: "1"}
	ctx := t.Context()
	if _, err := svc.Append(ctx, ref, "tg-7", []TranscriptMessage{userMsg("original"), assistantMsg("old answer")}); err != nil {
		t.Fatal(err)
	}
	if err := putTestSummary(t, svc, ref, "original question and answer", 2, turn.ProvenanceClean, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Append(ctx, ref, "tg-8", []TranscriptMessage{userMsg("unrelated"), assistantMsg("unrelated answer")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Supersede(ctx, ref, "tg-7", []TranscriptMessage{userMsg("corrected"), assistantMsg("new answer")}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.LoadTranscript(ctx, ref)
	if err != nil || got.Summary != "" || len(got.Messages) != 4 || got.Messages[0].Content != "unrelated" || got.Messages[2].Content != "corrected" {
		t.Fatalf("trimmed original survived in summary: %+v, %v", got, err)
	}
}

// Editing a turn after the summarised range keeps the summary of everything older.
func TestSessionSupersedeKeepsSummaryOfEarlierTurns(t *testing.T) {
	svc := testSessionService(t, 10)
	ref := SessionRef{Channel: "telegram", ChannelID: "1"}
	ctx := t.Context()
	for _, turnID := range []string{"tg-7", "tg-8"} {
		if _, err := svc.Append(ctx, ref, turnID, []TranscriptMessage{userMsg(turnID), assistantMsg(turnID + " answer")}); err != nil {
			t.Fatal(err)
		}
	}
	if err := putTestSummary(t, svc, ref, "tg-7 summarised", 2, turn.ProvenanceClean, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Supersede(ctx, ref, "tg-8", []TranscriptMessage{userMsg("corrected"), assistantMsg("new answer")}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.LoadTranscript(ctx, ref)
	if err != nil || got.Summary != "tg-7 summarised" {
		t.Fatalf("summary of earlier turns = %+v, %v; want it kept", got, err)
	}
}
