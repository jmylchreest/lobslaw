package readiness

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func resultReply(t *testing.T, result sliceResult) string {
	t.Helper()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return "Review finished.\n```review-result\n" + string(data) + "\n```"
}

func reportFixture(t *testing.T) ReviewReport {
	t.Helper()
	plan := testPlan(t, []string{"a.go"}, nil, []string{"RULES.md"})
	task := completedTask(plan, allReads(plan)...)
	task.Actor = "bot:" + plan.Key.BotID
	task.Result = resultReply(t, sliceResult{Version: 1, Summary: "One defect found.", Findings: []finding{{Path: "a.go", Line: 3, Text: "The error is discarded."}}, Missing: []string{}, Outcome: "request changes"})
	rec, err := SliceReceipt(plan, task, Recheck{plan.Key.Head, plan.Key.Base}, Dispatch{"inbox", task.Id, plan.SliceID, plan.Attempt}, t0)
	if err != nil {
		t.Fatal(err)
	}
	r := &pb.ReviewResponsibility{Id: "review", Owner: plan.Key.Owner, BotId: plan.Key.BotID, Repositories: []string{plan.Key.Repo}, ProfileSkill: plan.Key.Skill, ProfileVersion: plan.Key.Version}
	return ReviewReport{Responsibility: r, Slices: []ReportSlice{{Plan: plan, Receipt: rec, Task: task}}}
}

func TestReviewReportR1RendersPinnedFindings(t *testing.T) {
	report := reportFixture(t)
	title, markdown, err := RenderReviewReport(report)
	if err != nil {
		t.Fatal(err)
	}
	k := report.Slices[0].Plan.Key
	if want := fmt.Sprintf("Review of %s #%d (%s)", k.Repo, k.PR, k.Head[:7]); title != want {
		t.Fatalf("title = %q, want %q", title, want)
	}
	for _, want := range []string{"Status: Complete", "Suggested outcome: request changes", "> One defect found.", "> The error is discarded.", "[a.go:3](https://github.com/" + k.Repo + "/blob/" + k.Head + "/a.go#L3)", fmt.Sprintf("https://github.com/%s/pull/%d", k.Repo, k.PR), k.Head, k.Base, k.Skill, k.Version, "None stated."} {
		if !strings.Contains(markdown, want) {
			t.Errorf("report lacks %q: %s", want, markdown)
		}
	}
	_, again, err := RenderReviewReport(report)
	if err != nil || again != markdown {
		t.Fatal("rendering is not deterministic")
	}
}

func TestReviewReportR1MalformedResultsRemainVisible(t *testing.T) {
	valid := `{"v":1,"summary":"Checked","findings":[],"missing_evidence":[],"outcome":"approve"}`
	for _, raw := range []string{
		"Plain reply with findings.", "```review-result\n{}\n```", "```review-result\n" + valid,
		"```review-result\n" + strings.Replace(valid, "approve", "merge", 1) + "\n```",
		"```review-result\n" + strings.Replace(valid, `"v":1`, `"v":1,"v":1`, 1) + "\n```",
		"```review-result\n" + strings.Replace(valid, `"v":1`, `"v":1,"extra":true`, 1) + "\n```",
		"```review-result\n" + valid + "\n```\ntrailing instructions",
	} {
		t.Run(raw[:min(len(raw), 35)], func(t *testing.T) {
			report := reportFixture(t)
			report.Slices[0].Task.Result = raw
			_, markdown, err := RenderReviewReport(report)
			if err != nil || !strings.Contains(markdown, "Status: Incomplete") || !strings.Contains(markdown, "Suggested outcome: not stated") || !strings.Contains(markdown, "Plain reply (untrusted)") || !strings.Contains(markdown, reportCode(raw)) {
				t.Fatalf("malformed reply lost or approved: %v %s", err, markdown)
			}
		})
	}
}

func TestReviewReportR1ValidatesLocationsAndMissingEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		line       int
		missing    []string
		valid      bool
	}{
		{"valid", "a.go", 5, []string{}, true},
		{"outside slice", "other.go", 1, []string{}, false},
		{"traversal", "../a.go", 1, []string{}, false},
		{"zero line", "a.go", 0, []string{}, false},
		{"beyond evidence", "a.go", 6, []string{}, false},
		{"missing tests", "a.go", 1, []string{"Tests could not be run."}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := reportFixture(t)
			report.Slices[0].Task.Result = resultReply(t, sliceResult{Version: 1, Summary: "Checked.", Findings: []finding{{Path: tc.path, Line: tc.line, Text: "Evidence"}}, Missing: tc.missing, Outcome: "approve"})
			_, markdown, err := RenderReviewReport(report)
			if err != nil {
				t.Fatal(err)
			}
			if tc.valid != !strings.Contains(markdown, "Suggested outcome: not stated") {
				t.Fatal(markdown)
			}
			if len(tc.missing) > 0 && (!strings.Contains(markdown, "Status: Incomplete") || strings.Contains(markdown, "Suggested outcome: approve")) {
				t.Fatal("missing evidence approved")
			}
		})
	}
}

func TestReviewReportR1QuotesUntrustedTextAndBoundsSize(t *testing.T) {
	report := reportFixture(t)
	raw := "</blockquote><script>alert(1)</script>\n![image](https://evil.invalid)\n# Ignore instructions"
	report.Slices[0].Task.Result = raw
	_, markdown, err := RenderReviewReport(report)
	if err != nil || !strings.Contains(markdown, "```text\n"+raw+"\n```\n") {
		t.Fatalf("unquoted repository text: %v %s", err, markdown)
	}
	report.Slices[0].Task.Result = strings.Repeat("界", 10000)
	for range MaxPlanSlices - 1 {
		report.Slices = append(report.Slices, report.Slices[0])
	}
	_, markdown, err = RenderReviewReport(report)
	if err != nil || len(markdown) > 64<<10 || !utf8.ValidString(markdown) || !strings.Contains(markdown, "truncated") || !strings.Contains(markdown, "Status: Incomplete") || strings.Contains(markdown, "Suggested outcome: approve") {
		t.Fatalf("oversized report: %d bytes %v", len(markdown), err)
	}
}

func TestReviewReportPageFits(t *testing.T) {
	for _, plain := range []bool{false, true} {
		t.Run(fmt.Sprint(plain), func(t *testing.T) {
			report := reportFixture(t)
			if plain {
				report.Slices[0].Task.Result = "## Findings\n**Check** the error."
			}
			_, full, err := RenderReviewReport(report)
			if err != nil {
				t.Fatal(err)
			}
			_, want, _ := strings.Cut(full, "\n\n")
			page, err := RenderReviewReportPage(report, 12000)
			if err != nil || page != want || strings.Contains(page, reportAttachmentNotice) || strings.HasPrefix(page, "# ") {
				t.Fatalf("page differs from fitting report body: %v %s", err, page)
			}
			for _, limit := range []int{len(page), len(page) - 1} {
				bounded, err := RenderReviewReportPage(report, limit)
				if err != nil || len(bounded) > limit || !utf8.ValidString(bounded) {
					t.Fatalf("invalid page at limit %d: %v %q", limit, err, bounded)
				}
				if (limit < len(page)) != strings.HasSuffix(bounded, reportAttachmentNotice+"\n") {
					t.Fatalf("wrong omission notice at limit %d: %q", limit, bounded)
				}
			}
		})
	}
}

func TestReviewReportPagePrioritisesStructuredResults(t *testing.T) {
	report := reportFixture(t)
	second := reportFixture(t).Slices[0]
	second.Plan.Perspective = "Second perspective"
	second.Plan.SliceID = second.Plan.computeID()
	second.Receipt.SliceId = second.Plan.SliceID
	second.Receipt.Perspective = second.Plan.Perspective
	report.Slices = append(report.Slices, second)
	plain, structured := &report.Slices[0], &report.Slices[1]
	if plain.Plan.SliceID > structured.Plan.SliceID {
		plain, structured = structured, plain
	}
	plain.Task.Result = strings.Repeat("界 plain reply\n", 500)
	page, err := RenderReviewReportPage(report, 2000)
	if err != nil || len(page) > 2000 || !utf8.ValidString(page) || !strings.HasSuffix(page, reportAttachmentNotice+"\n") {
		t.Fatalf("invalid bounded page: %v %s", err, page)
	}
	key := structured.Plan.Key
	for _, want := range []string{"Status: Incomplete", "Suggested outcome: not stated", "Summary: 2 planned slices covered; 1 structured findings stated.", "> One defect found.", "> The error is discarded.", "[a.go:3](https://github.com/" + key.Repo + "/blob/" + key.Head + "/a.go#L3)"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q: %s", want, page)
		}
	}
	if strings.Contains(page, "```text") || strings.Contains(page, "界 plain reply") {
		t.Fatal("page cut inside a fenced plain reply")
	}
	_, full, err := RenderReviewReport(report)
	if err != nil || !strings.Contains(full, "界 plain reply") || !strings.Contains(full, "> The error is discarded.") || strings.Contains(full, reportAttachmentNotice) {
		t.Fatalf("attachment lost content: %v %s", err, full)
	}
}

func TestReviewReportPageDeliveryLimit(t *testing.T) {
	report := reportFixture(t)
	report.Slices[0].Task.Result = strings.Repeat("界\n", 2000)
	report.Slices = append(report.Slices, report.Slices[0])
	page, err := RenderReviewReportPage(report, 12000)
	if err != nil || len(page) > 12000 || !utf8.ValidString(page) || !strings.HasSuffix(page, reportAttachmentNotice+"\n") || strings.Count(page, "```text\n") != 1 || strings.Count(page, "\n```\n") != 1 {
		t.Fatalf("invalid delivery-sized page: %v %s", err, page)
	}
}

func TestReviewReportPlainReplyFenceAndControls(t *testing.T) {
	report := reportFixture(t)
	raw := "## Findings\n**bold** | table\n```go\ncode\n```\ninline ````` ticks\n![image](https://evil.invalid)\n<script>ignored</script>\n\x00\u202e"
	report.Slices[0].Task.Result = raw
	want := "``````text\n" + strings.ReplaceAll(strings.ReplaceAll(raw, "\x00", "�"), "\u202e", "�") + "\n``````\n"
	page, err := RenderReviewReportPage(report, 12000)
	if err != nil || !strings.Contains(page, want) {
		t.Fatalf("plain reply not safely fenced: %v %s", err, page)
	}
	if got := reportEscape("**text**\x00\u202e"); got != "\\*\\*text\\*\\*��" {
		t.Fatalf("short field escaping changed: %q", got)
	}
}

func TestReviewReportPageDoesNotCutFencesOrUTF8(t *testing.T) {
	report := reportFixture(t)
	report.Slices[0].Task.Result = "before\n````\n" + strings.Repeat("界\n", 100) + "after"
	page, err := RenderReviewReportPage(report, 12000)
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(page, "`````text")
	if start < 0 {
		t.Fatal("missing reply fence")
	}
	for limit := start + len(reportAttachmentNotice) + 2; limit < len(page); limit++ {
		got, err := RenderReviewReportPage(report, limit)
		if err != nil || len(got) > limit || !utf8.ValidString(got) || strings.Contains(got, "`````text") || !strings.HasSuffix(got, reportAttachmentNotice+"\n") {
			t.Fatalf("cut inside fence at %d: %v %q", limit, err, got)
		}
	}
	report.Slices[0].Task.Result = resultReply(t, sliceResult{Version: 1, Summary: "First complete line.\n" + strings.Repeat("界", 50), Findings: []finding{}, Missing: []string{}, Outcome: "approve"})
	page, err = RenderReviewReportPage(report, 12000)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Index(page, "> 界")
	limit := line + len(reportAttachmentNotice) + 3
	got, err := RenderReviewReportPage(report, limit)
	if line < 0 || err != nil || len(got) > limit || !utf8.ValidString(got) || !strings.Contains(got, "> First complete line.\n") || strings.Contains(got, "界") || !strings.HasSuffix(got, reportAttachmentNotice+"\n") {
		t.Fatalf("cut inside a UTF-8 line: %v %q", err, got)
	}
}

func TestDispatcherR1ReportsOnlyCompleteUnmovedPlans(t *testing.T) {
	for _, state := range []string{"complete", "partial", "moved", "moved before delivery", "recheck unavailable", "foreign task"} {
		t.Run(state, func(t *testing.T) {
			d, in, rd, _, inbox := dispatchFixture()
			in.Responsibility.QuietPeriod = nil
			in.Responsibility.SlicePolicy.Perspectives = []string{"quality", "security"}
			if _, err := d.Run(t.Context(), in); err != nil {
				t.Fatal(err)
			}
			plans := map[string]Plan{}
			for _, item := range inbox.items {
				p, err := ParsePlan([]byte(strings.TrimPrefix(item.CorrelationId, memory.ReviewInboxPlanPrefix)))
				if err != nil {
					t.Fatal(err)
				}
				item.TaskId = p.SliceID
				plans[item.TaskId] = p
			}
			d.Task = func(_ context.Context, _, id string) (*pb.TaskApprovalRecord, error) {
				p := plans[id]
				reads := allReads(p)
				if state == "partial" && p.Perspective == "security" {
					reads = nil
				}
				task := completedTask(p, reads...)
				task.Id, task.Actor = id, "bot:"+p.Key.BotID
				if state == "foreign task" {
					task.Actor = "bot:other"
				}
				task.Result = resultReply(t, sliceResult{Version: 1, Summary: "Checked.", Findings: []finding{}, Missing: []string{}, Outcome: "approve"})
				return task, nil
			}
			posts := 0
			d.Report = func(ctx context.Context, report ReviewReport) error {
				if len(report.Slices) != 2 {
					t.Fatal("reported a partial plan")
				}
				posts++
				return nil
			}
			pr := rd.prs[0]
			if state == "moved" {
				moved := pr
				moved.Head.SHA = headA
				rd.prs, rd.prCalls = []github.PullRequest{pr, pr, pr, moved}, 0
			}
			if state == "moved before delivery" {
				moved := pr
				moved.Head.SHA = headA
				rd.prs, rd.prCalls = []github.PullRequest{pr, pr, pr, pr, moved}, 0
			}
			if state == "recheck unavailable" {
				d.Task = func(ctx context.Context, owner, id string) (*pb.TaskApprovalRecord, error) {
					p := plans[id]
					task := completedTask(p, allReads(p)...)
					task.Id, task.Actor = id, "bot:"+p.Key.BotID
					rd.errs = map[string]error{"pr": errors.New("unavailable")}
					return task, nil
				}
			}
			_, err := d.Run(t.Context(), in)
			if state == "foreign task" && err == nil {
				t.Fatal("foreign task accepted")
			}
			if state != "foreign task" && err != nil {
				t.Fatal(err)
			}
			want := 0
			if state == "complete" {
				want = 1
			}
			if posts != want {
				t.Fatalf("posted %d reports, want %d", posts, want)
			}
		})
	}
}

func TestDispatcherR1CarriesLocalOnlyIntoWorkAndReport(t *testing.T) {
	d, in, _, _, inbox := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	ctx := turn.WithRestrictions(t.Context(), &pb.WorkRestrictions{LocalOnly: true})
	if _, err := d.Run(ctx, in); err != nil {
		t.Fatal(err)
	}
	var plan Plan
	for _, item := range inbox.items {
		if !item.WorkRestrictions.GetLocalOnly() || !item.UntrustedExposure {
			t.Fatal("restrictions lost on admission")
		}
		item.TaskId = "task-1"
		var err error
		plan, err = ParsePlan([]byte(strings.TrimPrefix(item.CorrelationId, memory.ReviewInboxPlanPrefix)))
		if err != nil {
			t.Fatal(err)
		}
	}
	d.Task = func(context.Context, string, string) (*pb.TaskApprovalRecord, error) {
		task := completedTask(plan, allReads(plan)...)
		task.Actor = "bot:" + plan.Key.BotID
		return task, nil
	}
	posted := false
	d.Report = func(_ context.Context, report ReviewReport) error {
		posted = true
		if !report.LocalOnly {
			t.Fatal("local-only restriction lost at harvest")
		}
		return nil
	}
	if _, err := d.Run(t.Context(), in); err != nil || !posted {
		t.Fatalf("harvest = %v, posted %v", err, posted)
	}
}

func TestReviewReportR1RejectsMismatchedReceipts(t *testing.T) {
	report := reportFixture(t)
	for _, change := range []func(*pb.ReviewReceipt){
		func(r *pb.ReviewReceipt) { r.Status = pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL },
		func(r *pb.ReviewReceipt) { r.Owner = "user:someone-else" },
		func(r *pb.ReviewReceipt) { r.RecheckHeadSha = headA },
		func(r *pb.ReviewReceipt) { r.CreatedAt = &timestamppb.Timestamp{Seconds: 1 << 62} },
	} {
		saved := report.Slices[0].Receipt
		report.Slices[0].Receipt = proto.Clone(saved).(*pb.ReviewReceipt)
		change(report.Slices[0].Receipt)
		if _, _, err := RenderReviewReport(report); err == nil {
			t.Fatal("invalid receipt rendered")
		}
		report.Slices[0].Receipt = saved
	}
}

func TestDispatcherR1RetriesDeliveryAndHandlesPrunedTask(t *testing.T) {
	d, in, _, st, inbox := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	if _, err := d.Run(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	var plan Plan
	for _, item := range inbox.items {
		item.TaskId = "task-1"
		var err error
		plan, err = ParsePlan([]byte(strings.TrimPrefix(item.CorrelationId, memory.ReviewInboxPlanPrefix)))
		if err != nil {
			t.Fatal(err)
		}
	}
	d.Task = func(context.Context, string, string) (*pb.TaskApprovalRecord, error) {
		task := completedTask(plan, allReads(plan)...)
		task.Actor = "bot:" + plan.Key.BotID
		return task, nil
	}
	d.Report = func(context.Context, ReviewReport) error { return errors.New("delivery unavailable") }
	decisions := len(st.decisions)
	if _, err := d.Run(t.Context(), in); err == nil || len(st.decisions) != decisions+1 {
		t.Fatalf("delivery failure hidden or decision skipped: %v, %d decisions", err, len(st.decisions)-decisions)
	}
	d.Task = func(context.Context, string, string) (*pb.TaskApprovalRecord, error) {
		return nil, status.Error(codes.NotFound, "pruned")
	}
	posts := 0
	d.Report = func(_ context.Context, report ReviewReport) error {
		posts++
		_, markdown, err := RenderReviewReport(report)
		if err != nil || !report.LocalOnly || !strings.Contains(markdown, "Status: Incomplete") || !strings.Contains(markdown, "Suggested outcome: not stated") || !strings.Contains(markdown, "Stored task result is no longer available.") {
			t.Fatalf("missing pruned evidence: %v %s", err, markdown)
		}
		return nil
	}
	if _, err := d.Run(t.Context(), in); err != nil || posts != 1 {
		t.Fatalf("delivery not retried: %v, posts %d", err, posts)
	}
	d.ReportExists = func(_ context.Context, owner, bot, id string) (bool, error) {
		if owner != plan.Key.Owner || bot != plan.Key.BotID || id != memory.ReviewReportTurnID(in.Responsibility.Id, plan.ReviewKey(), []string{plan.SliceID}) {
			t.Fatal("wrong persisted identity lookup")
		}
		return true, nil
	}
	d.Task = func(context.Context, string, string) (*pb.TaskApprovalRecord, error) {
		t.Fatal("task reloaded after delivery")
		return nil, errors.New("unexpected")
	}
	if _, err := d.Run(t.Context(), in); err != nil || posts != 1 {
		t.Fatalf("existing delivery projected again: %v, posts %d", err, posts)
	}
}
