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

// registerReviewHandler is dormant until an operator configures an explicit PR
// schedule and shadow responsibility. It neither seeds schedules nor activates state.
func (n *Node) registerReviewHandler() {
	_ = n.scheduler.Handlers().RegisterTask(readiness.HandlerRef, n.runReviewTask)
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

func (n *Node) runReviewTask(ctx context.Context, t *pb.ScheduledTaskRecord) error {
	if n.store == nil || n.raft == nil || n.githubSvc == nil || n.inboxSvc == nil {
		return errors.New("review schedule: native services unavailable")
	}
	in, err := reviewScheduleInput(t)
	if err != nil {
		return err
	}
	state := memory.NewReviewStateStore(n.raft, n.store)
	if !state.ReviewAdmissionsActive() {
		return errors.New("review schedule: data contract 13 is not active")
	}
	owner, bot := t.Params["requested_by"], strings.TrimPrefix(t.Owner, "bot:")
	r, err := state.GetResponsibility(ctx, owner, bot, t.Params["responsibility"])
	if err != nil {
		return err
	}
	if r.GetOwner() != owner || r.GetBotId() != bot {
		return errors.New("review schedule: responsibility ownership changed")
	}
	a, err := n.resolveTeamAuthority(ctx, owner, t.Owner)
	if err != nil {
		return err
	}
	// Connection management runs as the human. Repository reads run as the bot,
	// using that owner's App credential and the existing per-bot repository gate.
	userCtx := turn.WithIdentity(ctx, turn.Identity{UserID: a.Claims.UserID, Principal: identity.Principal(owner), Roles: a.Claims.Roles, Scope: a.Claims.Scope})
	account, err := n.githubSvc.Status(userCtx)
	if err != nil {
		return err
	}
	if account.Login == "" {
		return errors.New("review schedule: GitHub App connection login unavailable")
	}
	ctx = turn.WithIdentity(ctx, turn.Identity{UserID: a.Claims.UserID, Principal: identity.Bot(bot), BotID: bot, BotOwner: identity.Principal(owner), Specialist: !a.Bot.IsCoordinator, Roles: a.Claims.Roles, Scope: a.Claims.Scope})
	in.Responsibility, in.ReviewerLogin, in.Claims = r, account.Login, turn.ClaimsToProto(a.Claims)
	d := readiness.Dispatcher{Reader: n.githubSvc, State: state, Inbox: n.inboxSvc, Active: state.ReviewAdmissionsActive, Task: func(ctx context.Context, owner, id string) (*pb.TaskApprovalRecord, error) {
		got, err := n.taskApprovalAPI().GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: id, Owner: owner})
		if err != nil {
			return nil, err
		}
		return got.Record, nil
	}}
	out, err := d.Run(ctx, in)
	if err != nil {
		return fmt.Errorf("native shadow review: %w", err)
	}
	if len(out.Queued) > 0 {
		n.wakeInboxDrain()
	}
	return nil
}
