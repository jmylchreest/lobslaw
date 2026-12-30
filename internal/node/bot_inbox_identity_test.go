package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestInboxDrainToolIdentity(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		audience                  *bool
		privateOrigin, wantShared bool
		hearth                    string
		exposed                   bool
	}{
		{name: "private", audience: new(false)},
		{name: "shared", audience: new(true), wantShared: true},
		{name: "unknown", wantShared: true},
		{name: "private origin", privateOrigin: true},
		{name: "shared wins", audience: new(true), privateOrigin: true, wantShared: true},
		{name: "hearth job", hearth: "jobs"},
		{name: "hearth schedule", hearth: "schedules"},
		{name: "hearth job with outside material", hearth: "jobs", exposed: true, wantShared: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "identity", Name: "inspect_identity", Arguments: `{}`}}}, compute.MockResponse{Content: "Done."})
			n := inboxRestartNode(t, provider, 15)
			githubNode, _, requests := newHobGitHubFixture(t)
			if err := n.toolRegistry.Register(&types.ToolDef{Name: "inspect_identity", Path: compute.BuiltinScheme + "inspect_identity", RiskTier: types.RiskReversible}); err != nil {
				t.Fatal(err)
			}
			called := false
			if err := n.builtinsRegistry.Register("inspect_identity", func(ctx context.Context, _ map[string]string) ([]byte, int, error) {
				called = true
				id, ok := turn.IdentityFrom(ctx)
				if !ok || id.Principal != identity.Bot("worker") || id.BotID != "worker" || id.BotOwner != identity.User("alice") || id.Shared != tc.wantShared {
					t.Errorf("tool identity = %+v, present = %v, want shared = %v", id, ok, tc.wantShared)
				}
				_, err := githubNode.githubSvc.PullRequests(ctx, "acme", "repo", "")
				if tc.wantShared {
					if err == nil || err.Error() != "github: authenticated private conversation required" || requests.Load() != 0 {
						t.Errorf("shared GitHub result = %v, requests = %d", err, requests.Load())
					}
				} else if err != nil || requests.Load() != 1 {
					t.Errorf("private GitHub result = %v, requests = %d", err, requests.Load())
				}
				return []byte("checked"), 0, nil
			}); err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
				t.Fatal(err)
			}
			if tc.hearth != "" {
				postHearthIdentityWork(t, n, tc.hearth, tc.exposed)
			} else if _, err := n.inboxSvc.Post(ctx, &pb.BotInboxItem{Recipient: "worker", Sender: "schedule:routine:never", RequestedBy: "user:alice", TaskClaims: &pb.Claims{UserId: "alice"}, Kind: pb.InboxKind_INBOX_KIND_TASK, Body: "Inspect identity", SharedConversation: tc.audience, PrivateReviewOrigin: tc.privateOrigin}); err != nil {
				t.Fatal(err)
			}
			items, err := n.inboxSvc.List(ctx, "worker", memory.InboxFilter{})
			if err != nil || len(items) != 1 {
				t.Fatalf("queued items = %v, error = %v", items, err)
			}
			if tc.exposed {
				// The exposure gate holds tool calls after outside material, so check the recorded audience.
				if !items[0].GetSharedConversation() || !items[0].GetUntrustedExposure() {
					t.Fatalf("job with outside material: shared = %v, exposed = %v", items[0].GetSharedConversation(), items[0].GetUntrustedExposure())
				}
				return
			}
			if err := n.drainOneInboxItem(ctx, "worker"); err != nil {
				t.Fatal(err)
			}
			stored, err := n.inboxSvc.Get(ctx, "worker", items[0].Id)
			if err != nil || !called || stored.GetStatus() != pb.InboxStatus_INBOX_STATUS_DONE || strings.TrimSpace(stored.GetTaskId()) == "" {
				t.Fatalf("drain = %v, called = %v, error = %v", stored, called, err)
			}
		})
	}
}

func postHearthIdentityWork(t *testing.T, n *Node, kind string, exposed bool) {
	t.Helper()
	n.cfg.DataDir = t.TempDir()
	n.cfg.Functions = []types.NodeFunction{types.FunctionComputeTeams}
	var err error
	n.cfg.MemoryKey, err = crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	h, err := n.openHearth(n.taskApprovalAPI())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	res := httptest.NewRecorder()
	body := `{"title":"Inspect identity","outcome":"Inspect identity","bot":"worker"`
	switch {
	case kind == "schedules":
		body += `,"cadence":"daily","time":"09:00","timezone":"UTC"}`
	case exposed:
		body += `,"request":"identity","context":"Text copied from a watched page"}`
	default:
		body += `,"request":"identity"}`
	}
	h.Serve(res, httptest.NewRequest(http.MethodPost, "/v1/hearth/"+kind, strings.NewReader(body)).WithContext(ctx), "user:alice")
	if res.Code != http.StatusOK {
		t.Fatalf("create %s: %d %s", kind, res.Code, res.Body)
	}
	if kind == "schedules" {
		var schedule struct{ ID string }
		if err := json.Unmarshal(res.Body.Bytes(), &schedule); err != nil {
			t.Fatal(err)
		}
		res = httptest.NewRecorder()
		h.Serve(res, httptest.NewRequest(http.MethodPost, "/v1/hearth/schedules/"+schedule.ID, strings.NewReader(`{"action":"run"}`)).WithContext(ctx), "user:alice")
		if res.Code != http.StatusOK {
			t.Fatalf("run schedule: %d %s", res.Code, res.Body)
		}
	}
	h.Tick(ctx)
}

func TestHearthJobExposed(t *testing.T) {
	for _, tc := range []struct {
		job  hearth.Job
		want bool
	}{
		{hearth.Job{}, true},
		{hearth.Job{OwnerWritten: true}, false},
		{hearth.Job{Origin: "schedule:abc", OwnerWritten: true}, false},
		{hearth.Job{Origin: "schedule:abc", OwnerWritten: true, Context: "pasted"}, true},
		{hearth.Job{Context: "pasted"}, true},
		{hearth.Job{Origin: "monitor:abc"}, true},
		{hearth.Job{Origin: "revise:abc"}, true},
		{hearth.Job{Origin: "handoff:abc"}, true},
		{hearth.Job{Origin: "retry:abc"}, true},
	} {
		if got := hearthJobExposed(tc.job); got != tc.want {
			t.Errorf("hearthJobExposed(origin %q, context %q) = %v, want %v", tc.job.Origin, tc.job.Context, got, tc.want)
		}
	}
}
