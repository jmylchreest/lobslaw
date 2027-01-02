package node

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// registerReviewHandler is dormant until contract 13 is active, and the discovery schedule is only ever written by the console.
func (n *Node) registerReviewHandler() {
	_ = n.scheduler.Handlers().RegisterTask(readiness.HandlerRef, n.runReviewTask)
	_ = n.scheduler.Handlers().RegisterTask(readiness.DiscoveryHandlerRef, n.runReviewDiscoveryTask)
}

func reviewScheduleInput(t *pb.ScheduledTaskRecord) (readiness.DispatchInput, error) {
	var in readiness.DispatchInput
	if t == nil || !strings.HasPrefix(t.Owner, "bot:") || strings.TrimPrefix(t.Owner, "bot:") == "" {
		return in, errors.New("review schedule: owned bot required")
	}
	p := t.Params
	if !strings.HasPrefix(p["requested_by"], "user:") || p["requested_by"] == "user:" || p["responsibility"] == "" || p["repository"] == "" {
		return in, errors.New("review schedule: owner, responsibility and repository required")
	}
	pr, err := strconv.ParseUint(p["pr"], 10, 31)
	if err != nil || pr == 0 {
		return in, errors.New("review schedule: explicit PR required")
	}
	if err = json.Unmarshal([]byte(p["rules"]), &in.RulesPaths); err != nil || len(in.RulesPaths) == 0 || len(in.RulesPaths) > readiness.MaxRulesPaths {
		return in, errors.New("review schedule: bounded rules path list required")
	}
	in.Repository, in.PR = p["repository"], pr
	return in, nil
}

// reviewRun is what both review handlers need once the schedule's responsibility and owner are verified.
type reviewRun struct {
	ctx    context.Context
	state  *memory.ReviewStateStore
	r      *pb.ReviewResponsibility
	login  string
	claims *pb.Claims
}

// openReviewRun resolves the live responsibility and runs as its owner's bot; a missing responsibility is memory.ErrReviewNotFound.
func (n *Node) openReviewRun(ctx context.Context, t *pb.ScheduledTaskRecord) (reviewRun, error) {
	var run reviewRun
	if n.store == nil || n.raft == nil || n.githubSvc == nil || n.inboxSvc == nil {
		return run, errors.New("review schedule: native services unavailable")
	}
	state := memory.NewReviewStateStore(n.raft, n.store)
	if !state.ReviewAdmissionsActive() {
		return run, errors.New("review schedule: data contract 13 is not active")
	}
	owner, bot := t.Params[readiness.ParamRequestedBy], strings.TrimPrefix(t.Owner, "bot:")
	r, err := state.GetResponsibility(ctx, owner, bot, t.Params[readiness.ParamResponsibility])
	if err != nil {
		return run, err
	}
	if r.GetOwner() != owner || r.GetBotId() != bot {
		return run, errors.New("review schedule: responsibility ownership changed")
	}
	a, err := n.resolveTeamAuthority(ctx, owner, t.Owner)
	if err != nil {
		return run, err
	}
	// Connection management runs as the human; repository reads run as the bot under the owner's App credential and the per-bot repository gate.
	userCtx := turn.WithIdentity(ctx, turn.Identity{UserID: a.Claims.UserID, Principal: identity.Principal(owner), Roles: a.Claims.Roles, Scope: a.Claims.Scope})
	account, err := n.githubSvc.Status(userCtx)
	if err != nil {
		return run, err
	}
	if account.Login == "" {
		return run, errors.New("review schedule: GitHub App connection login unavailable")
	}
	ctx = turn.WithIdentity(ctx, turn.Identity{UserID: a.Claims.UserID, Principal: identity.Bot(bot), BotID: bot, BotOwner: identity.Principal(owner), Specialist: !a.Bot.IsCoordinator, Roles: a.Claims.Roles, Scope: a.Claims.Scope})
	return reviewRun{ctx: ctx, state: state, r: r, login: account.Login, claims: turn.ClaimsToProto(a.Claims)}, nil
}

func (n *Node) reviewDispatcher(state *memory.ReviewStateStore) readiness.Dispatcher {
	return readiness.Dispatcher{Reader: n.githubSvc, State: state, Inbox: n.inboxSvc, Active: state.ReviewAdmissionsActive, Task: func(ctx context.Context, owner, id string) (*pb.TaskApprovalRecord, error) {
		got, err := n.taskApprovalAPI().GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: id, Owner: owner})
		if err != nil {
			return nil, err
		}
		return got.Record, nil
	}, Report: func(ctx context.Context, report readiness.ReviewReport) error {
		return n.postReviewReport(ctx, state, report)
	}, ReportExists: func(ctx context.Context, owner, bot, id string) (bool, error) {
		if n.hearth == nil {
			return false, errors.New("review report: Hearth unavailable")
		}
		return n.hearth.HasDelivery(ctx, owner, bot, id)
	}}
}

func (n *Node) runReviewTask(ctx context.Context, t *pb.ScheduledTaskRecord) error {
	if n.skipSwitchedOffRun(ctx, t) {
		return nil
	}
	if n.store == nil || n.raft == nil || n.githubSvc == nil || n.inboxSvc == nil {
		return errors.New("review schedule: native services unavailable")
	}
	in, err := reviewScheduleInput(t)
	if err != nil {
		return err
	}
	run, err := n.openReviewRun(ctx, t)
	if err != nil {
		return err
	}
	in.Responsibility, in.ReviewerLogin, in.Claims = run.r, run.login, run.claims
	out, err := n.reviewDispatcher(run.state).Run(run.ctx, in)
	if err != nil {
		return fmt.Errorf("native shadow review: %w", err)
	}
	if len(out.Queued) > 0 {
		n.wakeInboxDrain()
	}
	return nil
}
