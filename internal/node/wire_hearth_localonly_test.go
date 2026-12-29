package node

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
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

// TestHearthLocalOnlyAdmission checks that a local-only job is admitted into the
// hob inbox carrying the local-only restriction, so the worker can only run it
// on a local provider; without the flag the turn would drift to any provider.
func TestHearthLocalOnlyAdmission(t *testing.T) {
	provider := compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		return compute.MockResponse{Content: "local result"}, nil
	})
	n := scheduledContextNode(t, provider)
	memorytest.ActivateContracts(t, n.raft, 18)
	n.cfg.DataDir = t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	n.cfg.MemoryKey = key
	n.cfg.Functions = []types.NodeFunction{types.FunctionComputeTeams}
	ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	h, err := n.openHearth(nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{
		"request":   "local-only-job",
		"title":     "Sensitive analysis",
		"outcome":   "Analyse local data only",
		"bot":       "worker",
		"localOnly": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	h.Serve(res, httptest.NewRequest(http.MethodPost, "/v1/hearth/jobs", bytes.NewReader(body)).WithContext(turn.WithProvenance(t.Context(), turn.ProvenanceClean)), "user:alice")
	if res.Code != http.StatusOK {
		t.Fatalf("create local-only job: %d %s", res.Code, res.Body)
	}
	h.Tick(ctx)
	items, err := n.inboxSvc.List(ctx, "worker", memory.InboxFilter{})
	if err != nil || len(items) != 1 {
		t.Fatalf("posted items=%v: %v", items, err)
	}
	item := items[0]
	if item.WorkRestrictions == nil || !item.WorkRestrictions.LocalOnly {
		t.Fatalf("local-only job was admitted without its restriction: %+v", item.WorkRestrictions)
	}
	if item.Sender != "operator" || !item.ExposureClassified {
		t.Fatalf("posted sender=%q classified=%v; want operator classified", item.Sender, item.ExposureClassified)
	}

	plain, err := json.Marshal(map[string]any{
		"request": "plain-job",
		"title":   "Public summary",
		"outcome": "Summarise publicly",
		"bot":     "worker",
	})
	if err != nil {
		t.Fatal(err)
	}
	res = httptest.NewRecorder()
	h.Serve(res, httptest.NewRequest(http.MethodPost, "/v1/hearth/jobs", bytes.NewReader(plain)).WithContext(ctx), "user:alice")
	if res.Code != http.StatusOK {
		t.Fatalf("create plain job: %d %s", res.Code, res.Body)
	}
	h.Tick(ctx)
	items, err = n.inboxSvc.List(ctx, "worker", memory.InboxFilter{})
	if err != nil || len(items) != 2 {
		t.Fatalf("posted items=%v: %v", items, err)
	}
	for _, item := range items {
		if item.Subject == "Public summary" && item.GetWorkRestrictions().GetLocalOnly() {
			t.Fatal("a plain job must not inherit the local-only restriction")
		}
	}
}

// TestHearthLocalOnlyContractGate checks the contract-18 gate on hearth job and
// schedule creation: below 18 a local-only request is refused with the upgrade
// message and nothing is persisted; at 18 local-only requests succeed; plain jobs
// never hit the gate.
func TestHearthLocalOnlyContractGate(t *testing.T) {
	provider := compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		return compute.MockResponse{Content: "local result"}, nil
	})
	newNode := func(t *testing.T, contract uint32) (*Node, *hearth.Service) {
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
		h, err := n.openHearth(nil)
		if err != nil {
			t.Fatal(err)
		}
		return n, h
	}
	post := func(t *testing.T, h *hearth.Service, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		res := httptest.NewRecorder()
		h.Serve(res, httptest.NewRequest(http.MethodPost, "/v1/hearth/"+path, bytes.NewReader(raw)).WithContext(turn.WithProvenance(t.Context(), turn.ProvenanceClean)), "user:alice")
		return res
	}
	snapshot := func(t *testing.T, h *hearth.Service) hearth.Snapshot {
		t.Helper()
		res := httptest.NewRecorder()
		h.Serve(res, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil).WithContext(turn.WithProvenance(t.Context(), turn.ProvenanceClean)), "user:alice")
		if res.Code != http.StatusOK {
			t.Fatalf("snapshot: %d %s", res.Code, res.Body)
		}
		var snap hearth.Snapshot
		if err := json.Unmarshal(res.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		return snap
	}

	t.Run("local-only refused below 18", func(t *testing.T) {
		for _, contract := range []uint32{16, 17} {
			t.Run(fmt.Sprintf("contract %d", contract), func(t *testing.T) {
				_, h := newNode(t, contract)
				id, err := h.PostDelivery(t.Context(), "user:alice", "worker", "", "local-delivery", "task", "Local report", "Private findings", "report.md", base64.StdEncoding.EncodeToString([]byte("Private findings")), true)
				if err == nil || id != "" || err.Error() != "local-only jobs need data contract 18; finish the cluster upgrade first" {
					t.Errorf("local-only delivery at contract %d: id=%q err=%v", contract, id, err)
				}
				if snap := snapshot(t, h); len(snap.Deliveries) != 0 || len(snap.Artifacts) != 0 {
					t.Errorf("refused delivery persisted: %+v", snap)
				}
				res := post(t, h, "jobs", map[string]any{"request": "refused-job", "title": "Sensitive analysis", "outcome": "Analyse local data only", "bot": "worker", "localOnly": true})
				if res.Code == http.StatusOK {
					t.Fatalf("local-only job at contract %d was accepted: %s", contract, res.Body)
				}
				if !strings.Contains(res.Body.String(), "local-only jobs need data contract 18") {
					t.Fatalf("local-only job at contract %d: wrong error %q", contract, res.Body)
				}
				res = post(t, h, "schedules", map[string]any{"title": "Sensitive schedule", "outcome": "Analyse local data only", "bot": "worker", "localOnly": true, "cadence": "weekly", "time": "09:00", "timezone": "UTC"})
				if res.Code == http.StatusOK {
					t.Fatalf("local-only schedule at contract %d was accepted: %s", contract, res.Body)
				}
				if !strings.Contains(res.Body.String(), "local-only jobs need data contract 18") {
					t.Fatalf("local-only schedule at contract %d: wrong error %q", contract, res.Body)
				}
				if snap := snapshot(t, h); len(snap.Jobs) != 0 || len(snap.Schedules) != 0 {
					t.Fatalf("refused local-only work was persisted: jobs=%d schedules=%d", len(snap.Jobs), len(snap.Schedules))
				}
			})
		}
	})

	t.Run("plain job allowed at 16", func(t *testing.T) {
		_, h := newNode(t, 16)
		res := post(t, h, "jobs", map[string]any{"request": "plain-job", "title": "Public summary", "outcome": "Summarise publicly", "bot": "worker"})
		if res.Code != http.StatusOK {
			t.Fatalf("plain job at contract 16 refused: %d %s", res.Code, res.Body)
		}
	})

	t.Run("local-only allowed at 18", func(t *testing.T) {
		_, h := newNode(t, 18)
		if _, err := h.PostDelivery(t.Context(), "user:alice", "worker", "", "local-delivery", "task", "Local report", "Private findings", "report.md", base64.StdEncoding.EncodeToString([]byte("Private findings")), true); err != nil {
			t.Fatal(err)
		}
		if snap := snapshot(t, h); len(snap.Artifacts) != 1 || !snap.Artifacts[0].Versions[0].LocalOnly {
			t.Fatalf("local-only delivery lost its restriction: %+v", snap.Artifacts)
		}
		res := post(t, h, "jobs", map[string]any{"request": "allowed-job", "title": "Local analysis", "outcome": "Analyse local data only", "bot": "worker", "localOnly": true})
		if res.Code != http.StatusOK {
			t.Fatalf("local-only job at contract 18 refused: %d %s", res.Code, res.Body)
		}
		res = post(t, h, "schedules", map[string]any{"title": "Local schedule", "outcome": "Analyse local data only", "bot": "worker", "localOnly": true, "cadence": "weekly", "time": "09:00", "timezone": "UTC"})
		if res.Code != http.StatusOK {
			t.Fatalf("local-only schedule at contract 18 refused: %d %s", res.Code, res.Body)
		}
	})
}
