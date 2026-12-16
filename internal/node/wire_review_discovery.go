package node

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// reviewDiscoveryInput checks the schedule is the one the console wrote for its responsibility, owned by a bot.
func reviewDiscoveryInput(t *pb.ScheduledTaskRecord) (rules []string, err error) {
	if t == nil || !strings.HasPrefix(t.Owner, "bot:") || strings.TrimPrefix(t.Owner, "bot:") == "" {
		return nil, errors.New("review discovery: owned bot required")
	}
	p := t.Params
	if !strings.HasPrefix(p[readiness.ParamRequestedBy], "user:") || p[readiness.ParamRequestedBy] == "user:" || p[readiness.ParamResponsibility] == "" {
		return nil, errors.New("review discovery: owner and responsibility required")
	}
	if t.Id != readiness.DiscoveryScheduleID(p[readiness.ParamResponsibility]) {
		return nil, errors.New("review discovery: schedule is not bound to its responsibility")
	}
	if err = json.Unmarshal([]byte(p[readiness.ParamRules]), &rules); err != nil || len(rules) == 0 || len(rules) > readiness.MaxRulesPaths {
		return nil, errors.New("review discovery: bounded rules path list required")
	}
	return rules, nil
}

// reviewDiscoveryDeps are the firing's collaborators, so tests can drive it without a cluster.
type reviewDiscoveryDeps struct {
	open      func(context.Context, *pb.ScheduledTaskRecord) (reviewRun, error)
	schedules reviewScheduleStore
	discover  func(context.Context, reviewRun, readiness.DiscoveryInput) (readiness.DiscoveryResult, error)
	wake      func()
}

func (n *Node) runReviewDiscoveryTask(ctx context.Context, t *pb.ScheduledTaskRecord) error {
	if n.skipSwitchedOffRun(ctx, t) {
		return nil
	}
	if n.store == nil || n.raft == nil || n.githubSvc == nil || n.inboxSvc == nil {
		return errors.New("review discovery: native services unavailable")
	}
	return reviewDiscoveryDeps{open: n.openReviewRun, schedules: n.reviewSchedules(), wake: n.wakeInboxDrain, discover: func(ctx context.Context, run reviewRun, in readiness.DiscoveryInput) (readiness.DiscoveryResult, error) {
		d := readiness.Discovery{Lister: n.githubSvc, Dispatcher: n.reviewDispatcher(run.state), Active: run.state.ReviewAdmissionsActive}
		return d.Run(ctx, in)
	}}.fire(ctx, t)
}

func (d reviewDiscoveryDeps) fire(ctx context.Context, t *pb.ScheduledTaskRecord) error {
	rules, err := reviewDiscoveryInput(t)
	if err != nil {
		return err
	}
	run, err := d.open(ctx, t)
	if errors.Is(err, memory.ErrReviewNotFound) {
		// DECISION: a retired responsibility ID is never reused, so a schedule whose responsibility is gone can only be an orphan and removes itself.
		if err = d.schedules.remove(ctx, t.Id); err != nil {
			return fmt.Errorf("review discovery: responsibility is gone and its schedule could not be removed: %w", err)
		}
		return nil
	}
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(run.ctx, readiness.DiscoveryRunTimeout)
	defer cancel()
	out, err := d.discover(runCtx, run, readiness.DiscoveryInput{Responsibility: run.r, ReviewerLogin: run.login, RulesPaths: rules, Claims: run.claims, Cursor: t.Params[readiness.ParamCursor]})
	t.Params[readiness.ParamCursor], t.Params["last_dispatch_status"] = out.Cursor, out.Summary()
	if len(out.Queued) > 0 {
		d.wake()
	}
	if err != nil {
		return fmt.Errorf("native shadow review discovery: %w", err)
	}
	return nil
}
