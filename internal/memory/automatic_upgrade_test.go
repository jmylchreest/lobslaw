package memory

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestAutomaticUpgradeRequiresReadinessAndPreservesAbort(t *testing.T) {
	for _, active := range []uint32{1, 2} {
		t.Run(fmt.Sprint(active), func(t *testing.T) {
			node := newSingleNodeRaft(t, true)
			if active == 2 {
				activateTestTeams(t, node.fsm.store)
			}
			if err := node.WaitForLeader(t.Context(), 5*time.Second); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if _, err := node.PlanAutomaticUpgrade(ctx); err == nil {
				t.Fatal("unready node accepted")
			}
			node.SetAutomaticUpgradeReady(func() bool { return true })
			plan, err := node.PlanAutomaticUpgrade(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := node.ChangeUpgrade(ctx, &pb.ChangeUpgradeRequest{Action: "prepare", TransitionId: plan.Step.ID, Target: active + 1}); err == nil {
				t.Fatal("external automatic preparation accepted")
			}
			if _, err := node.ChangeAutomaticUpgrade(ctx, plan); err != nil {
				t.Fatal(err)
			}
			if _, err := node.ChangeAutomaticUpgrade(ctx, plan); err == nil {
				t.Fatal("stale plan replayed")
			}
			final, err := node.PlanAutomaticUpgrade(ctx)
			if err != nil || final.Step.Action != "finalize" {
				t.Fatalf("%+v %v", final, err)
			}
			if _, err := node.ChangeUpgrade(ctx, &pb.ChangeUpgradeRequest{Action: "abort", TransitionId: final.Step.ID, Target: active + 1}); err != nil {
				t.Fatal(err)
			}
			if _, err := node.PlanAutomaticUpgrade(ctx); err == nil {
				t.Fatal("automatic retry undid abort")
			}
			if _, err := node.ChangeAutomaticUpgrade(ctx, final); err == nil {
				t.Fatal("stale finalization undid abort")
			}
		})
	}
}

func TestAutomaticUpgradeChecksEveryMemberAndLeadership(t *testing.T) {
	for _, active := range []uint32{1, 2} {
		t.Run(fmt.Sprint(active), func(t *testing.T) {
			nodes := controlCluster(t)
			if active == 2 {
				for _, n := range nodes {
					activateTestTeams(t, n.fsm.store)
				}
			}
			leader := nodes[0]
			for _, n := range nodes {
				n.SetAutomaticUpgradeReady(func() bool { return true })
			}
			if err := leader.Raft.AddNonvoter(nodes[3].nodeID, nodes[3].localAddr, 0, testRaftTimeout).Error(); err != nil {
				t.Fatal(err)
			}
			waitTestRaftLeader(t, leader)
			mode := "old"
			var observedIndex *uint64
			leader.SetUpgradeProbe(func(ctx context.Context, member raft.Server) (*UpgradePeer, error) {
				if member.ID == nodes[3].nodeID && mode == "offline" {
					return nil, errors.New("offline")
				}
				state, err := leader.fsm.store.ContractState()
				if err != nil {
					return nil, err
				}
				peer := &UpgradePeer{ID: string(member.ID), State: state, Supported: dataformat.SupportedContracts(), AutomaticTargets: dataformat.AutomaticTargets(), AutomaticReady: true, AppliedIndex: leader.fsm.lastApplied()}
				if observedIndex != nil {
					peer.AppliedIndex = *observedIndex
				}
				if member.ID == nodes[3].nodeID {
					switch mode {
					case "old":
						peer.AutomaticTargets = nil
					case "unready":
						peer.AutomaticReady = false
					case "lagging":
						peer.State.Epoch++
					case "identity":
						peer.ID = "imposter"
					}
				}
				return peer, nil
			})
			for _, m := range []string{"old", "offline", "unready", "lagging", "identity"} {
				mode = m
				if _, err := leader.PlanAutomaticUpgrade(context.Background()); err == nil {
					t.Fatalf("%s nonvoter accepted", m)
				}
			}
			mode = "ready"
			plan, err := leader.PlanAutomaticUpgrade(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			// An audit or unrelated write between observation and mutation must not
			// move the catch-up target forever ahead of the followers.
			observedIndex = &plan.AppliedIndex
			raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_PolicyRule{PolicyRule: &pb.PolicyRule{Id: "after-plan", Subject: "user:test", Action: "memory:read", Resource: "*", Effect: "allow"}}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := leader.Apply(raw, testRaftTimeout); err != nil {
				t.Fatal(err)
			}
			if _, err := leader.ChangeAutomaticUpgrade(context.Background(), plan); err != nil {
				t.Fatalf("post-plan audit/write prevented upgrade: %v", err)
			}
			observedIndex = nil
			plan, err = leader.PlanAutomaticUpgrade(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			transferControlLeader(t, leader, nodes[1])
			if _, err := leader.ChangeAutomaticUpgrade(context.Background(), plan); err == nil {
				t.Fatal("former leader applied plan")
			}
		})
	}
}
