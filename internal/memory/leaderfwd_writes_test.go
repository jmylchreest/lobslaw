package memory_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/audit"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/plan"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/sharing"
	"github.com/jmylchreest/lobslaw/internal/storage"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestFollowerRequestWrites(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping multi-node integration in short mode")
	}
	c := newForwardingCluster(t)
	follower, leader := c.follower(t), c.leader(t)
	builtins := tools.NewBuiltins()
	requireWrite(t, tools.RegisterScheduleBuiltins(builtins, tools.ScheduleConfig{Raft: follower.raft, Store: follower.store}))
	requireWrite(t, tools.RegisterCommitmentBuiltins(builtins, tools.CommitmentConfig{Raft: follower.raft, Store: follower.store}))
	requireWrite(t, tools.RegisterResearchBuiltins(builtins, tools.ResearchConfig{Raft: follower.raft}))
	requireWrite(t, tools.RegisterWatchBuiltins(builtins, tools.WatchConfig{
		Raft: follower.raft, Store: follower.store, Active: follower.store.WatchStateActive,
		Reachable: func(context.Context, string, string, string) error { return nil },
	}))
	baseCtx := turn.WithIdentity(t.Context(), turn.Identity{
		UserID: "alice", Principal: identity.User("alice"), Channel: "rest", ChannelID: "alice",
	})
	runTool := func(t *testing.T, ctx context.Context, name string, args map[string]string) string {
		t.Helper()
		fn, ok := builtins.Get(name)
		if !ok {
			t.Fatalf("missing tool %s", name)
		}
		raw, code, err := fn(ctx, args)
		if code != 0 || err != nil {
			t.Fatalf("%s: exit %d, error %v, output %s", name, code, err, raw)
		}
		var result struct{ ID string }
		requireWrite(t, json.Unmarshal(raw, &result))
		return result.ID
	}

	for _, tc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"schedule create/update/delete", func(t *testing.T) {
			id := runTool(t, baseCtx, "schedule_create", map[string]string{"name": "routine", "when": "0 9 * * *", "prompt": "check updates"})
			rec := new(pb.ScheduledTaskRecord)
			readForwarded(t, leader, memory.BucketScheduledTasks, id, rec)
			if !rec.Enabled || rec.Name != "routine" {
				t.Fatalf("created schedule = %v", rec)
			}
			waitForReplica(t, follower, memory.BucketScheduledTasks, id, rec)
			runTool(t, baseCtx, "schedule_update", map[string]string{"id": id, "enabled": "false"})
			readForwarded(t, leader, memory.BucketScheduledTasks, id, rec)
			if rec.Enabled || rec.Revision < 2 {
				t.Fatalf("updated schedule = %v", rec)
			}
			waitForReplica(t, follower, memory.BucketScheduledTasks, id, rec)
			runTool(t, baseCtx, "schedule_delete", map[string]string{"id": id})
			requireDeleted(t, leader, memory.BucketScheduledTasks, id)
		}},
		{"audit append", func(t *testing.T) {
			sink, err := audit.NewRaftSink(audit.RaftConfig{Raft: follower.raft, Store: follower.store})
			requireWrite(t, err)
			requireWrite(t, sink.Append(t.Context(), types.AuditEntry{
				ID: "follower-audit", ActorScope: "user:alice", Action: "test.write", Timestamp: time.Now(),
			}))
			rec := new(pb.AuditEntry)
			readForwarded(t, leader, memory.BucketAuditEntries, "follower-audit", rec)
			if rec.GetAction() != "test.write" {
				t.Fatalf("audit entry = %v", rec)
			}
		}},
		{"commitment create/cancel", func(t *testing.T) {
			id := runTool(t, baseCtx, "commitment_create", map[string]string{"when": "1h", "prompt": "check notes"})
			rec := new(pb.AgentCommitment)
			readForwarded(t, leader, memory.BucketCommitments, id, rec)
			if rec.Owner != "user:alice" {
				t.Fatalf("commitment = %v", rec)
			}
			waitForReplica(t, follower, memory.BucketCommitments, id, rec)
			runTool(t, baseCtx, "commitment_cancel", map[string]string{"id": id})
			requireDeleted(t, leader, memory.BucketCommitments, id)
		}},
		{"chat commitment cancellation", func(t *testing.T) {
			ctx := turn.WithIdentity(t.Context(), turn.Identity{
				UserID: "alice", Principal: identity.User("alice"), Channel: "bot", ChannelID: "fern",
				BotID: "fern", BotOwner: identity.User("alice"), TurnID: "01ARZ3NDEKTSV4RRFFQ69G5FAV",
			})
			id := runTool(t, ctx, "commitment_create", map[string]string{"when": "1h", "prompt": "check notes"})
			rec := new(pb.AgentCommitment)
			readForwarded(t, leader, memory.BucketCommitments, id, rec)
			waitForReplica(t, follower, memory.BucketCommitments, id, rec)
			runTool(t, ctx, "commitment_cancel", map[string]string{"id": id})
			readForwarded(t, leader, memory.BucketCommitments, id, rec)
			if rec.Status != "cancelled" {
				t.Fatalf("cancelled chat commitment = %v", rec)
			}
		}},
		{"research start", func(t *testing.T) {
			id := runTool(t, baseCtx, "research_start", map[string]string{"question": "What changed?"})
			rec := new(pb.AgentCommitment)
			readForwarded(t, leader, memory.BucketCommitments, id, rec)
			if rec.Params["question"] != "What changed?" {
				t.Fatalf("research commitment = %v", rec)
			}
		}},
		{"policy add", func(t *testing.T) {
			rule := &pb.PolicyRule{Id: "follower-rule", Subject: "*", Action: "test.write", Resource: "*", Effect: "deny"}
			_, err := policy.NewService(follower.raft).AddRule(t.Context(), &pb.AddRuleRequest{Rule: rule})
			requireWrite(t, err)
			got, err := policy.NewService(leader.raft).GetRule(rule.Id)
			requireWrite(t, err)
			if got.Action != rule.Action || got.Effect != rule.Effect {
				t.Fatalf("stored rule = %v", got)
			}
		}},
		{"plan add/cancel", func(t *testing.T) {
			svc := plan.NewService(follower.raft, 0)
			resp, err := svc.AddCommitment(t.Context(), &pb.AddCommitmentRequest{Commitment: &pb.AgentCommitment{
				Id: "follower-plan", Owner: "user:alice", DueAt: timestamppb.New(time.Now().Add(time.Hour)),
			}})
			requireWrite(t, err)
			rec := new(pb.AgentCommitment)
			readForwarded(t, leader, memory.BucketCommitments, resp.Id, rec)
			waitForReplica(t, follower, memory.BucketCommitments, resp.Id, rec)
			_, err = svc.CancelCommitment(t.Context(), &pb.CancelCommitmentRequest{Id: resp.Id})
			requireWrite(t, err)
			readForwarded(t, leader, memory.BucketCommitments, resp.Id, rec)
			if rec.Status != "cancelled" {
				t.Fatalf("cancelled plan step = %v", rec)
			}
		}},
		{"storage add/remove", func(t *testing.T) {
			svc, err := storage.NewService(storage.ServiceConfig{
				Raft: follower.raft, Store: follower.store, Manager: storage.NewManager(),
				Factories: map[string]storage.BackendFactory{"test": func(*pb.StorageMount) (storage.Mount, error) {
					return nil, errors.New("unexpected mount reconciliation")
				}},
			})
			requireWrite(t, err)
			_, err = svc.AddMount(t.Context(), &pb.AddMountRequest{Mount: &pb.StorageMount{Label: "follower-mount", Type: "test"}})
			requireWrite(t, err)
			rec := new(pb.StorageMount)
			readForwarded(t, leader, memory.BucketStorageMounts, "follower-mount", rec)
			waitForReplica(t, follower, memory.BucketStorageMounts, "follower-mount", rec)
			_, err = svc.RemoveMount(t.Context(), &pb.RemoveMountRequest{Label: "follower-mount"})
			requireWrite(t, err)
			requireDeleted(t, leader, memory.BucketStorageMounts, "follower-mount")
		}},
		{"remember and reembed", func(t *testing.T) {
			testFollowerReembed(baseCtx, t, follower, leader)
		}},
		{"pinned", func(t *testing.T) {
			pins, err := memory.NewPinnedStore(follower.raft, follower.store, memory.PinnedConfig{})
			requireWrite(t, err)
			requireWrite(t, pins.Add(t.Context(), memory.PinnedNotes, "alice", "follower note"))
			rec := new(pb.PinnedMemory)
			readForwarded(t, leader, memory.BucketPinned, "notes:alice", rec)
			if len(rec.Entries) != 1 || rec.Entries[0] != "follower note" {
				t.Fatalf("pinned memory = %v", rec)
			}
		}},
		{"self-taught", func(t *testing.T) {
			svc, err := memory.NewSelfTaughtStore(follower.raft, follower.store, memory.SelfLearningPropose)
			requireWrite(t, err)
			proposed, err := svc.Propose(t.Context(), &pb.SelfTaughtRecord{
				Kind: pb.SelfTaughtKind_SELF_TAUGHT_KIND_SKILL, Name: "tidy notes", Body: "Organize notes by date.", Owner: "user:alice",
			}, memory.ProposeIntent{})
			requireWrite(t, err)
			rec := new(pb.SelfTaughtRecord)
			readForwarded(t, leader, memory.BucketSelfTaught, proposed.Id, rec)
			if rec.GetBody() != proposed.Body {
				t.Fatalf("self-taught record = %v", rec)
			}
		}},
		{"skill import", func(t *testing.T) {
			svc, err := memory.NewSkillStore(follower.raft, follower.store)
			requireWrite(t, err)
			rec, err := svc.Import(t.Context(), memory.ImportRequest{
				Name: "tidy", Version: "1.0.0", Tier: pb.SkillTier_SKILL_TIER_OPERATOR,
				Bundle: &memory.Bundle{Manifest: []byte("name: tidy\nversion: 1.0.0\n"), Files: map[string][]byte{"SKILL.md": []byte("File notes by date.")}},
			})
			requireWrite(t, err)
			key := memory.SkillKey(rec.Name, rec.Version)
			readForwarded(t, leader, memory.BucketSkills, key, rec)
			waitForReplica(t, follower, memory.BucketSkills, key, rec)
		}},
		{"skill sharing", func(t *testing.T) {
			svc := memory.NewSharingStore(follower.raft, follower.store)
			a, err := sharing.Build(sharing.Package{
				Format: sharing.Format, Schema: 1, Name: "notes", Version: "1.0.0",
				Manifest: []byte("name: notes\nversion: 1.0.0\nruntime: prose\nbody: SKILL.md\n"),
				Files:    map[string][]byte{"SKILL.md": []byte("Summarize notes.")},
			})
			requireWrite(t, err)
			p, err := svc.PlanInstall(a, "user:alice", nil)
			requireWrite(t, err)
			requireWrite(t, svc.Apply(t.Context(), p, p.Digest))
			readForwarded(t, leader, memory.BucketSkillInstallations, p.InstallationID, new(pb.ShareInstallation))
		}},
		{"enrolment submit/decide", func(t *testing.T) {
			svc, err := memory.NewEnrolmentStore(memory.EnrolmentStoreConfig{Raft: follower.raft, Store: follower.store})
			requireWrite(t, err)
			_, key, err := ed25519.GenerateKey(rand.Reader)
			requireWrite(t, err)
			csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
			requireWrite(t, err)
			submitted, err := svc.Submit(t.Context(), "alice", csr)
			requireWrite(t, err)
			rec := new(pb.EnrolmentRecord)
			readForwarded(t, leader, memory.BucketEnrolments, submitted.Id, rec)
			waitForReplica(t, follower, memory.BucketEnrolments, submitted.Id, rec)
			_, err = svc.Decide(t.Context(), submitted.Id, false, "", "user:owner", nil)
			requireWrite(t, err)
			readForwarded(t, leader, memory.BucketEnrolments, submitted.Id, rec)
			if rec.GetState() != pb.EnrolmentState_ENROLMENT_STATE_DENIED {
				t.Fatalf("enrolment = %v", rec)
			}
		}},
		{"task approval", func(t *testing.T) {
			svc, err := memory.NewTaskApprovalStore(follower.raft, follower.store)
			requireWrite(t, err)
			resp, err := svc.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice"})
			requireWrite(t, err)
			rec := new(pb.TaskApprovalRecord)
			readForwarded(t, leader, memory.BucketTaskApprovals, resp.Record.Id, rec)
			if rec.GetState() != pb.TaskApprovalState_TASK_APPROVAL_STATE_RUNNING {
				t.Fatalf("task approval = %v", rec)
			}
			waitForReplica(t, follower, memory.BucketTaskApprovals, rec.Id, rec)
			_, err = svc.CancelTaskApproval(t.Context(), &pb.CancelTaskApprovalRequest{Id: rec.Id, Owner: rec.Owner, Revision: rec.Revision})
			requireWrite(t, err)
			readForwarded(t, leader, memory.BucketTaskApprovals, rec.Id, rec)
			if rec.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN {
				t.Fatalf("cancelled running task = %v", rec)
			}
		}},
		{"task admission/restart", func(t *testing.T) {
			testFollowerTaskRestart(t, c, follower, leader)
		}},
		{"watch create/cancel", func(t *testing.T) {
			id := runTool(t, baseCtx, "watch_create", map[string]string{"subject": "check status", "prompt": "read status"})
			rec := new(pb.AgentCommitment)
			readForwarded(t, leader, memory.BucketCommitments, id, rec)
			waitForReplica(t, follower, memory.BucketCommitments, id, rec)
			runTool(t, baseCtx, "watch_cancel", map[string]string{"id": id})
			requireDeleted(t, leader, memory.BucketCommitments, id)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if follower.raft.IsLeader() || !leader.raft.IsLeader() {
				t.Fatal("cluster leadership changed before the follower write")
			}
			tc.run(t)
		})
	}
}

func testFollowerReembed(baseCtx context.Context, t *testing.T, follower, leader *clusterNode) {
	t.Helper()
	id, err := memory.Remember(baseCtx, follower.raft, forwardingEmbedder{"original"}, 0, &pb.EpisodicRecord{Event: "remembered through follower"})
	requireWrite(t, err)
	rec := new(pb.EpisodicRecord)
	readForwarded(t, leader, memory.BucketEpisodicRecords, id, rec)
	waitForReplica(t, follower, memory.BucketEpisodicRecords, id, rec)
	var vectorID string
	requireWrite(t, leader.store.ForEach(memory.BucketVectorRecords, func(key string, raw []byte) error {
		v := new(pb.VectorRecord)
		if err := proto.Unmarshal(raw, v); err != nil {
			return err
		}
		if len(v.SourceIds) == 1 && v.SourceIds[0] == id && v.EmbeddingModel == "original" {
			vectorID = key
		}
		return nil
	}))
	v := new(pb.VectorRecord)
	readForwarded(t, leader, memory.BucketVectorRecords, vectorID, v)
	waitForReplica(t, follower, memory.BucketVectorRecords, vectorID, v)
	consolidation := &pb.VectorRecord{Id: "consolidation", EmbeddingModel: "original", Text: "summary", Embedding: []float32{1}}
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: consolidation.Id,
		Payload: &pb.LogEntry_VectorRecord{VectorRecord: consolidation}})
	requireWrite(t, err)
	result, err := leader.raft.ApplyLeaderOnly(raw, time.Second)
	requireWrite(t, err)
	if result != nil {
		t.Fatalf("seed consolidation: %v", result)
	}
	readForwarded(t, leader, memory.BucketVectorRecords, consolidation.Id, consolidation)
	waitForReplica(t, follower, memory.BucketVectorRecords, consolidation.Id, consolidation)

	svc := memory.NewService(follower.raft, follower.store, nil)
	svc.SetEmbedder(forwardingEmbedder{"updated"})
	resp, err := svc.Reembed(t.Context(), &pb.ReembedRequest{})
	requireWrite(t, err)
	if resp.GetReembedded() != 1 || resp.GetReplaced() != 1 || resp.GetConsolidations() != 1 || resp.GetOrphans() != 0 {
		t.Fatalf("reembed = %v", resp)
	}
	requireDeleted(t, leader, memory.BucketVectorRecords, vectorID)
	readForwarded(t, leader, memory.BucketVectorRecords, consolidation.Id, consolidation)
	if consolidation.EmbeddingModel != "updated" {
		t.Fatalf("re-embedded consolidation = %v", consolidation)
	}
	requireWrite(t, leader.store.ForEach(memory.BucketVectorRecords, func(key string, raw []byte) error {
		newVector := new(pb.VectorRecord)
		if err := proto.Unmarshal(raw, newVector); err != nil {
			return err
		}
		if newVector.EmbeddingModel == "updated" && len(newVector.SourceIds) == 1 && newVector.SourceIds[0] == id {
			vectorID = key
		}
		return nil
	}))
	readForwarded(t, leader, memory.BucketVectorRecords, vectorID, v)
}

func testFollowerTaskRestart(t *testing.T, c *forwardingCluster, follower, leader *clusterNode) {
	t.Helper()
	leader.raft.SetUpgradeProbe(func(ctx context.Context, member raft.Server) (*memory.UpgradePeer, error) {
		local, err := leader.store.ContractState()
		if err != nil {
			return nil, err
		}
		for _, n := range c.nodes {
			if n.id != string(member.ID) {
				continue
			}
			for {
				state, err := n.store.ContractState()
				if err != nil {
					return nil, err
				}
				if state.Active == local.Active && state.Epoch == local.Epoch &&
					(local.Prepared == nil || state.Prepared != nil && state.Prepared.Index == local.Prepared.Index) {
					info, err := n.raft.UpgradeStatus()
					if err != nil {
						return nil, err
					}
					return &memory.UpgradePeer{ID: n.id, State: state, Supported: info.SupportedContracts}, nil
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(20 * time.Millisecond):
				}
			}
		}
		return nil, errors.New("unknown member")
	})
	memorytest.ActivateContracts(t, leader.raft, 15)
	waitFor(t, 5*time.Second, func() bool {
		state, err := follower.store.ContractState()
		return err == nil && state.Active >= 15
	}, "task restart contract did not replicate")

	ctx := t.Context()
	bot, err := memory.NewBotService(leader.raft, leader.store).Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0)
	requireWrite(t, err)
	waitForReplica(t, follower, memory.BucketBots, bot.Id, bot)

	tasks, err := memory.NewTaskApprovalStore(follower.raft, follower.store)
	requireWrite(t, err)
	created, err := tasks.CreateTaskApproval(ctx, &pb.CreateTaskApprovalRequest{
		Owner: "user:alice", Actor: "bot:worker", BudgetPolicy: &pb.TaskBudget{ToolCalls: 5},
		Inbox:              &pb.BotInboxItem{Recipient: "worker", Kind: pb.InboxKind_INBOX_KIND_TASK, Body: "start work", TaskClaims: &pb.Claims{UserId: "alice"}},
		SelfContainedInbox: true, InboxMaxPending: 1,
	})
	requireWrite(t, err)
	task, item := new(pb.TaskApprovalRecord), new(pb.BotInboxItem)
	readForwarded(t, leader, memory.BucketTaskApprovals, created.Record.Id, task)
	inboxKey := created.Inbox.Recipient + ":" + created.Inbox.Id
	readForwarded(t, leader, memory.BucketBotInbox, inboxKey, item)
	if item.TaskId != task.Id || item.Status != pb.InboxStatus_INBOX_STATUS_WAITING {
		t.Fatalf("admitted inbox item = %v", item)
	}
	_, err = tasks.CreateTaskApproval(ctx, &pb.CreateTaskApprovalRequest{
		Owner: "user:alice", Actor: "bot:worker", InboxMaxPending: 1,
		Inbox: &pb.BotInboxItem{Recipient: "worker", Kind: pb.InboxKind_INBOX_KIND_TASK, Body: "another task", TaskClaims: &pb.Claims{UserId: "alice"}},
	})
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("full inbox returned %v, want ResourceExhausted", err)
	}
	waitForReplica(t, follower, memory.BucketTaskApprovals, task.Id, task)
	_, err = tasks.FinishTaskApproval(ctx, &pb.FinishTaskApprovalRequest{
		Id: task.Id, Owner: task.Owner, Actor: task.Actor, Revision: task.Revision, ClaimToken: task.ClaimedBy, OutcomeUnknown: true,
	})
	requireWrite(t, err)
	readForwarded(t, leader, memory.BucketTaskApprovals, task.Id, task)
	waitForReplica(t, follower, memory.BucketTaskApprovals, task.Id, task)
	_, err = tasks.RestartTaskApproval(ctx, &pb.RestartTaskApprovalRequest{
		Id: task.Id, Owner: task.Owner, Revision: task.Revision, AcknowledgeDuplicateRisk: true,
	})
	requireWrite(t, err)
	readForwarded(t, leader, memory.BucketTaskApprovals, task.Id, task)
	readForwarded(t, leader, memory.BucketBotInbox, inboxKey, item)
	if len(task.Restarts) != 1 || task.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_READY || item.Status != pb.InboxStatus_INBOX_STATUS_PENDING {
		t.Fatalf("restarted task = %v, inbox item = %v", task, item)
	}
}

type forwardingEmbedder struct{ model string }

func (e forwardingEmbedder) Model() string { return e.model }

func (forwardingEmbedder) Embed(context.Context, string) ([]float32, error) {
	return []float32{1, 1}, nil
}

func requireWrite(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func readForwarded(t *testing.T, n *clusterNode, bucket, id string, msg proto.Message) {
	t.Helper()
	raw, err := n.store.Get(bucket, id)
	if err != nil {
		t.Fatalf("read %s/%s from %s: %v", bucket, id, n.id, err)
	}
	requireWrite(t, proto.Unmarshal(raw, msg))
}

func waitForReplica(t *testing.T, n *clusterNode, bucket, id string, expected proto.Message) {
	t.Helper()
	got := expected.ProtoReflect().New().Interface()
	waitFor(t, 5*time.Second, func() bool {
		raw, err := n.store.Get(bucket, id)
		return err == nil && proto.Unmarshal(raw, got) == nil && proto.Equal(got, expected)
	}, "write did not replicate to follower: "+bucket+"/"+id)
}

func requireDeleted(t *testing.T, n *clusterNode, bucket, id string) {
	t.Helper()
	if _, err := n.store.Get(bucket, id); !errors.Is(err, types.ErrNotFound) {
		t.Fatalf("read deleted %s/%s from %s: %v", bucket, id, n.id, err)
	}
}
