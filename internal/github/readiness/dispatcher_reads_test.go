package readiness

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// loggingReader records the order of pull request reads against task reads.
type loggingReader struct {
	*fakeReader
	log *[]string
}

func (l loggingReader) PullRequest(ctx context.Context, owner, repo string, n int) (github.PullRequest, error) {
	*l.log = append(*l.log, "pr")
	return l.fakeReader.PullRequest(ctx, owner, repo, n)
}

func TestDispatcherHarvestReadsThePullRequestOncePerRun(t *testing.T) {
	d, in, rd, st, inbox := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	in.Responsibility.SlicePolicy.Perspectives = []string{"quality", "security"}
	var log []string
	d.Reader = loggingReader{rd, &log}
	if _, err := d.Run(t.Context(), in); err != nil || inbox.posts != 2 {
		t.Fatalf("setup: posts=%d %v", inbox.posts, err)
	}
	plans := map[string]Plan{}
	n := 0
	for _, item := range inbox.items {
		n++
		item.TaskId = "task-" + string(rune('a'+n))
		p, err := ParsePlan([]byte(strings.TrimPrefix(item.CorrelationId, memory.ReviewInboxPlanPrefix)))
		if err != nil {
			t.Fatal(err)
		}
		plans[item.TaskId] = p
	}
	// Reading a task is the moment it is seen to be terminal, so the log shows what each recheck followed.
	finishedTasks := false
	d.Task = func(_ context.Context, _, id string) (*pb.TaskApprovalRecord, error) {
		log = append(log, "task")
		if !finishedTasks {
			return &pb.TaskApprovalRecord{Id: id, Owner: plans[id].Key.Owner, State: pb.TaskApprovalState_TASK_APPROVAL_STATE_RUNNING}, nil
		}
		task := completedTask(plans[id], allReads(plans[id])...)
		task.Id = id
		return task, nil
	}
	finishedTasks = false
	reads := func() int {
		log = nil
		if _, err := d.Run(t.Context(), in); err != nil {
			t.Fatal(err)
		}
		return strings.Count(strings.Join(log, ","), "pr")
	}
	running := reads()
	finishedTasks = true
	finishing := reads()
	if len(st.receipts) != 3 {
		t.Fatalf("want two slice receipts and the head marker, got %d", len(st.receipts))
	}
	if finishing != running+1 {
		t.Fatalf("two finished slices cost %d reads over the %d of a quiet run, want exactly one", finishing-running, running)
	}
	if lastTask := slices.Index(log, "task") + strings.Count(strings.Join(log, ","), "task") - 1; log[len(log)-1] != "pr" || log[lastTask] != "task" || slices.Contains(log[lastTask+1:len(log)-1], "pr") {
		t.Fatalf("the single recheck did not follow every task read: %v", log)
	}
	if done := reads(); done != running {
		t.Fatalf("a run with every receipt written re-read the pull request: %d reads against %d (log %v)", done, running, log)
	}
	for range 3 {
		if again := reads(); again != running {
			t.Fatalf("repeat firings kept reading: %d against %d", again, running)
		}
	}
}

var _ Reader = loggingReader{}
