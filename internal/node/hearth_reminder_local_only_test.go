package node

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// A turn that escalates to local-only mid-flight must flag its reminder, even when the commitment is unrestricted.
func TestCommitmentEscalatedToLocalOnlyReminder(t *testing.T) {
	bootNode := func(t *testing.T, contract uint32) *Node {
		t.Helper()
		dir := t.TempDir()
		key, err := crypto.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		cfg := Config{
			NodeID:     "hearth-escalate-reminder",
			Functions:  []types.NodeFunction{types.FunctionMemory, types.FunctionStorage},
			ListenAddr: "127.0.0.1:0", DataDir: filepath.Join(dir, "data"), Bootstrap: true,
			SnapshotTarget: "storage:test",
			Creds:          soulTestCreds(t, dir, "hearth-escalate-reminder"),
			MemoryKey:      key,
			Users:          []config.UserConfig{{ID: "alice"}},
		}
		var calls, forbidden int
		provider := compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
			return compute.MockResponse{Content: "Checked the logs; everything looks nominal."}, nil
		})
		n, _ := bootTeamTaskNode(t, cfg, provider, &calls, &forbidden, func(n *Node, ac *compute.AgentConfig) {
			n.cfg.Functions = append(n.cfg.Functions, types.FunctionComputeTeams)
			ac.ProviderTrust = types.TrustLocal
		})
		memorytest.ActivateContracts(t, n.raft, contract)
		ctx := t.Context()
		if _, err := n.botSvc.Put(ctx, &pb.BotRecord{
			Id: "fern", DisplayName: "Fern", Owner: "user:alice", Enabled: true, GroupId: "workshop",
		}, 0); err != nil {
			t.Fatal(err)
		}
		h, err := n.openHearth(n.taskApprovalAPI())
		if err != nil {
			t.Fatal(err)
		}
		if err := n.registerHearthDelivery(h); err != nil {
			t.Fatal(err)
		}
		n.hearth = h
		return n
	}

	escalatedCommitment := func(id string) *pb.AgentCommitment {
		return &pb.AgentCommitment{
			Id:         id,
			Owner:      "bot:fern",
			CreatedFor: "alice",
			Reason:     "Check the logs and report back",
			Params: map[string]string{
				"channel": "bot",
				"chat_id": "fern",
				"prompt":  "Check the logs and report back",
			},
		}
	}

	snapshotDeliveries := func(t *testing.T, n *Node) []hearth.Delivery {
		t.Helper()
		w := httptest.NewRecorder()
		n.hearth.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil), "user:alice")
		if w.Code != http.StatusOK {
			t.Fatalf("hearth snapshot: %d %s", w.Code, w.Body)
		}
		var snap hearth.Snapshot
		if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		return snap.Deliveries
	}

	t.Run("escalated turn posts local-only reminder at contract 18", func(t *testing.T) {
		n := bootNode(t, 18)
		// The restriction comes only from the turn, as after a tool reads a local-only item.
		escalated := turn.WithRestrictions(t.Context(), &pb.WorkRestrictions{LocalOnly: true})
		if err := n.runCommitmentAsAgentTurn(escalated, escalatedCommitment("escalate-18")); err != nil {
			t.Fatalf("commitment run failed: %v", err)
		}
		dels := snapshotDeliveries(t, n)
		if len(dels) != 1 {
			t.Fatalf("expected exactly one delivery, got %d: %+v", len(dels), dels)
		}
		d := dels[0]
		if d.Kind != "reminder" {
			t.Fatalf("expected a reminder delivery, got kind %q", d.Kind)
		}
		if !d.LocalOnly {
			t.Fatal("reminder must be flagged local-only when the turn escalated to local-only")
		}
	})

	t.Run("escalated turn is refused below contract 18", func(t *testing.T) {
		n := bootNode(t, 17)
		escalated := turn.WithRestrictions(t.Context(), &pb.WorkRestrictions{LocalOnly: true})
		if err := n.runCommitmentAsAgentTurn(escalated, escalatedCommitment("escalate-17")); err == nil {
			t.Fatal("local-only reminder at contract 17 was accepted; expected refusal")
		}
		if dels := snapshotDeliveries(t, n); len(dels) != 0 {
			t.Fatalf("refused local-only reminder was stored: %d deliveries: %+v", len(dels), dels)
		}
	})
}

func TestCommitmentLocalOnlyRefusedBeforeAgent(t *testing.T) {
	for _, source := range []string{"record", "context"} {
		t.Run(source, func(t *testing.T) {
			provider := compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
				return compute.MockResponse{Content: "SECRET"}, nil
			})
			n := scheduledContextNode(t, provider)
			memorytest.ActivateContracts(t, n.raft, 17)
			ctx := t.Context()
			c := &pb.AgentCommitment{Id: "local-17", Owner: "user:alice", Reason: "Compare"}
			if source == "record" {
				c.WorkRestrictions = &pb.WorkRestrictions{LocalOnly: true}
			} else {
				ctx = turn.WithRestrictions(ctx, &pb.WorkRestrictions{LocalOnly: true})
			}
			if err := n.runCommitmentAsAgentTurn(ctx, c); err == nil {
				t.Errorf("contract refusal: %v", err)
			}
			if calls := len(provider.Calls()); calls != 0 {
				t.Fatalf("agent ran %d times before contract refusal", calls)
			}
		})
	}
}
