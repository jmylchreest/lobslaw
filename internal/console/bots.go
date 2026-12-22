package console

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/bots"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type BotPatch struct {
	NotifyOwnerWhenExposed *bool                       `json:"notify_owner_when_exposed"`
	MessageCeilings        *map[string]*pb.ToolCeiling `json:"message_ceilings"`
	ExposedActions         *string                     `json:"exposed_actions"`
	ModelRole              *string                     `json:"model_role"`
	Revision               *uint64                     `json:"revision"`
	DisplayName            *string                     `json:"display_name"`
	Description            *string                     `json:"description"`
	Instructions           *string                     `json:"instructions"`
	Tools                  *[]string                   `json:"tools"`
	MayMessage             *[]string                   `json:"may_message"`
	Enabled                *bool                       `json:"enabled"`
	GroupID                *string                     `json:"group_id"`
}

func (s *Service) Bots(ctx context.Context, claims *types.Claims) ([]BotView, error) {
	owner, err := caller(ctx, claims)
	if err != nil {
		return nil, err
	}
	if s.cfg.Bots == nil {
		return nil, ErrUnavailable
	}
	if s.cfg.Groups != nil {
		if _, err := s.ensureOwnersTeam(ctx, owner); err != nil {
			s.log.Warn("console: ensure owner team", "err", err)
		}
	}
	records, err := s.cfg.Bots.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []BotView{}
	for _, r := range records {
		if bots.MayModify(r, owner) {
			out = append(out, s.botView(r))
		}
	}
	return out, nil
}
func (s *Service) Bot(ctx context.Context, claims *types.Claims, id string) (BotView, error) {
	rec, err := s.ownedBot(ctx, claims, id)
	if err != nil {
		return BotView{}, err
	}
	return s.botView(rec), nil
}
func (s *Service) CreateBot(ctx context.Context, claims *types.Claims, body BotView) (BotView, error) {
	owner, err := caller(ctx, claims)
	if err != nil {
		return BotView{}, err
	}
	if s.cfg.Bots == nil {
		return BotView{}, ErrUnavailable
	}
	groupID := strings.TrimSpace(body.GroupID)
	if groupID == "" {
		groupID, err = s.ensureOwnersTeam(ctx, owner)
		if err != nil {
			return BotView{}, err
		}
	}
	if _, err = s.ownedGroup(ctx, claims, groupID); err != nil {
		return BotView{}, err
	}
	if err = s.checkModelRole(body.ModelRole); err != nil {
		return BotView{}, err
	}
	rec, err := s.cfg.Bots.Put(ctx, &pb.BotRecord{NotifyOwnerWhenExposed: body.NotifyOwnerWhenExposed, MessageCeilings: body.MessageCeilings, Id: body.ID, ExposedActions: body.ExposedActions, ModelRole: body.ModelRole, DisplayName: body.DisplayName, Description: body.Description, Instructions: body.Instructions, Tools: body.Tools, MayMessage: body.MayMessage, Enabled: true, GroupId: groupID, Owner: owner, CreatedBy: owner}, 0)
	if err != nil {
		return BotView{}, err
	}
	s.audit(claims, "bot:create", rec.Id, rec.DisplayName)
	return s.botView(rec), nil
}
func (s *Service) UpdateBot(ctx context.Context, claims *types.Claims, id string, body BotPatch) (BotView, error) {
	rec, err := s.ownedBot(ctx, claims, id)
	if err != nil {
		return BotView{}, err
	}
	if body.Revision == nil || *body.Revision != rec.Revision {
		return BotView{}, fmt.Errorf("%w: bot changed; reload before saving", ErrConflict)
	}
	current := proto.Clone(rec).(*pb.BotRecord)
	if body.MessageCeilings != nil {
		current.MessageCeilings = *body.MessageCeilings
	}
	if body.NotifyOwnerWhenExposed != nil {
		current.NotifyOwnerWhenExposed = *body.NotifyOwnerWhenExposed
	}
	if body.ExposedActions != nil {
		current.ExposedActions = *body.ExposedActions
	}
	if body.ModelRole != nil {
		if err = s.checkModelRole(*body.ModelRole); err != nil {
			return BotView{}, err
		}
		current.ModelRole = *body.ModelRole
	}
	if body.DisplayName != nil {
		current.DisplayName = *body.DisplayName
	}
	if body.Description != nil {
		current.Description = *body.Description
	}
	if body.Instructions != nil {
		current.Instructions = *body.Instructions
	}
	if body.Tools != nil {
		current.Tools = *body.Tools
	}
	if body.MayMessage != nil {
		current.MayMessage = *body.MayMessage
	}
	if body.Enabled != nil {
		current.Enabled = *body.Enabled
	}
	if body.GroupID != nil {
		if current.IsCoordinator {
			return BotView{}, fmt.Errorf("%w: the coordinator belongs to its own team and cannot be moved; make another bot the coordinator there first", ErrInvalid)
		}
		if _, err = s.ownedGroup(ctx, claims, *body.GroupID); err != nil {
			return BotView{}, err
		}
		current.GroupId = *body.GroupID
	}
	updated, err := s.cfg.Bots.Put(ctx, current, *body.Revision)
	if err != nil {
		return BotView{}, err
	}
	s.audit(claims, "bot:update", id, updated.DisplayName)
	return s.botView(updated), nil
}
func (s *Service) DeleteBot(ctx context.Context, claims *types.Claims, id string) error {
	if _, err := s.ownedBot(ctx, claims, id); err != nil {
		return err
	}
	team, err := s.leadsTeam(ctx, id)
	if err != nil {
		return err
	}
	if team != "" {
		return fmt.Errorf("%w: %q still leads the team %q; give that team another coordinator or delete the team first", ErrConflict, id, team)
	}
	// DECISION: tombstone first so nothing new is claimed or fired while the cancellations land.
	if err := s.cfg.Bots.Delete(ctx, id); err != nil {
		return err
	}
	done, err := s.retireBotWork(ctx, id)
	s.audit(claims, "bot:delete", id, fmt.Sprintf("cancelled %d queued jobs and %d schedules; %d jobs left to finish", done.QueuedJobs, done.Schedules, done.HeldJobs))
	if err != nil {
		return fmt.Errorf("bot %q is deleted but its work was not fully cancelled: %w", id, err)
	}
	return nil
}

// checkModelRole accepts only a chain the operator configured; empty keeps the node's routing.
func (s *Service) checkModelRole(role string) error {
	if role == "" || slices.Contains(s.cfg.Chains, role) {
		return nil
	}
	return fmt.Errorf("%w: model_role %q is not a configured chain", ErrInvalid, role)
}

// botView offers the chains this node accepts, so a split deployment's picker matches the node that validates.
func (s *Service) botView(rec *pb.BotRecord) BotView {
	v := BotViewOf(rec)
	v.ModelRoleChoices = s.cfg.Chains
	return v
}
