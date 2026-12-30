package node

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestHearthScheduleExecutesNowAndAnnouncesOutcome(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "reminder", true: "failed action"}[fail], func(t *testing.T) {
			provider := compute.NewMockProviderFunc(func(req compute.ChatRequest, index int) (compute.MockResponse, error) {
				if index == 0 {
					prompt := req.Messages[len(req.Messages)-1].Content
					for _, instruction := range []string{"This scheduled request is due now", "do not create another schedule or commitment", "write the reminder itself as your final reply", "Remind me to water the plants."} {
						if !strings.Contains(prompt, instruction) {
							t.Errorf("scheduled occurrence lacks %q: %s", instruction, prompt)
						}
					}
					if fail {
						return compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "missing", Name: "schedule_update", Arguments: `{"id":"missing","enabled":"false"}`}}}, nil
					}
				}
				return compute.MockResponse{Content: "Time to water the plants."}, nil
			})
			n := inboxRestartNode(t, provider, memory.ContractHearthLocalOnly)
			n.cfg.DataDir = t.TempDir()
			n.cfg.Functions = []types.NodeFunction{types.FunctionComputeTeams}
			var err error
			n.cfg.MemoryKey, err = crypto.GenerateKey()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
				t.Fatal(err)
			}
			h, err := n.openHearth(n.taskApprovalAPI())
			if err != nil {
				t.Fatal(err)
			}
			post := func(path, body string) *httptest.ResponseRecorder {
				t.Helper()
				w := httptest.NewRecorder()
				h.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/"+path, strings.NewReader(body)).WithContext(t.Context()), "user:alice")
				if w.Code != http.StatusOK {
					t.Fatalf("%s: %d %s", path, w.Code, w.Body)
				}
				return w
			}
			w := post("schedules", `{"title":"Plants","outcome":"Remind me to water the plants.","bot":"worker","cadence":"once","date":"`+time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)+`","time":"09:00","timezone":"UTC"}`)
			var schedule hearth.Schedule
			if err := json.Unmarshal(w.Body.Bytes(), &schedule); err != nil {
				t.Fatal(err)
			}
			post("schedules/"+schedule.ID, `{"action":"run"}`)
			h.Tick(t.Context())
			if err := n.drainOneInboxItem(t.Context(), "worker"); err != nil {
				t.Fatal(err)
			}
			h.Tick(t.Context())
			w = httptest.NewRecorder()
			h.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil).WithContext(t.Context()), "user:alice")
			var snapshot hearth.Snapshot
			if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
				t.Fatal(err)
			}
			want := "delivered"
			if fail {
				want = "failed"
			}
			if len(snapshot.Jobs) != 1 || snapshot.Jobs[0].State != want {
				t.Fatalf("job should be %s: %+v", want, snapshot.Jobs)
			}
			task, err := n.taskApprovalAPI().GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: snapshot.Jobs[0].Task, Owner: "user:alice"})
			if err != nil || task.GetRecord().GetUntrustedExposure() {
				t.Fatalf("owner-written schedule gained untrusted exposure: %v, %v", task, err)
			}
			if !fail && (len(snapshot.Artifacts) != 1 || snapshot.Artifacts[0].Versions[0].Text != "Time to water the plants.") {
				t.Fatalf("reminder missing from console: %+v", snapshot)
			}
			rows, err := h.RoutineHistory(t.Context(), "user:alice")
			if err != nil || len(rows) != 1 || len(rows[0].History) != 1 {
				t.Fatalf("occurrence history missing: %v, %v", rows, err)
			}
			console.New(console.Config{}).ResolveRoutineTasks(t.Context(), "user:alice", rows, n.taskApprovalAPI())
			if got := rows[0].History[0].Execution; got != map[bool]string{false: "completed", true: "failed"}[fail] {
				t.Fatalf("task enrichment hid the occurrence outcome: %s", got)
			}
			notices, _, err := n.inboxSvc.NotificationPage(t.Context(), "worker", "", 10)
			if err != nil || len(notices) != 1 || notices[0].RequestedBy != "user:alice" || notices[0].Status != map[bool]string{false: "done", true: "failed"}[fail] {
				t.Fatalf("owner's channel notification missing: %v, %v", notices, err)
			}
		})
	}
}
