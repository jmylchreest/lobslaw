package node

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func nativeReportFixture(t *testing.T, n *Node) (*memory.ReviewStateStore, readiness.ReviewReport) {
	t.Helper()
	memorytest.ActivateContracts(t, n.raft, memory.ContractHearthLocalOnly)
	state := memory.NewReviewStateStore(n.raft, n.store)
	r, err := state.SaveResponsibility(t.Context(), &pb.ReviewResponsibility{Id: "native-report", Owner: "user:alice", BotId: "fern", Repositories: []string{"acme/app"}, ProfileSkill: "pr-review", ProfileVersion: "1.0.0", Mode: pb.ReviewMode_REVIEW_MODE_SHADOW})
	if err != nil {
		t.Fatal(err)
	}
	key := memory.ReviewKey{Owner: r.Owner, BotID: r.BotId, Repository: "acme/app", PRNumber: 7, HeadSHA: strings.Repeat("a", 40), BaseSHA: strings.Repeat("b", 40), ProfileSkill: r.ProfileSkill, ProfileVersion: r.ProfileVersion}
	plans, err := readiness.PlanSlices(readiness.PlanInput{Key: key, Revision: r.Revision, Files: []github.ChangedFile{{Filename: "a.go", Status: "modified"}}, RulesPaths: []string{"RULES.md"}})
	if err != nil || len(plans) != 1 {
		t.Fatalf("plan: %v %v", plans, err)
	}
	p := plans[0]
	task := &pb.TaskApprovalRecord{Id: "task-1", Owner: r.Owner, Actor: "bot:" + r.BotId, State: pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED, Result: "```review-result\n" + `{"v":1,"summary":"One evidenced defect.","findings":[{"path":"a.go","line":2,"text":"The error is ignored."}],"missing_evidence":[],"outcome":"request changes"}` + "\n```"}
	for i, path := range []string{"a.go", "RULES.md"} {
		ref := key.HeadSHA
		if i == 1 {
			ref = key.BaseSHA
		}
		args := fmt.Sprintf(`{"owner":"acme","repo":"app","path":%q,"ref":%q}`, path, ref)
		envelope := fmt.Sprintf(`{"path":%q,"ref":%q,"start_line":1,"end_line":5,"total_lines":5,"truncated":false}`, path, ref)
		output := "[stdout]\n" + promptgen.WrapContext([]promptgen.ContextBlock{{Source: "tool:github_file:output", Trust: promptgen.TrustUntrusted, Content: envelope}})
		call := fmt.Sprintf("read-%d", i)
		task.Receipts = append(task.Receipts, &pb.TurnToolInvocation{CallId: call, ToolName: "github_file", Args: args, Output: output, ExecutionStatus: turn.ReceiptExecuted})
		task.Transcript = append(task.Transcript, &pb.SessionMessage{Role: "tool", ToolCallId: call, Content: promptgen.WrapContext([]promptgen.ContextBlock{{Source: "tool:github_file:output", Trust: promptgen.TrustUntrusted, Content: output}})})
	}
	task.Transcript = append(task.Transcript, &pb.SessionMessage{Role: "assistant", Content: task.Result})
	rec, err := readiness.WriteSliceReceipt(t.Context(), state, p, []string{p.SliceID}, task, readiness.Recheck{HeadSHA: key.HeadSHA, BaseSHA: key.BaseSHA}, readiness.Dispatch{InboxID: "inbox-1", TaskID: task.Id, PlanID: p.SliceID}, time.Now())
	if err != nil || rec.GetStatus() != pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE {
		t.Fatalf("receipt: %v %v", rec, err)
	}
	return state, readiness.ReviewReport{Responsibility: r, Slices: []readiness.ReportSlice{{Plan: p, Receipt: rec, Task: task}}}
}

func nativeReportSnapshot(t *testing.T, h *hearth.Service, owner string) hearth.Snapshot {
	t.Helper()
	w := httptest.NewRecorder()
	h.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil), owner)
	if w.Code != http.StatusOK {
		t.Fatalf("snapshot: %d %s", w.Code, w.Body)
	}
	var snap hearth.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestNativeReviewReportR1PersistsOnceAcrossServicesAndRestart(t *testing.T) {
	n := bootHearthProgressNode(t, compute.NewMockProvider())
	state, report := nativeReportFixture(t, n)
	first := n.hearth
	second, err := n.openHearth(n.taskApprovalAPI())
	if err != nil {
		t.Fatal(err)
	}
	// Initialise both services at the same revision to exercise a competing node's stale write.
	nativeReportSnapshot(t, first, "user:alice")
	nativeReportSnapshot(t, second, "user:alice")
	if err := n.postReviewReport(t.Context(), state, report); err != nil {
		t.Fatal(err)
	}
	n.hearth = second
	// A stale service either refuses its write or refreshes and finds the report; it never adds a second one.
	_ = n.postReviewReport(t.Context(), state, report)
	if err := n.postReviewReport(t.Context(), state, report); err != nil {
		t.Fatal(err)
	}
	n.hearth, err = n.openHearth(n.taskApprovalAPI())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := n.postReviewReport(t.Context(), state, report); err != nil {
			t.Fatal(err)
		}
	}
	snap := nativeReportSnapshot(t, n.hearth, "user:alice")
	if len(snap.Deliveries) != 1 || len(snap.Artifacts) != 1 {
		t.Fatalf("duplicate report after reload: %+v", snap)
	}
	d, a := snap.Deliveries[0], snap.Artifacts[0]
	wantTurn := memory.ReviewReportTurnID(report.Responsibility.Id, report.Slices[0].Plan.ReviewKey(), []string{report.Slices[0].Plan.SliceID})
	if d.Turn != wantTurn {
		t.Fatalf("persisted identity = %q, want %q", d.Turn, wantTurn)
	}
	if exists, err := n.hearth.HasDelivery(t.Context(), "user:alice", "fern", wantTurn); err != nil || !exists {
		t.Fatalf("delivery identity not restored: %v %v", exists, err)
	}
	if d.Title != "Review of acme/app #7 (aaaaaaa)" || d.Bot != "fern" || d.Team != "workshop" || d.Artifact != a.ID || len(a.Versions) != 1 || len(a.Versions[0].Files) != 1 || a.Versions[0].Files[0].Format != "md" {
		t.Fatalf("bad delivery: %+v %+v", d, a)
	}
	w := httptest.NewRecorder()
	n.hearth.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth/artifacts/"+a.ID+"/1/md", nil), "user:alice")
	checkReportForms(t, report, w.Body.String(), d.Text, a.Versions[0].Text)
	for _, want := range []string{"Suggested outcome: request changes", "> The error is ignored.", "https://github.com/acme/app/blob/" + strings.Repeat("a", 40) + "/a.go#L2"} {
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) || !strings.Contains(d.Text, want) {
			t.Fatalf("missing report content %q: %d %s", want, w.Code, w.Body)
		}
	}
	if other := nativeReportSnapshot(t, n.hearth, "user:bob"); len(other.Deliveries) != 0 || len(other.Artifacts) != 0 {
		t.Fatal("another owner received the report")
	}
	w = httptest.NewRecorder()
	n.hearth.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth/artifacts/"+a.ID+"/1/md", nil), "user:bob")
	if w.Code == http.StatusOK {
		t.Fatal("another owner can download the report")
	}
}

func TestNativeReviewReportR1MalformedAndLocalOnly(t *testing.T) {
	n := bootHearthProgressNode(t, compute.NewMockProvider())
	state, report := nativeReportFixture(t, n)
	report.Slices[0].Task.WorkRestrictions = &pb.WorkRestrictions{LocalOnly: true}
	report.Slices[0].Task.Result = "Plain finding: check the ignored error."
	if err := n.postReviewReport(t.Context(), state, report); err != nil {
		t.Fatal(err)
	}
	snap := nativeReportSnapshot(t, n.hearth, "user:alice")
	if len(snap.Deliveries) != 1 || !snap.Deliveries[0].LocalOnly || len(snap.Artifacts) != 1 || !snap.Artifacts[0].Versions[0].LocalOnly {
		t.Fatal("local-only restriction lost")
	}
	w := httptest.NewRecorder()
	n.hearth.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth/artifacts/"+snap.Artifacts[0].ID+"/1/md", nil), "user:alice")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Status: Incomplete") || !strings.Contains(w.Body.String(), "Suggested outcome: not stated") || !strings.Contains(w.Body.String(), "```text\nPlain finding: check the ignored error.\n```\n") {
		t.Fatalf("fallback missing: %d %s", w.Code, w.Body)
	}
	page := snap.Artifacts[0].Versions[0].Text
	if !strings.Contains(page, "Status: Incomplete") || !strings.Contains(page, "```text\nPlain finding: check the ignored error.\n```\n") || snap.Deliveries[0].Text != page {
		t.Fatalf("plain page report missing: %s", page)
	}
}

func TestNativeReviewReportR1RefusesForeignHobAndChangedResponsibility(t *testing.T) {
	n := bootHearthProgressNode(t, compute.NewMockProvider())
	state, report := nativeReportFixture(t, n)
	r := report.Responsibility
	foreign := proto.Clone(r).(*pb.ReviewResponsibility)
	foreign.Id, foreign.BotId, foreign.Revision = "foreign-report", "foreign", 0
	var err error
	foreign, err = state.SaveResponsibility(t.Context(), foreign)
	if err != nil {
		t.Fatal(err)
	}
	report.Responsibility = foreign
	if err := n.postReviewReport(t.Context(), state, report); err == nil {
		t.Fatal("foreign Hob received report")
	}
	report.Responsibility = r
	changed := proto.Clone(r).(*pb.ReviewResponsibility)
	changed.ProfileVersion = "2.0.0"
	if _, err := state.SaveResponsibility(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	if err := n.postReviewReport(t.Context(), state, report); err == nil {
		t.Fatal("changed responsibility received old report")
	}
	if snap := nativeReportSnapshot(t, n.hearth, "user:alice"); len(snap.Deliveries) != 0 {
		t.Fatal("refused report was delivered")
	}
}

func checkReportForms(t *testing.T, report readiness.ReviewReport, attachment, delivery, version string) {
	t.Helper()
	_, full, err := readiness.RenderReviewReport(report)
	if err != nil || attachment != full {
		t.Fatalf("attachment differs from full report: %v %s", err, attachment)
	}
	page, err := readiness.RenderReviewReportPage(report, 12000)
	if err != nil || delivery != page || version != page || strings.HasPrefix(page, "# ") {
		t.Fatalf("page report missing: %v %q %q", err, delivery, version)
	}
}
