package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/internal/watch"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// WatchConfig wires the watch builtins. Same Store + Raft pattern as commitments.
type WatchConfig struct {
	Store *memory.Store
	Raft  memoryRaftApplier
	// Active reports whether the cluster's data contract stores watch state.
	Active func() bool
	// Reachable is the routing the watch's messages will take, checked for the creating turn's user and chat.
	Reachable func(ctx context.Context, user, channel, chatID string) error
}

// RegisterWatchBuiltins installs watch_create / list / cancel and the probe's watch_report.
func RegisterWatchBuiltins(b *Builtins, cfg WatchConfig) error {
	if cfg.Store == nil || cfg.Raft == nil || cfg.Active == nil || cfg.Reachable == nil {
		return errors.New("watch builtins: Store, Raft, Active and Reachable required")
	}
	if err := b.Register("watch_create", newWatchCreateHandler(cfg)); err != nil {
		return err
	}
	if err := b.Register("watch_list", newWatchListHandler(cfg.Store)); err != nil {
		return err
	}
	if err := b.Register("watch_cancel", newWatchCancelHandler(cfg.Store, cfg.Raft)); err != nil {
		return err
	}
	return b.Register("watch_report", watchReport)
}

// WatchToolDefs returns the LLM-facing definitions for the watch builtins.
func WatchToolDefs() []*types.ToolDef {
	return []*types.ToolDef{
		{
			Name: "watch_create",
			Path: compute.BuiltinScheme + "watch_create",
			Description: fmt.Sprintf("Watch something over time and message the user ONLY when it changes: 'tell me when the flight drops below £200', 'let me know when the PR is merged'. "+
				"Each check runs prompt as a fresh agent turn that ends by calling %s; the system compares the reported state with the previous one, stays silent when it is unchanged and checks less often each quiet time (up to every %s). "+
				"The user is told when it changes, if checks keep failing, and when the watch expires. "+
				"For one reminder at a known time use commitment_create; for a report on a fixed schedule whether or not anything changed use schedule_create.",
				watch.ReportTool, watch.MaxInterval),
			ParametersSchema: fmt.Appendf(nil, `{
				"type": "object",
				"properties": {
					"subject":      {"type": "string", "description": "Short noun phrase the messages use, e.g. 'the BA117 fare'."},
					"prompt":       {"type": "string", "description": "What to check and which single fact to report, e.g. 'Find the cheapest economy fare for BA117 LHR-JFK on 3 March; state is the price like £212.00'."},
					"every":        {"type": "string", "description": "Base interval as a Go duration. Default %s, clamped to %s..%s."},
					"until":        {"type": "string", "description": "When to stop: a duration such as '168h' or an RFC3339 timestamp. Default %s from now, at most %s."},
					"max_failures": {"type": "integer", "description": "Consecutive failed checks before the watch stops and says so. Default %d, at most %d."}
				},
				"required": ["subject", "prompt"],
				"additionalProperties": false
			}`, watch.DefaultInterval, watch.MinInterval, watch.MaxInterval, watch.DefaultLifetime, watch.MaxLifetime,
				watch.DefaultMaxFailures, watch.MaxFailuresLimit),
			RiskTier:           types.RiskReversible,
			ConfirmWhenExposed: true,
		},
		{
			Name:        "watch_list",
			Path:        compute.BuiltinScheme + "watch_list",
			Description: "List the user's watches with their last observation, when it last changed and when the next check is. Use it to answer 'are you still watching that?' from the record rather than from memory. Pass include_ended=true to also show watches that expired or stopped after repeated failures.",
			ParametersSchema: []byte(`{
				"type": "object",
				"properties": {
					"include_ended": {"type": "boolean", "description": "Include watches that have ended. Default false."}
				},
				"additionalProperties": false
			}`),
			RiskTier: types.RiskReversible,
		},
		{
			Name:        "watch_cancel",
			Path:        compute.BuiltinScheme + "watch_cancel",
			Description: "Stop an active watch by id (from watch_list) when the user no longer wants it.",
			ParametersSchema: []byte(`{
				"type": "object",
				"properties": {
					"id": {"type": "string", "description": "Watch id."}
				},
				"required": ["id"],
				"additionalProperties": false
			}`),
			RiskTier: types.RiskReversible,
		},
		{
			Name: "watch_report",
			Path: compute.BuiltinScheme + "watch_report",
			Description: fmt.Sprintf("End a scheduled watch check by reporting what you observed. Only works during a watch check. "+
				"state is ONE short canonical fact in a fixed shape, e.g. 'price: £212.00' or 'status: open': no prose, no timestamps, no hedging, at most %d bytes. "+
				"Only a change to state counts as news, so report it exactly as last time unless the fact itself changed. summary is the sentence the user receives if it did.",
				watch.MaxObservationBytes),
			ParametersSchema: []byte(`{
				"type": "object",
				"properties": {
					"state":   {"type": "string", "description": "The canonical observed fact."},
					"summary": {"type": "string", "description": "One sentence for the user if the state changed."}
				},
				"required": ["state"],
				"additionalProperties": false
			}`),
			RiskTier: types.RiskReversible,
		},
	}
}

func newWatchCreateHandler(cfg WatchConfig) compute.BuiltinFunc {
	return func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		if !cfg.Active() {
			return nil, 1, fmt.Errorf("watch_create: %w", watch.ErrDormant)
		}
		subject, prompt := strings.TrimSpace(args["subject"]), strings.TrimSpace(args["prompt"])
		if subject == "" || prompt == "" {
			return nil, 2, errors.New("watch_create: subject and prompt are required")
		}
		owner := identityOwner(ctx)
		// An unowned record is actionable by nobody, so it could never be listed or stopped.
		if owner == "" {
			return nil, 2, errors.New("watch_create: a watch needs an identified owner")
		}
		now := time.Now()
		spec, err := watchSpecFromArgs(ctx, args, now)
		if err != nil {
			return nil, 2, fmt.Errorf("watch_create: %w", err)
		}

		identity, _ := turn.IdentityFrom(ctx)
		if err := cfg.Reachable(ctx, identity.UserID, identity.Channel, identity.ChannelID); err != nil {
			return nil, 1, fmt.Errorf("watch_create: %w (%w)", watch.ErrUnreachable, err)
		}
		params := map[string]string{watch.ParamPrompt: prompt}
		if identity.Shared {
			params["shared"] = "true"
		}
		if identity.Channel != "" {
			params[watch.ParamChannel] = identity.Channel
		}
		if identity.ChannelID != "" {
			params[watch.ParamChatID] = identity.ChannelID
		}
		spec.SetParams(params)
		c := &lobslawv1.AgentCommitment{
			WorkRestrictions:    turn.RestrictionsFrom(ctx),
			UntrustedExposure:   turn.ExposureFrom(ctx),
			ConnectorProvenance: turn.ProvenanceFrom(ctx), Id: ids.New(),
			// Due now: the first check sets the baseline every later one is compared with.
			DueAt:      timestamppb.New(now),
			Trigger:    "time",
			Reason:     subject,
			Status:     "pending",
			HandlerRef: watch.HandlerRef,
			Params:     params,
			CreatedFor: identity.UserID,
			Owner:      owner,
		}
		if err := proposeCommitment(ctx, cfg.Raft, lobslawv1.LogOp_LOG_OP_PUT, c); err != nil {
			return nil, 1, fmt.Errorf("watch_create: %w", err)
		}
		out, _ := json.Marshal(map[string]any{
			"id":           c.Id,
			"every":        spec.Interval.String(),
			"until":        formatTimeForUser(ctx, spec.ExpiresAt),
			"max_failures": spec.MaxFailures,
		})
		return out, 0, nil
	}
}

// watchSpecFromArgs parses the optional cadence arguments; zero values take the defaults.
func watchSpecFromArgs(ctx context.Context, args map[string]string, now time.Time) (watch.Spec, error) {
	var interval time.Duration
	if raw := strings.TrimSpace(args["every"]); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return watch.Spec{}, fmt.Errorf("every %q is not a duration like '30m' or '2h'", raw)
		}
		interval = d
	}
	var expiresAt time.Time
	if raw := strings.TrimSpace(args["until"]); raw != "" {
		t, err := parseWhen(raw, identityTimezone(ctx))
		if err != nil {
			return watch.Spec{}, fmt.Errorf("until: %w", err)
		}
		expiresAt = t
	}
	var maxFailures uint32
	if raw := strings.TrimSpace(args["max_failures"]); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return watch.Spec{}, fmt.Errorf("max_failures %q is not a positive integer", raw)
		}
		maxFailures = uint32(n)
	}
	return watch.NewSpec(interval, expiresAt, maxFailures, now)
}

func newWatchListHandler(store *memory.Store) compute.BuiltinFunc {
	return func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		includeEnded := false
		if raw := args["include_ended"]; raw != "" {
			b, err := strconv.ParseBool(raw)
			if err != nil {
				return nil, 2, fmt.Errorf("watch_list: include_ended must be a boolean: %w", err)
			}
			includeEnded = b
		}
		type view struct {
			ID              string `json:"id"`
			Subject         string `json:"subject"`
			Status          string `json:"status"`
			LastObservation string `json:"last_observation,omitempty"`
			LastChanged     string `json:"last_changed,omitempty"`
			LastChecked     string `json:"last_checked,omitempty"`
			NextCheck       string `json:"next_check,omitempty"`
			Every           string `json:"every,omitempty"`
			CurrentInterval string `json:"current_interval,omitempty"`
			Until           string `json:"until,omitempty"`
			FailedChecks    uint32 `json:"failed_checks,omitempty"`
			LastFailure     string `json:"last_failure,omitempty"`
		}
		var out []view
		ended := 0
		err := store.ForEach(memory.BucketCommitments, func(_ string, raw []byte) error {
			var c lobslawv1.AgentCommitment
			if err := proto.Unmarshal(raw, &c); err != nil {
				return nil
			}
			if c.HandlerRef != watch.HandlerRef || !ownedByCaller(ctx, c.Owner) {
				return nil
			}
			active := c.Status == "pending"
			if !active {
				ended++
				if !includeEnded {
					return nil
				}
			}
			st := c.GetWatch()
			v := view{
				ID: c.Id, Subject: c.Reason, Status: watchStatus(&c), LastObservation: st.GetObservation(),
				FailedChecks: st.GetFailedRuns(), LastFailure: st.GetLastFailure(),
			}
			if st.GetLastChanged() != nil {
				v.LastChanged = formatTimeForUser(ctx, st.LastChanged.AsTime())
			}
			if st.GetLastChecked() != nil {
				v.LastChecked = formatTimeForUser(ctx, st.LastChecked.AsTime())
			}
			if st.GetBaseInterval() != nil {
				v.Every = st.BaseInterval.AsDuration().String()
			}
			if st.GetInterval() != nil {
				v.CurrentInterval = st.Interval.AsDuration().String()
			}
			if st.GetExpiresAt() != nil {
				v.Until = formatTimeForUser(ctx, st.ExpiresAt.AsTime())
			}
			if v.Status == "watching" && c.DueAt != nil {
				v.NextCheck = formatTimeForUser(ctx, c.DueAt.AsTime())
			}
			out = append(out, v)
			return nil
		})
		if err != nil {
			return nil, 1, fmt.Errorf("watch_list: %w", err)
		}
		payload, _ := json.Marshal(map[string]any{
			"count":       len(out),
			"ended_count": ended,
			"watches":     out,
		})
		return payload, 0, nil
	}
}

func watchStatus(c *lobslawv1.AgentCommitment) string {
	switch {
	case c.Status == "pending" && c.GetWatch().GetStopAttempts() > 0:
		return "stopping"
	case c.Status == "pending":
		return "watching"
	case c.GetWatch().GetStoppedReason() != "":
		return c.Watch.StoppedReason
	default:
		return c.Status
	}
}

func newWatchCancelHandler(store *memory.Store, raft memoryRaftApplier) compute.BuiltinFunc {
	return func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		id := strings.TrimSpace(args["id"])
		if id == "" {
			return nil, 2, errors.New("watch_cancel: id is required")
		}
		c, err := ownedCommitment(ctx, store, id)
		if err != nil {
			return nil, 1, fmt.Errorf("watch_cancel: %w", err)
		}
		// One answer for missing, ended and someone else's, so ids cannot be probed.
		if c == nil || c.HandlerRef != watch.HandlerRef || c.Status != "pending" {
			return nil, 2, errors.New("watch_cancel: no active watch with that id")
		}
		if err := proposeCommitment(ctx, raft, lobslawv1.LogOp_LOG_OP_DELETE, &lobslawv1.AgentCommitment{Id: id}); err != nil {
			return nil, 1, fmt.Errorf("watch_cancel: %w", err)
		}
		out, _ := json.Marshal(map[string]any{"id": id, "cancelled": true})
		return out, 0, nil
	}
}

func watchReport(ctx context.Context, args map[string]string) ([]byte, int, error) {
	r, err := watch.NewReport(args["state"], args["summary"])
	if err != nil {
		return nil, 2, fmt.Errorf("watch_report: %w", err)
	}
	if err := watch.Record(ctx, r); err != nil {
		return nil, 2, fmt.Errorf("watch_report: %w", err)
	}
	return []byte(`{"recorded":true}`), 0, nil
}
