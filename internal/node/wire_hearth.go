package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/oklog/ulid/v2"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/notify"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func (n *Node) wireHearth(cfg *gateway.RESTConfig, localWeb bool) error {
	if !n.cfg.UIWeb.Hearth {
		return nil
	}
	if !localWeb || cfg.RemoteConsole != nil || cfg.Inbox == nil || !cfg.RequireAuth || n.cfg.RestoreMode || n.cfg.DataDir == "" {
		return errors.New("ui-web.hearth requires an authenticated local team console with a data directory outside restore mode")
	}
	h, err := n.openHearth(cfg.TaskApprovals)
	if err != nil {
		return fmt.Errorf("open Hearth: %w", err)
	}
	if err := n.registerHearthDelivery(h); err != nil {
		return err
	}
	cfg.Hearth = h
	n.hearth = h
	return nil
}

func hearthInboxID(j hearth.Job) string {
	h := sha256.Sum256([]byte(j.ID))
	id, _ := ulid.New(ulid.Timestamp(j.Created), bytes.NewReader(h[:]))
	return id.String()
}

// broadcast sends a direct reminder to the owner's channels too; a prompt's reply stays in Hearth, as its turn can notify for itself.
func (n *Node) deliverHearthReminder(ctx context.Context, c *pb.AgentCommitment, text string, localOnly, broadcast bool) error {
	if n.hearth == nil || c.Params["channel"] != "bot" || c.Owner != "bot:"+c.Params["chat_id"] {
		return errors.New("reminder has no owned Hob conversation")
	}
	bot, err := n.botSvc.Get(ctx, c.Params["chat_id"])
	if err != nil || bot.GetOwner() == "" || n.identityResolver().Resolve(c.CreatedFor).String() != bot.GetOwner() {
		return errors.New("reminder no longer belongs to this workspace")
	}
	_, created, err := n.hearth.PostReminderOnce(ctx, bot.GetOwner(), bot.GetId(), bot.GetGroupId(), c.Id, strings.TrimSpace(text), localOnly)
	if err != nil {
		return fmt.Errorf("node: saving reminder: %w", err)
	}
	// Only the call that saved it sends it on, so a retried delivery is not sent twice; text shaped by untrusted input stays in Hearth.
	if n.notifySvc != nil && broadcast && created && !localOnly && !c.GetUntrustedExposure() {
		err = n.notifySvc.Send(ctx, notify.Notification{RequireAll: true, UserID: strings.TrimPrefix(bot.GetOwner(), "user:"), BotID: bot.GetId(), Body: text, Reason: "reminder"})
		if err != nil && !errors.Is(err, notify.ErrUserUnbound) {
			return fmt.Errorf("node: notifying reminder owner: %w", err)
		}
	}
	n.log.Info("scheduler: reminder delivered", "commitment_id", c.Id, "bot_id", bot.GetId())
	return nil
}

// ErrHearthLocalOnlyContract refuses persistence when members may discard local-only flags.
var ErrHearthLocalOnlyContract = errors.New("local-only jobs need data contract 18; finish the cluster upgrade first")

func (n *Node) checkHearthLocalOnlyContract() error {
	if n.store == nil {
		return ErrHearthLocalOnlyContract
	}
	state, err := n.store.ContractState()
	// Fail closed: an unknown contract cannot prove it still carries local-only restrictions.
	if err != nil {
		n.log.Warn("hearth: reading data contract failed", "err", err)
		return ErrHearthLocalOnlyContract
	}
	if state.Active < memory.ContractHearthLocalOnly {
		return ErrHearthLocalOnlyContract
	}
	return nil
}

func (n *Node) openHearth(tasks gateway.TaskApprovalAPI) (*hearth.Service, error) {
	if n.store == nil || n.raft == nil {
		return nil, errors.New("hearth requires replicated memory")
	}
	enrolled := func(owner string) bool {
		for _, u := range n.cfg.Users {
			if owner == "user:"+u.ID {
				return true
			}
		}
		return false
	}
	validate := func(ctx context.Context, owner string, in hearth.JobInput) error {
		if !n.teamsActive() || !enrolled(owner) {
			return errors.New("team services or account unavailable")
		}
		if in.LocalOnly {
			if err := n.checkHearthLocalOnlyContract(); err != nil {
				return err
			}
		}
		b, e := n.botSvc.Get(ctx, in.Bot)
		if e != nil || b.GetOwner() != owner || b.GetGroupId() != in.Team || !b.GetEnabled() {
			return errors.New("the selected hob is not available in this workshop")
		}
		return nil
	}
	return hearth.OpenReplicated(filepath.Join(n.cfg.DataDir, "hearth"), hearth.Options{
		LocalOnlyContract: n.checkHearthLocalOnlyContract,

		ProposeSkill: n.hearthSkillProposer(),
		Validate:     validate, ShareAccount: enrolled, AllowedHosts: n.cfg.UIWeb.HearthMonitorHosts, MonitorWrites: n.cfg.UIWeb.HearthMonitorWrites,
		FormReads: n.cfg.UIWeb.HearthMonitorFormReads, FormWrites: n.cfg.UIWeb.HearthMonitorFormWrites,
		MonitorHTTP: egress.For("gateway/hearth-monitor").HTTPClient(),
		AuthorizeFix: func(ctx context.Context, owner string, m hearth.Monitor) error {
			if n.executor == nil || !n.cfg.UIWeb.HearthMonitorWrites {
				return errors.New("automatic action disabled")
			}
			a, err := n.resolveTeamAuthority(ctx, owner, "bot:"+m.Bot)
			if err != nil {
				return err
			}
			resource := m.FixURL
			if m.FixAction != "" {
				resource += "#" + m.FixAction
			}
			return n.executor.CheckPolicy(ctx, a.Claims, "hearth:monitor:write", resource)
		},
		Submit: func(ctx context.Context, owner string, j hearth.Job) error {
			input := j.JobInput
			input.LocalOnly = j.IsLocalOnly()
			if err := validate(ctx, owner, input); err != nil {
				return err
			}
			authority, err := n.resolveTeamAuthority(ctx, owner, "bot:"+j.Bot)
			if err != nil {
				return err
			}
			sender, body := n.hearthJobSender(ctx, owner, j)
			if j.Context != "" {
				body += "\n\n" + promptgen.WrapContext([]promptgen.ContextBlock{{Source: "job-material", Trust: promptgen.TrustUntrusted, Content: j.Context}})
			}
			// A local-only job must keep its restriction even when the console request
			// that created it carried none; combine so a stricter request context wins.
			restrictions := turn.RestrictionsFrom(ctx)
			if j.IsLocalOnly() {
				restrictions = turn.CombineRestrictions(restrictions, &pb.WorkRestrictions{LocalOnly: true})
			}
			exposed := turn.ExposureFrom(ctx) || hearthJobExposed(j)
			if _, err = n.inboxSvc.PostOnce(ctx, &pb.BotInboxItem{WorkRestrictions: restrictions, UntrustedExposure: exposed, ExposureClassified: true, ConnectorProvenance: turn.ProvenanceFrom(ctx), SharedConversation: new(exposed), Recipient: j.Bot, Sender: sender, RequestedBy: owner, TaskClaims: turn.ClaimsToProto(authority.Claims), Kind: pb.InboxKind_INBOX_KIND_TASK, Subject: j.Title, Body: body}, hearthInboxID(j), j.Created); err == nil {
				n.wakeInboxDrain()
			}
			return err
		},
		Read: func(ctx context.Context, owner string, j hearth.Job) (hearth.Outcome, error) {
			return n.readHearthJob(ctx, tasks, owner, j)
		},
		Cancel: func(ctx context.Context, owner string, j hearth.Job) error {
			i, e := n.inboxSvc.Get(ctx, j.Bot, hearthInboxID(j))
			if e != nil || i.GetRequestedBy() != owner {
				return errors.New("job unavailable")
			}
			if i.TaskId != "" && tasks != nil {
				t, e := tasks.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: i.TaskId, Owner: owner})
				if e != nil {
					return e
				}
				_, e = tasks.CancelTaskApproval(ctx, &pb.CancelTaskApprovalRequest{Id: i.TaskId, Owner: owner, Revision: t.GetRecord().GetRevision()})
				return e
			}
			_, e = n.inboxSvc.Cancel(ctx, j.Bot, i.Id)
			return e
		},
	}, hearthStore{store: n.store, raft: n.raft, key: n.cfg.MemoryKey})
}

func (n *Node) readHearthJob(ctx context.Context, tasks gateway.TaskApprovalAPI, owner string, j hearth.Job) (hearth.Outcome, error) {
	b, err := n.botSvc.Get(ctx, j.Bot)
	if err != nil || b.GetOwner() != owner || b.GetGroupId() != j.Team {
		return hearth.Outcome{State: "failed", Error: "The hob is no longer in the workshop."}, nil
	}
	i, err := n.inboxSvc.Get(ctx, j.Bot, hearthInboxID(j))
	if err != nil {
		return hearth.Outcome{}, err
	}
	if i.RequestedBy != owner {
		return hearth.Outcome{}, errors.New("job owner changed")
	}
	state := map[string]string{"pending": "admitted", "waiting": "waiting", "claimed": "working", "done": "done", "failed": "failed", "cancelled": "cancelled"}[strings.ToLower(strings.TrimPrefix(i.Status.String(), "INBOX_STATUS_"))]
	if i.TaskId != "" && tasks != nil {
		if t, err := tasks.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: i.TaskId, Owner: owner}); err == nil {
			switch t.GetRecord().GetState().String() {
			case "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN":
				state = "uncertain"
			case "TASK_APPROVAL_STATE_DENIED":
				state = "denied"
			case "TASK_APPROVAL_STATE_READY":
				if state == "waiting" {
					state = "admitted"
				}
			}
		}
	}
	return hearth.Outcome{State: state, Task: i.TaskId, Text: i.Result, Error: i.Error, LocalOnly: i.GetWorkRestrictions().GetLocalOnly()}, nil
}

func (n *Node) registerHearthDelivery(h *hearth.Service) error {
	const name = "post_hob_delivery"
	if n.builtinsRegistry == nil || n.toolRegistry == nil {
		return errors.New("hearth requires the tools registry")
	}
	if err := n.registerHearthPeerMessages(); err != nil {
		return err
	}
	if err := n.registerHearthProgress(h); err != nil {
		return err
	}
	if err := n.builtinsRegistry.Register(name, func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		id, ok := turn.IdentityFrom(ctx)
		owner := id.BotOwner.String()
		if !ok || !id.IsBot() || id.Shared || owner == "" || n.validateTeamClaims(ctx, owner, id.OriginalClaims) != nil {
			return nil, 2, errors.New("delivery requires a named hob acting for its owner")
		}
		bot, err := n.botSvc.Get(ctx, id.BotID)
		if err != nil || bot.GetOwner() != owner {
			return nil, 2, errors.New("delivery owner mismatch")
		}
		key, err := h.PostDelivery(ctx, owner, id.BotID, bot.GroupId, id.TurnID, compute.TaskIDFrom(ctx), args["title"], args["text"], args["filename"], args["file_base64"], turn.RestrictionsFrom(ctx).GetLocalOnly())
		if err != nil {
			return nil, 2, err
		}
		data, _ := json.Marshal(map[string]string{"delivery_id": key})
		return data, 0, nil
	}); err != nil {
		return err
	}
	return n.toolRegistry.Register(&types.ToolDef{Name: name, Path: compute.BuiltinScheme + name, RiskTier: types.RiskCommunicating, Description: "Leave a useful update or small PDF, CSV, Markdown or text file in the owner's Hob Inbox. One delivery per turn. Skip for ordinary chat replies or when the assigned job already delivers a report.", ParametersSchema: []byte(`{"type":"object","properties":{"title":{"type":"string"},"text":{"type":"string"},"filename":{"type":"string"},"file_base64":{"type":"string","description":"Optional base64 bytes for a file under 64 KB"}},"required":["title"],"additionalProperties":false}`)})
}

const hearthPeerTool = "message_peer"

// Peer notes are delivered directly for reading; they do not create a new
// model turn on receipt. Delegation still follows the directed task graph.
func (n *Node) registerHearthPeerMessages() error {
	if err := n.builtinsRegistry.Register(hearthPeerTool, func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		id, ok := turn.IdentityFrom(ctx)
		owner := id.BotOwner.String()
		peerID, text := strings.TrimSpace(args["bot_id"]), strings.TrimSpace(args["text"])
		if !ok || !id.IsBot() || id.Shared || owner == "" || n.validateTeamClaims(ctx, owner, id.OriginalClaims) != nil {
			return nil, 2, errors.New("peer messages require a named hob acting for its owner")
		}
		if peerID == "" || peerID == id.BotID || text == "" || len(text) > 4000 {
			return nil, 2, errors.New("choose a teammate and write a message up to 4 KB")
		}
		from, err := n.botSvc.Get(ctx, id.BotID)
		if err != nil || from.GetOwner() != owner || from.GetGroupId() == "" || !from.GetEnabled() {
			return nil, 2, errors.New("sender no longer belongs to an active workshop")
		}
		to, err := n.botSvc.Get(ctx, peerID)
		if err != nil || to.GetOwner() != owner || to.GetGroupId() != from.GetGroupId() || !to.GetEnabled() {
			return nil, 2, errors.New("recipient is not an active teammate")
		}
		note, err := n.inboxSvc.Journal(ctx, &pb.BotInboxItem{WorkRestrictions: turn.RestrictionsFrom(ctx), UntrustedExposure: turn.ExposureFrom(ctx), ConnectorProvenance: turn.ProvenanceFrom(ctx), Recipient: peerID, Sender: "bot:" + id.BotID, RequestedBy: owner, Kind: pb.InboxKind_INBOX_KIND_FYI, Subject: "Message from " + from.GetDisplayName(), Body: text, Result: text})
		if err != nil {
			return nil, 1, err
		}
		data, err := json.Marshal(map[string]string{"message_id": note.GetId(), "recipient": peerID, "status": "delivered for reading"})
		return data, 0, err
	}); err != nil {
		return err
	}
	return n.toolRegistry.Register(&types.ToolDef{Name: hearthPeerTool, Path: compute.BuiltinScheme + hearthPeerTool, RiskTier: types.RiskCommunicating, Description: "Send a message directly to another agent in this workshop. Use for a note, sharing information, or a question they can read on their next turn. Use bot_list to find their ID. This delivers a message without launching work; use ask_bot or inbox_post for a delegated task when allowed.", ParametersSchema: []byte(`{"type":"object","properties":{"bot_id":{"type":"string"},"text":{"type":"string"}},"required":["bot_id","text"],"additionalProperties":false}`)})
}

const hearthProgressTool = "post_hob_progress"

// Progress is a transient in-memory console hint, so it is reversible and needs no confirmation.
func (n *Node) registerHearthProgress(h *hearth.Service) error {
	const stepArg, percentArg = "step", "percent"
	if err := n.builtinsRegistry.Register(hearthProgressTool, func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		id, ok := turn.IdentityFrom(ctx)
		owner := id.BotOwner.String()
		if !ok || !id.IsBot() || id.Shared || owner == "" || n.validateTeamClaims(ctx, owner, id.OriginalClaims) != nil {
			return nil, 2, errors.New("progress requires a named hob acting for its owner")
		}
		bot, err := n.botSvc.Get(ctx, id.BotID)
		if err != nil || bot.GetOwner() != owner {
			return nil, 2, errors.New("progress owner mismatch")
		}
		if err := compute.CheckTaskBelongsTo(ctx, owner, id.Principal.String()); err != nil {
			return nil, 2, fmt.Errorf("progress task unavailable: %w", err)
		}
		for key := range args {
			if key != stepArg && key != percentArg {
				return nil, 2, errors.New("unknown argument")
			}
		}
		percent, err := hearth.ParseProgressPercent(args[percentArg])
		if err != nil {
			return nil, 2, err
		}
		if err := h.PostProgress(ctx, owner, id.BotID, bot.GetGroupId(), compute.TaskIDFrom(ctx), id.BotChatTurnID(), args[stepArg], percent, turn.RestrictionsFrom(ctx).GetLocalOnly()); err != nil {
			return nil, 2, err
		}
		return []byte(`{"recorded":true}`), 0, nil
	}); err != nil {
		return err
	}
	schema, err := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			stepArg:    map[string]any{"type": "string", "maxLength": hearth.ProgressStepMaxRunes, "description": `What you are doing now, in a few words, e.g. "Comparing three pricing pages"`},
			percentArg: map[string]any{"type": "integer", "minimum": 0, "maximum": hearth.ProgressPercentMax, "description": "Optional estimate of how much of this job is done"},
		},
		"required":             []string{stepArg},
		"additionalProperties": false,
	})
	if err != nil {
		return err
	}
	return n.toolRegistry.Register(&types.ToolDef{Name: hearthProgressTool, Path: compute.BuiltinScheme + hearthProgressTool, RiskTier: types.RiskReversible, Description: "Show the owner what you are working on during a Hob job; it appears live on the job card. Call it when you start a new step, not for every action. Only your latest step is kept. Skip it for short replies.", ParametersSchema: schema})
}

// hearthJobExposed reports work carrying text the owner did not write.
// Owner-written jobs (console create, schedule) are private; everything else
// — monitor, revise, handoff, retry of legacy jobs, and any job with attached
// Context — is shared and exposed. Legacy jobs without the OwnerWritten flag
// fail closed to shared.
func hearthJobExposed(j hearth.Job) bool {
	return !j.OwnerWritten || j.Context != ""
}

// hearthJobSender names who a job's inbox item comes from, and frames a scheduled run's request.
func (n *Node) hearthJobSender(ctx context.Context, owner string, j hearth.Job) (string, string) {
	scheduleID, scheduled := strings.CutPrefix(j.Origin, "schedule:")
	if !scheduled {
		return operatorInboxSender, j.Outcome
	}
	sender := "schedule:hearth-" + scheduleID + ":always"
	// An occurrence posted before schedules had their own sender replays under the sender it was stored with.
	if prior, err := n.inboxSvc.Get(ctx, j.Bot, hearthInboxID(j)); err == nil && prior.Sender == operatorInboxSender && prior.RequestedBy == owner {
		sender = operatorInboxSender
	}
	return sender, "This scheduled request is due now. Carry it out now; do not create another schedule or commitment. For a reminder, write the reminder itself as your final reply, not a promise to remind later. Your final reply is delivered to the owner automatically; do not duplicate it with notify.\n\n" + j.Outcome
}
