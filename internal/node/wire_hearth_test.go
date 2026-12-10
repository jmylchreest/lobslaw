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

func TestHearthSubmitExposure(t *testing.T) {
	for _, tc := range []struct {
		name, material string
		exposed, want  bool
	}{
		{name: "clean owner"},
		{name: "job material", material: "Attached source text", want: true},
		{name: "monitor value", material: "Observed field state: unavailable", want: true},
		{name: "exposed turn", exposed: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := scheduledContextNode(t, compute.NewMockProvider())
			memorytest.ActivateContracts(t, n.raft, 8)
			n.cfg.DataDir = t.TempDir()
			key, err := crypto.GenerateKey()
			if err != nil {
				t.Fatal(err)
			}
			n.cfg.MemoryKey = key
			n.cfg.Functions = []types.NodeFunction{types.FunctionComputeTeams}
			ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
			turn.IncludeExposure(ctx, tc.exposed)
			if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
				t.Fatal(err)
			}
			h, err := n.openHearth(nil)
			if err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(map[string]string{"request": "job-request", "title": "Check status", "outcome": "Report status", "bot": "worker", "context": tc.material})
			if err != nil {
				t.Fatal(err)
			}
			res := httptest.NewRecorder()
			h.Serve(res, httptest.NewRequest(http.MethodPost, "/v1/hearth/jobs", bytes.NewReader(body)).WithContext(ctx), "user:alice")
			if res.Code != http.StatusOK {
				t.Fatalf("create job: %d %s", res.Code, res.Body)
			}
			h.Tick(ctx)
			items, err := n.inboxSvc.List(ctx, "worker", memory.InboxFilter{})
			if err != nil || len(items) != 1 {
				t.Fatalf("posted items=%v: %v", items, err)
			}
			if items[0].Sender != "operator" || !items[0].ExposureClassified || items[0].UntrustedExposure != tc.want {
				t.Fatalf("posted sender=%q exposed=%v; want operator exposed=%v", items[0].Sender, items[0].UntrustedExposure, tc.want)
			}
		})
	}
}
