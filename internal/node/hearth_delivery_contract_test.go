package node

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// TestDeliveryContractGateRefusesLocalOnlyBelow18 checks that a local-only delivery
// is refused at contract 17 and stores nothing, but succeeds at contract 18 with
// the flag stamped. Without the contract-18 gate in postDelivery's validateJob call,
// local-only deliveries slip through below 18.
func TestDeliveryContractGateRefusesLocalOnlyBelow18(t *testing.T) {
	provider := compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		return compute.MockResponse{Content: "result"}, nil
	})
	newNode := func(t *testing.T, contract uint32) *Node {
		t.Helper()
		n := scheduledContextNode(t, provider)
		memorytest.ActivateContracts(t, n.raft, contract)
		n.cfg.DataDir = t.TempDir()
		key, err := crypto.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		n.cfg.MemoryKey = key
		n.cfg.Functions = []types.NodeFunction{types.FunctionComputeTeams}
		if _, err := n.botSvc.Put(turn.WithProvenance(t.Context(), turn.ProvenanceClean), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
			t.Fatal(err)
		}
		return n
	}

	t.Run("refused below 18", func(t *testing.T) {
		n := newNode(t, 17)
		h, err := n.openHearth(nil)
		if err != nil {
			t.Fatal(err)
		}
		// Post a delivery at contract 17 — should be refused
		_, err = h.PostDelivery(
			turn.WithProvenance(t.Context(), turn.ProvenanceClean),
			"user:alice",
			"worker",
			"",
			"turn-1",
			"task-1",
			"Local report",
			"Secret findings",
			"",
			"",
			true, // localOnly
		)
		if err == nil {
			t.Fatal("local-only delivery at contract 17 was accepted; expected refusal")
		}
		// Verify nothing was stored
		res := httptest.NewRecorder()
		h.Serve(res, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil), "user:alice")
		if res.Code != http.StatusOK {
			t.Fatalf("snapshot: %d %s", res.Code, res.Body)
		}
		var snap hearth.Snapshot
		if err := json.Unmarshal(res.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		if len(snap.Deliveries) > 0 {
			t.Fatalf("refused local-only delivery was stored: %d deliveries", len(snap.Deliveries))
		}
	})

	t.Run("accepted at 18 with flag", func(t *testing.T) {
		n := newNode(t, 18)
		h, err := n.openHearth(nil)
		if err != nil {
			t.Fatal(err)
		}
		id, err := h.PostDelivery(
			turn.WithProvenance(t.Context(), turn.ProvenanceClean),
			"user:alice",
			"worker",
			"",
			"turn-2",
			"task-2",
			"Local report",
			"Findings",
			"",
			"",
			true, // localOnly
		)
		if err != nil {
			t.Fatalf("local-only delivery at contract 18 refused: %v", err)
		}
		res := httptest.NewRecorder()
		h.Serve(res, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil), "user:alice")
		if res.Code != http.StatusOK {
			t.Fatalf("snapshot: %d %s", res.Code, res.Body)
		}
		var snap hearth.Snapshot
		if err := json.Unmarshal(res.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		for i := range snap.Deliveries {
			d := snap.Deliveries[i]
			if d.ID == id && d.LocalOnly {
				return // success
			}
		}
		t.Fatal("local-only delivery stored at contract 18 does not have LocalOnly flag or was not found")
	})
}
