package node

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
			ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
			turn.IncludeExposure(ctx, tc.exposed)
			n, h := openTestHearth(t)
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

func openTestHearth(t *testing.T) (*Node, *hearth.Service) {
	t.Helper()
	n := scheduledContextNode(t, compute.NewMockProvider())
	memorytest.ActivateContracts(t, n.raft, 8)
	n.cfg.DataDir = t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	n.cfg.MemoryKey = key
	n.cfg.Functions = []types.NodeFunction{types.FunctionComputeTeams}
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	h, err := n.openHearth(nil)
	if err != nil {
		t.Fatal(err)
	}
	return n, h
}

func TestHearthCancelReconcilesWorkerOutcome(t *testing.T) {
	for _, tc := range []struct {
		stage, state string
		status       pb.InboxStatus
	}{
		{"queued", "cancelled", pb.InboxStatus_INBOX_STATUS_CANCELLED},
		{"admitted", "cancelled", pb.InboxStatus_INBOX_STATUS_CANCELLED},
		{"completed", "delivered", pb.InboxStatus_INBOX_STATUS_DONE},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			ctx := t.Context()
			n, h := openTestHearth(t)
			call := func(method, path, body string, out any) {
				t.Helper()
				res := httptest.NewRecorder()
				h.Serve(res, httptest.NewRequestWithContext(ctx, method, "/v1/hearth"+path, bytes.NewBufferString(body)), "user:alice")
				if res.Code != http.StatusOK {
					t.Fatalf("%s: %d %s", path, res.Code, res.Body)
				}
				if out != nil {
					if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
						t.Fatal(err)
					}
				}
			}
			var job hearth.Job
			call(http.MethodPost, "/jobs", `{"request":"cancel-race","title":"Check status","outcome":"Report status","bot":"worker"}`, &job)
			id := hearthInboxID(job)
			if tc.stage != "queued" {
				h.Tick(ctx)
				if item, err := n.inboxSvc.Get(ctx, job.Bot, id); err != nil || item.Status != pb.InboxStatus_INBOX_STATUS_PENDING {
					t.Fatalf("admission: %v %v", item, err)
				}
			}
			const report = "Worker finished before cancellation"
			if tc.stage == "completed" {
				if _, err := n.inboxSvc.Resolve(ctx, job.Bot, id, memory.InboxOutcome{Result: report}); err != nil {
					t.Fatal(err)
				}
			}
			call(http.MethodPost, "/jobs/"+job.ID, `{"action":"cancel"}`, nil)
			if tc.stage == "queued" {
				// A delayed submission must find the reservation under this exact ID.
				late, err := n.inboxSvc.PostOnce(ctx, &pb.BotInboxItem{Recipient: job.Bot, Sender: operatorInboxSender, RequestedBy: "user:alice", Body: job.Outcome}, id, job.Created)
				if err != nil || late.Status != tc.status {
					t.Fatalf("late post: %v %v", late, err)
				}
			}
			h.Tick(ctx)
			items, err := n.inboxSvc.List(ctx, job.Bot, memory.InboxFilter{})
			if err != nil || len(items) != 1 || items[0].Id != id || items[0].Status != tc.status {
				t.Fatalf("inbox: %v %v", items, err)
			}
			var snapshot hearth.Snapshot
			call(http.MethodGet, "", "", &snapshot)
			if len(snapshot.Jobs) != 1 || snapshot.Jobs[0].ID != job.ID || snapshot.Jobs[0].State != tc.state || snapshot.Jobs[0].Ended.IsZero() {
				t.Fatalf("Hearth outcome: %+v", snapshot.Jobs)
			}
			if tc.stage == "completed" && (items[0].Result != report || len(snapshot.Artifacts) != 1 || len(snapshot.Artifacts[0].Versions) != 1 || snapshot.Artifacts[0].Versions[0].Text != report) {
				t.Fatal("cancellation discarded a completed report")
			}
		})
	}
}
