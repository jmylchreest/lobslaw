package node

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestConnectorProvenanceDurableTaskAndInbox(t *testing.T) {
	for _, connector := range []bool{false, true} {
		t.Run(map[bool]string{false: "clean", true: "connector"}[connector], func(t *testing.T) {
			key, err := crypto.GenerateKey()
			if err != nil {
				t.Fatal(err)
			}
			store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			_, transport := raft.NewInmemTransport("provenance")
			n := &Node{cfg: Config{NodeID: "provenance"}, log: slog.New(slog.DiscardHandler), store: store}
			n.raft, err = memory.NewRaft(memory.RaftConfig{NodeID: "provenance", LocalAddr: "provenance", DataDir: t.TempDir(), Bootstrap: true, Transport: transport, Logger: n.log}, memory.NewFSM(store))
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
			memorytest.ActivateContracts(t, n.raft, dataformat.StateVersion)
			n.botSvc = memory.NewBotService(n.raft, store)
			n.inboxSvc = memory.NewInboxService(n.raft, store, 0)
			backend, err := memory.NewTaskApprovalStore(n.raft, store)
			if err != nil {
				t.Fatal(err)
			}
			n.taskApprovals = &taskApprovalServer{n: n, store: backend}
			if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
				t.Fatal(err)
			}
			reg, builtins := tools.NewRegistry(), tools.NewBuiltins()
			if err := reg.Register(&types.ToolDef{Name: "github_file", Path: compute.BuiltinScheme + "github_file", RiskTier: types.RiskReversible}); err != nil {
				t.Fatal(err)
			}
			if err := builtins.Register("github_file", func(context.Context, map[string]string) ([]byte, int, error) {
				return []byte("private repository content"), 0, nil
			}); err != nil {
				t.Fatal(err)
			}
			engine := policy.NewEngine(store, n.log)
			engine.SetDefaults([]types.PolicyRule{{ID: "allow", Subject: "*", Action: "*", Resource: "*", Effect: types.EffectAllow}})
			executor := compute.NewExecutor(reg, engine, nil, compute.ExecutorConfig{}, n.log)
			executor.SetBuiltins(builtins)
			responses := []compute.MockResponse{{Content: "delegated answer"}}
			want := turn.ProvenanceClean
			if connector {
				responses = append([]compute.MockResponse{{ToolCalls: []compute.ToolCall{{ID: "read", Name: "github_file", Arguments: `{}`}}}}, responses...)
				want = turn.ProvenanceDerived
			}
			n.agent, err = compute.NewAgent(compute.AgentConfig{Provider: compute.NewMockProvider(responses...), Registry: reg, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
			if err != nil {
				t.Fatal(err)
			}
			task, err := n.startBotChatTask(t.Context(), turn.Request{UntrustedExposure: true, ConnectorProvenance: turn.ProvenanceClean, BotID: "worker", Channel: "bot", ChannelID: "worker", Message: "read the source", Principal: identity.Bot("worker"), Claims: &types.Claims{UserID: "alice"}})
			if err != nil {
				t.Fatal(err)
			}
			items, err := n.inboxSvc.List(t.Context(), "worker", memory.InboxFilter{})
			if err != nil || len(items) != 1 {
				t.Fatalf("inbox: %v %v", items, err)
			}
			if !task.UntrustedExposure || !items[0].UntrustedExposure || task.ConnectorProvenance != want || items[0].ConnectorProvenance != want || task.Transcript[len(task.Transcript)-1].ConnectorProvenance != want {
				t.Fatalf("task or result lost provenance: %v / %v", task, items[0])
			}
			checkCompactedProvenance(t, n, task, want)
		})
	}
}

func checkCompactedProvenance(t *testing.T, n *Node, task *pb.TaskApprovalRecord, want pb.ConnectorProvenance) {
	t.Helper()
	sessions := memory.NewSessionService(n.raft, n.store, memory.SessionConfig{})
	ref := memory.SessionRef{Channel: "rest", ChannelID: "compaction", UserID: "alice"}
	messages := make([]memory.TranscriptMessage, 0, len(task.Transcript))
	for _, m := range task.Transcript {
		messages = append(messages, memory.TranscriptMessage{Role: m.Role, Content: m.Content, UntrustedExposure: m.UntrustedExposure, ConnectorProvenance: m.ConnectorProvenance, ToolCalls: toTranscriptToolCalls(turn.MessageFromProto(m).ToolCalls)})
	}
	if _, err := sessions.Append(t.Context(), ref, "task", messages); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.Append(t.Context(), ref, "tail", []memory.TranscriptMessage{
		{Role: "user", Content: "next turn", ConnectorProvenance: turn.ProvenanceClean},
	}); err != nil {
		t.Fatal(err)
	}
	adapter := &sessionSummaryAdapter{inner: sessions}
	summariser := compute.NewLLMSummarizer(compute.NewMockProvider(compute.MockResponse{Content: "stored summary"}), "", compute.SummarizerConfig{})
	compactor := compute.NewCompactor(adapter, summariser, compute.CompactorConfig{KeepMessages: 1, TriggerTokens: 1})
	sessionKey := turn.SessionKey{Channel: ref.Channel, ChannelID: ref.ChannelID}
	if ran, err := compactor.MaybeCompact(t.Context(), sessionKey); err != nil || !ran {
		t.Fatalf("compaction ran=%v: %v", ran, err)
	}
	record, _, err := adapter.Pending(t.Context(), sessionKey)
	if err != nil || record.GetSummary() != "stored summary" || record.GetConnectorProvenance() != want ||
		record.GetUntrustedExposure() != task.UntrustedExposure || record.GetSummaryThroughSeq() == 0 {
		t.Fatalf("wrong compacted session metadata: %v, %v", record, err)
	}
	summary, provenance := record.Summary, record.ConnectorProvenance
	ingester, err := memory.NewEpisodicIngester(n.raft, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ingester.IngestTurn(t.Context(), memory.EpisodicTurn{Owner: "user:alice", AssistReply: summary, ConnectorProvenance: provenance}); err != nil {
		t.Fatal(err)
	}
	learned := 0
	if err := n.store.ForEach(memory.BucketEpisodicRecords, func(string, []byte) error { learned++; return nil }); err != nil {
		t.Fatal(err)
	}
	if (learned == 1) != (want != turn.ProvenanceDerived) {
		t.Fatalf("learned %d summaries for provenance %v", learned, provenance)
	}
}
