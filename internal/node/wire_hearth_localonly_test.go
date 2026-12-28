package node

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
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
	// LocalOnly requires contract 17 (lobslaw-data-v17-local-only).
	memorytest.ActivateContracts(t, n.raft, 17)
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
	// A plain request context carries no restrictions; the job itself demands local-only.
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

	// A normal job keeps the request-context restrictions untouched: no flag, no restriction.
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
