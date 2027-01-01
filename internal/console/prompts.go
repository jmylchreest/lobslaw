package console

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

var ErrPromptNotFound = turn.ErrPromptNotFound
var ErrPromptExpired = errors.New("prompt: expired")
var ErrPromptResolved = turn.ErrPromptResolved

type PromptView struct {
	Preview        *pb.ApprovalPreview `json:"preview,omitempty"`
	Action         string              `json:"action"`
	Resource       string              `json:"resource"`
	SessionID      string              `json:"session_id"`
	DeliveryFailed bool                `json:"delivery_failed"`
	ID             string              `json:"id"`
	TurnID         string              `json:"turn_id"`
	Reason         string              `json:"reason"`
	Channel        string              `json:"channel"`
	Decision       string              `json:"decision"`
	CreatedAt      time.Time           `json:"created_at"`
	ExpiresAt      time.Time           `json:"expires_at"`
}
type PromptRecord struct {
	View      PromptView
	RaisedFor string
}

// PromptAPI is the human-facing projection of the existing confirmation service.
// Execution continuations and persistent grants are not exposed here.
type PromptAPI interface {
	Get(string) (PromptRecord, error)
	Resolve(string, bool, string) error
}

func (s *Service) Prompt(ctx context.Context, claims *types.Claims, id string) (PromptView, error) {
	if claims == nil || claims.UserID == "" || claims.UserID == types.AnonymousUserID {
		return PromptView{}, ErrPromptNotFound
	}
	if _, err := caller(ctx, claims); err != nil {
		return PromptView{}, err
	}
	if s.cfg.Prompts == nil {
		return PromptView{}, ErrUnavailable
	}
	rec, err := s.cfg.Prompts.Get(id)
	if err != nil {
		return PromptView{}, err
	}
	if rec.RaisedFor == "" || rec.RaisedFor == types.AnonymousUserID || rec.RaisedFor != claims.UserID {
		return PromptView{}, ErrPromptNotFound
	}
	if rec.View.Decision == "timed_out" || (rec.View.Decision == "pending" && !rec.View.ExpiresAt.IsZero() && time.Now().After(rec.View.ExpiresAt)) {
		return PromptView{}, ErrPromptExpired
	}
	return rec.View, nil
}
func (s *Service) ResolvePrompt(ctx context.Context, claims *types.Claims, id string, approve bool, scope string) (string, string, error) {
	if _, err := s.Prompt(ctx, claims, id); err != nil {
		return "", "", err
	}
	if scope != "session" && scope != "always" {
		scope = "once"
	}
	if err := s.cfg.Prompts.Resolve(id, approve, scope); err != nil {
		return "", "", err
	}
	decision := "denied"
	if approve {
		decision = "approved"
	}
	return decision, scope, nil
}

// PendingPromptList contains waiting decisions and fixed delivery status, never continuations.
type PendingPromptList struct {
	Prompts        []PromptView `json:"prompts"`
	DeliveryFailed bool         `json:"delivery_failed"`
}

// PendingPrompts filters on the authenticated audience before exposing any decision details.
func (s *Service) PendingPrompts(ctx context.Context, claims *types.Claims) (PendingPromptList, error) {
	empty := PendingPromptList{Prompts: make([]PromptView, 0)}
	if claims == nil || claims.UserID == "" || claims.UserID == types.AnonymousUserID {
		return empty, ErrUnauthenticated
	}
	if _, err := caller(ctx, claims); err != nil {
		return empty, err
	}
	listing, ok := s.cfg.Prompts.(interface {
		List() ([]PromptRecord, error)
	})
	if !ok {
		return empty, ErrUnavailable
	}
	records, err := listing.List()
	if err != nil {
		s.log.Warn("console: listing approvals failed", "err", err)
		return empty, ErrUnavailable
	}
	out := empty
	for _, rec := range records {
		if rec.RaisedFor != claims.UserID {
			continue
		}
		if !rec.View.ExpiresAt.IsZero() && time.Now().After(rec.View.ExpiresAt) {
			continue
		}
		if rec.View.TurnID == "" {
			out.DeliveryFailed = out.DeliveryFailed || rec.View.DeliveryFailed
			continue
		}
		if rec.View.Decision != "pending" {
			continue
		}
		out.Prompts = append(out.Prompts, rec.View)
	}
	slices.SortFunc(out.Prompts, func(a, b PromptView) int {
		if order := a.CreatedAt.Compare(b.CreatedAt); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}
