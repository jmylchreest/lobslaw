package node

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory"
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

	t.Run("worker outcome waits for contract 18", func(t *testing.T) {
		testDeliveryContractWorkerOutcomeWaitsFor18(t, newNode(t, 17))
	})

	t.Run("local-only progress below 18", func(t *testing.T) {
		n := newNode(t, 17)
		h, err := n.openHearth(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.PostProgress(t.Context(), "user:alice", "worker", "", "", "turn-local", "SECRET", nil, true); err != nil {
			t.Fatal(err)
		}
		res := httptest.NewRecorder()
		h.Serve(res, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil), "user:alice")
		var snap hearth.Snapshot
		if err := json.Unmarshal(res.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		if len(snap.Progress) != 1 || !snap.Progress[0].LocalOnly {
			t.Fatalf("progress: %+v", snap.Progress)
		}
	})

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

func testDeliveryContractWorkerOutcomeWaitsFor18(t *testing.T, n *Node) {
	t.Helper()
	h, err := n.openHearth(nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
	res := httptest.NewRecorder()
	h.Serve(res, httptest.NewRequest(http.MethodPost, "/v1/hearth/jobs", strings.NewReader(`{"request":"outcome", "title":"Scan", "outcome":"Compare", "bot":"worker"}`)).WithContext(ctx), "user:alice")
	if res.Code != http.StatusOK {
		t.Fatalf("create: %d %s", res.Code, res.Body)
	}
	h.Tick(ctx)
	items, err := n.inboxSvc.List(ctx, "worker", memory.InboxFilter{})
	if err != nil || len(items) != 1 {
		t.Fatalf("inbox: %v %v", items, err)
	}
	if _, err := n.inboxSvc.Resolve(ctx, "worker", items[0].Id, memory.InboxOutcome{Result: "SECRET", WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true}}); err != nil {
		t.Fatal(err)
	}
	h.Tick(ctx)
	snapshot := func() hearth.Snapshot {
		t.Helper()
		res := httptest.NewRecorder()
		h.Serve(res, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil).WithContext(ctx), "user:alice")
		if res.Code != http.StatusOK {
			t.Fatalf("snapshot: %d %s", res.Code, res.Body)
		}
		var snap hearth.Snapshot
		if err := json.Unmarshal(res.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		return snap
	}
	if snap := snapshot(); len(snap.Artifacts) != 0 || len(snap.Deliveries) != 0 {
		t.Fatal("local-only worker report persisted at contract 17")
	}
	memorytest.ActivateContracts(t, n.raft, 18)
	h.Tick(ctx)
	snap := snapshot()
	if len(snap.Artifacts) != 1 || len(snap.Artifacts[0].Versions) != 1 || !snap.Artifacts[0].Versions[0].LocalOnly {
		t.Fatalf("upgraded report: %+v", snap.Artifacts)
	}
}
