package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// CommitmentHandlerRef matches node.AgentTurnHandlerRef so
// commitments created via this builtin dispatch through the same
// runCommitmentAsAgentTurn handler operator-defined commitments
// use. Single source of truth, single handler.
const CommitmentHandlerRef = turn.AgentTurnHandlerRef

// CommitmentConfig wires the commitment_create / list / cancel
// builtins. Same Store + Raft pattern as schedule_*.
type CommitmentConfig struct {
	Store           *memory.Store
	Raft            memoryRaftApplier
	HearthReminders bool
}

// RegisterCommitmentBuiltins installs commitment_create / list /
// cancel. One-shot due-at scheduling — the right primitive for
// "in 2 minutes message me" or "tomorrow at 9am check the
// weather". Use schedule_create for recurring jobs instead.
func RegisterCommitmentBuiltins(b *Builtins, cfg CommitmentConfig) error {
	if cfg.Store == nil || cfg.Raft == nil {
		return errors.New("commitment builtins: Store + Raft required")
	}
	if err := b.Register("commitment_create", newCommitmentCreateHandler(cfg.Raft, cfg.HearthReminders)); err != nil {
		return err
	}
	if err := b.Register("commitment_list", newCommitmentListHandler(cfg.Store)); err != nil {
		return err
	}
	return b.Register("commitment_cancel", newCommitmentCancelHandler(cfg.Store, cfg.Raft))
}

func CommitmentToolDefs() []*types.ToolDef {
	return []*types.ToolDef{
		{
			Name:        "commitment_create",
			Path:        compute.BuiltinScheme + "commitment_create",
			Description: "Run ONCE at a future time. 'In one minute', 'in an hour' and 'at 5 pm' are one-time requests unless the user explicitly asks to repeat them. When the reminder text is already known, use reminder (e.g. when='1m', reminder='Time to stretch.'); Hob delivers that exact message to the conversation and Inbox once when due. Use prompt only for work that can only be done at the due time. Confirm only after the call succeeds. Never substitute schedule_create for a one-time reminder, even if earlier conversation or memory used a recurring schedule.",
			ParametersSchema: []byte(`{
				"type": "object",
				"properties": {
					"when":   {"type": "string", "description": "Relative duration ('2m', '1h', '24h') or RFC3339 timestamp."},
					"prompt": {"type": "string", "description": "Work that can only be done at the due time. Use reminder when the text is already known."},
					"reminder": {"type": "string", "description": "Exact message to deliver later in Hob chat. Required instead of prompt when the reminder text is already known."},
					"reason": {"type": "string", "description": "Optional human-readable purpose."}
				},
				"required": ["when"],
				"additionalProperties": false
			}`),
			RiskTier:           types.RiskReversible,
			ConfirmWhenExposed: true,
		},
		{
			Name:        "commitment_list",
			Path:        compute.BuiltinScheme + "commitment_list",
			Description: "List commitments with their due time, prompt, and status. By default only PENDING (not-yet-fired) commitments are returned — already-delivered one-shots are hidden so the user isn't shown stale 'go to bed at 22:00' reminders the morning after. Pass include_history=true to see fired/done commitments too (useful when the user asks 'what did you remind me about yesterday'). Response includes hidden_count so you can mention there's history available without dumping it. Markdown-table renderable.",
			ParametersSchema: []byte(`{
				"type": "object",
				"properties": {
					"include_history": {"type": "boolean", "description": "Include already-fired (done) commitments. Default false — only pending entries are returned."}
				},
				"additionalProperties": false
			}`),
			RiskTier: types.RiskReversible,
		},
		{
			Name:        "commitment_cancel",
			Path:        compute.BuiltinScheme + "commitment_cancel",
			Description: "Cancel a pending commitment by id. Use when the user changes their mind ('actually never mind that reminder').",
			ParametersSchema: []byte(`{
				"type": "object",
				"properties": {
					"id": {"type": "string", "description": "Commitment ULID."}
				},
				"required": ["id"],
				"additionalProperties": false
			}`),
			RiskTier: types.RiskReversible,
		},
	}
}

func newCommitmentCreateHandler(raft memoryRaftApplier, hearthReminders bool) compute.BuiltinFunc {
	return func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		when := strings.TrimSpace(args["when"])
		if when == "" {
			return nil, 2, errors.New("commitment_create: when is required (duration or RFC3339)")
		}
		prompt := strings.TrimSpace(args["prompt"])
		reminder := strings.TrimSpace(args["reminder"])
		idn, _ := turn.IdentityFrom(ctx)
		if reminder != "" && !hearthReminders {
			return nil, 2, errors.New("commitment_create: direct Hob reminders are unavailable on this node")
		}
		if reminder != "" && (prompt != "" || len(reminder) > 2000 || idn.Channel != "bot" || idn.BotOwner.IsZero() || idn.UserID == "") {
			return nil, 2, errors.New("commitment_create: use a reminder message by itself, up to 2 KB, in an owned Hob conversation")
		}
		if prompt == "" && reminder == "" {
			return nil, 2, errors.New("commitment_create: supply a reminder message or a prompt")
		}
		if prompt != "" && reminder == "" && turn.ExposureFrom(ctx) {
			return nil, 2, errors.New("commitment_create: work cannot run unattended later after this conversation read outside content; if the reminder text is already known, call again with reminder; otherwise tell the user it can't be scheduled from this conversation")
		}
		userTZ := identityTimezone(ctx)
		dueAt, err := parseWhen(when, userTZ)
		if err != nil {
			return nil, 2, fmt.Errorf("commitment_create: %w", err)
		}
		relative, relativeErr := time.ParseDuration(when)
		if relativeErr == nil && relative > 0 && !idn.RequestedAt.IsZero() {
			dueAt = idn.RequestedAt.Add(relative)
		}
		late := dueAt.Before(time.Now())
		if late && (relativeErr != nil || relative <= 0 || idn.RequestedAt.IsZero()) {
			return nil, 2, fmt.Errorf("commitment_create: due time %s is in the past", formatTimeForUser(ctx, dueAt))
		}

		id := ids.New()
		// Auto-capture context from synthetic args injected by
		// agent.runToolCall. The originating user_id flows into
		// the commitment params + into the firing turn's prompt
		// as the notify target — the agent at fire time calls
		// `notify(text=...)` and the system routes via that user's
		// channel preferences. Channel + chat_id stay stored for
		// audit/debug visibility but aren't load-bearing for
		// delivery anymore.
		// From the context, not the args: a commitment records who it
		// is for and which chat it fires into, and a model that picks
		// those schedules work in someone else's name.
		identity, _ := turn.IdentityFrom(ctx)
		channel := identity.Channel
		chatID := identity.ChannelID
		userID := identity.UserID
		if userID != "" {
			prompt = fmt.Sprintf("This commitment was scheduled by user %q. The firing turn has no chat to auto-reply into — to deliver any reply, call notify(text=\"...\") and the system routes to whichever channels that user is subscribed to.\n\nYour task: %s", userID, prompt)
		}
		params := map[string]string{"prompt": prompt}
		if identity.Shared {
			params["shared"] = "true"
		}
		if reminder != "" {
			params["reminder"] = reminder
		}
		if channel != "" {
			params["channel"] = channel
		}
		if chatID != "" {
			params["chat_id"] = chatID
		}
		if userID != "" {
			params["user_id"] = userID
		}
		stampChatSchedule(params, identity)
		c := &lobslawv1.AgentCommitment{
			WorkRestrictions:    turn.RestrictionsFrom(ctx),
			UntrustedExposure:   turn.ExposureFrom(ctx),
			ConnectorProvenance: turn.ProvenanceFrom(ctx), Id: id,
			DueAt:      timestamppb.New(dueAt),
			Trigger:    "time",
			Reason:     args["reason"],
			Status:     "pending",
			HandlerRef: CommitmentHandlerRef,
			Params:     params,
			CreatedFor: userID,
			Owner:      identityOwner(ctx),
		}
		if err := proposeCommitment(ctx, raft, lobslawv1.LogOp_LOG_OP_PUT, c); err != nil {
			return nil, 1, fmt.Errorf("commitment_create: %w", err)
		}
		result := map[string]any{"id": id, "due_at": formatTimeForUser(ctx, dueAt), "due_now": late}
		if late {
			result["note"] = "The requested time has passed. The reminder will run now."
		}
		out, _ := json.Marshal(result)
		return out, 0, nil
	}
}

func newCommitmentListHandler(store *memory.Store) compute.BuiltinFunc {
	return func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		includeHistory := false
		if raw, ok := args["include_history"]; ok && raw != "" {
			b, err := strconv.ParseBool(raw)
			if err != nil {
				return nil, 2, fmt.Errorf("commitment_list: include_history must be a boolean: %w", err)
			}
			includeHistory = b
		}
		type view struct {
			ID     string `json:"id"`
			DueAt  string `json:"due_at"`
			Reason string `json:"reason,omitempty"`
			Prompt string `json:"prompt,omitempty"`
			Status string `json:"status"`
		}
		var out []view
		hidden := 0
		err := store.ForEach(memory.BucketCommitments, func(_ string, raw []byte) error {
			var c lobslawv1.AgentCommitment
			if err := proto.Unmarshal(raw, &c); err != nil {
				return nil
			}
			// Someone else's commitment is not this caller's business,
			// and it must not even reach the hidden counter — that
			// would leak how many other people have things scheduled.
			if !ownedByCaller(ctx, c.Owner) {
				return nil
			}
			// Default-hide anything that's not actively pending. The
			// scheduler stamps fired commitments to "done"; older or
			// custom states (cancelled, errored, etc.) are also
			// uninteresting to the agent's "what's still on the slate"
			// view by default — opt in with include_history.
			if !includeHistory && c.Status != "pending" {
				hidden++
				return nil
			}
			v := view{
				ID:     c.Id,
				Reason: c.Reason,
				Prompt: c.Params["prompt"],
				Status: c.Status,
			}
			if c.DueAt != nil {
				v.DueAt = formatTimeForUser(ctx, c.DueAt.AsTime())
			}
			out = append(out, v)
			return nil
		})
		if err != nil {
			return nil, 1, fmt.Errorf("commitment_list: %w", err)
		}
		payload, _ := json.Marshal(map[string]any{
			"count":           len(out),
			"hidden_count":    hidden,
			"include_history": includeHistory,
			"commitments":     out,
		})
		return payload, 0, nil
	}
}

func newCommitmentCancelHandler(store *memory.Store, raft memoryRaftApplier) compute.BuiltinFunc {
	return func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		id := strings.TrimSpace(args["id"])
		if id == "" {
			return nil, 2, errors.New("commitment_cancel: id is required")
		}
		// Cancellation is a write, and ids are guessable — commitment_list
		// hands them out. Refusing looks identical to "no such
		// commitment" so this cannot be used to probe for another
		// person's schedule.
		if err := cancelOwnedCommitment(ctx, store, raft, id); err != nil {
			code := 1
			if errors.Is(err, errNoPendingCommitment) || errors.Is(err, memory.ErrClaimConflict) {
				code = 2
			}
			return nil, code, fmt.Errorf("commitment_cancel: %w", err)
		}
		out, _ := json.Marshal(map[string]any{"id": id, "cancelled": true})
		return out, 0, nil
	}
}

// parseWhen accepts:
//   - A Go duration ("2m", "1h", "24h") — added to time.Now().
//   - A full RFC3339 timestamp with offset ("2026-04-30T09:00:00+01:00",
//     "...Z") — taken as the absolute UTC moment regardless of TZ.
//   - A naked wall-clock timestamp without offset ("2026-04-30T09:00:00")
//     — interpreted in userTZ (when supplied) or UTC (fallback).
//
// userTZ is the IANA zone the user prefers (resolved via the
// turn identity). Empty → UTC, which matches the
// historical behaviour for callers that haven't plumbed TZ context.
//
// All returned times are converted to UTC before being stored —
// the system operates on UTC; only display is timezone-driven.
var rfc3339Hint = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T`)
var rfc3339WithOffset = regexp.MustCompile(`(?:Z|[+-]\d{2}:\d{2})$`)

func parseWhen(when, userTZ string) (time.Time, error) {
	w := strings.TrimSpace(when)
	if rfc3339Hint.MatchString(w) {
		if rfc3339WithOffset.MatchString(w) {
			t, err := time.Parse(time.RFC3339, w)
			if err != nil {
				return time.Time{}, fmt.Errorf("invalid RFC3339 timestamp %q: %w", w, err)
			}
			return t.UTC(), nil
		}
		// Naked wall-clock — interpret in the user's TZ.
		loc := time.UTC
		if userTZ != "" {
			if l, err := time.LoadLocation(userTZ); err == nil {
				loc = l
			}
		}
		t, err := time.ParseInLocation("2006-01-02T15:04:05", w, loc)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid wall-clock timestamp %q (use RFC3339 with offset, or naked YYYY-MM-DDTHH:MM:SS): %w", w, err)
		}
		return t.UTC(), nil
	}
	d, err := time.ParseDuration(w)
	if err != nil {
		return time.Time{}, fmt.Errorf("when %q is neither a Go duration ('2m', '1h') nor a timestamp", w)
	}
	return time.Now().UTC().Add(d), nil
}

// identityOwner is the canonical principal to stamp on a record the
// turn is creating. Empty for an anonymous turn, which writes an
// unowned record — actionable by anyone, exactly like the records that
// predate ownership.
func identityOwner(ctx context.Context) string {
	turn, _ := turn.IdentityFrom(ctx)
	return turn.Principal.String()
}

// ownedByCaller reports whether this turn may see or act on a record
// with the given owner.
//
// An unowned record is actionable by nobody. The carve-out that made
// one actionable by everybody existed for commitments scheduled before
// the owner field, and lobslaw has never been deployed, so that
// population is empty. Nothing writes an empty owner now — every
// Claims construction yields one — which makes an unowned commitment a
// bug upstream rather than a historical artefact.
func ownedByCaller(ctx context.Context, owner string) bool {
	if owner == "" {
		return false
	}
	turn, ok := turn.IdentityFrom(ctx)
	if !ok || turn.Principal.IsZero() {
		return false
	}
	return owner == turn.Principal.String()
}

var errNoPendingCommitment = errors.New("no pending commitment with that id")

func cancelOwnedCommitment(ctx context.Context, store *memory.Store, raft memoryRaftApplier, id string) error {
	if store != nil {
		c, err := ownedCommitment(ctx, store, id)
		if err != nil {
			return err
		}
		if c == nil {
			return errNoPendingCommitment
		}
		if c.Params[turn.ChatScheduleTurnParam] != "" {
			caller, _ := turn.IdentityFrom(ctx)
			if c.Params["requested_by"] != requesterLabel(caller) {
				return errNoPendingCommitment
			}
			raw, err := memory.CommitmentCancellation(c, time.Now())
			if err != nil {
				return err
			}
			result, err := raft.ApplyOrForward(ctx, raw, writeApplyTimeout)
			if err == nil {
				err, _ = result.(error)
			}
			return err
		}
	}
	return proposeCommitment(ctx, raft, lobslawv1.LogOp_LOG_OP_DELETE, &lobslawv1.AgentCommitment{Id: id})
}

// ownedCommitment loads a commitment this turn owns; nil when it is missing or someone else's.
func ownedCommitment(ctx context.Context, store *memory.Store, id string) (*lobslawv1.AgentCommitment, error) {
	raw, err := store.Get(memory.BucketCommitments, id)
	if err != nil {
		if memory.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var c lobslawv1.AgentCommitment
	if err := proto.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("unmarshal commitment %q: %w", id, err)
	}
	if !ownedByCaller(ctx, c.Owner) {
		return nil, nil
	}
	return &c, nil
}

// proposeCommitment writes a commitment PUT or DELETE through raft.
func proposeCommitment(ctx context.Context, raft memoryRaftApplier, op lobslawv1.LogOp, c *lobslawv1.AgentCommitment) error {
	data, err := proto.Marshal(&lobslawv1.LogEntry{
		Op:      op,
		Id:      c.Id,
		Payload: &lobslawv1.LogEntry_Commitment{Commitment: c},
	})
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	resp, err := raft.ApplyOrForward(ctx, data, writeApplyTimeout)
	if err != nil {
		return fmt.Errorf("raft apply: %w", err)
	}
	if ferr, ok := resp.(error); ok && ferr != nil {
		return fmt.Errorf("raft apply: %w", ferr)
	}
	return nil
}
