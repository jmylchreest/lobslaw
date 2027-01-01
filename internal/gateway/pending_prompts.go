package gateway

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// PromptListing exposes decisions without their private execution continuations.
type PromptListing interface {
	List() ([]*Prompt, error)
	SetDeliveryFailed(string, bool) error
}

func (r *PromptRegistry) List() ([]*Prompt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rows := make([]*Prompt, 0)
	for _, p := range r.prompts {
		snapshot := *p
		snapshot.Continuation = nil
		rows = append(rows, &snapshot)
	}
	return rows, nil
}

func (r *PromptRegistry) SetDeliveryFailed(id string, failed bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.prompts[id]
	if p == nil {
		return ErrPromptNotFound
	}
	if failed && p.Decision != PromptPending {
		return ErrPromptResolved
	}
	p.DeliveryFailed = failed
	return nil
}

func (r *RaftPrompts) List() ([]*Prompt, error) {
	store, ok := r.store.(interface {
		List() ([]*pb.PromptRecord, error)
	})
	if !ok {
		return nil, console.ErrUnavailable
	}
	records, err := store.List()
	if err != nil {
		return nil, err
	}
	rows := make([]*Prompt, 0, len(records))
	for _, rec := range records {
		// Listing never needs to decode or expose a saved continuation.
		rec.Continuation = nil
		p, err := r.fromRecord(rec)
		if err != nil {
			return nil, err
		}
		rows = append(rows, p)
	}
	return rows, nil
}

func (r *RaftPrompts) SetDeliveryFailed(id string, failed bool) error {
	store, ok := r.store.(interface{ SetDeliveryFailed(string, bool) error })
	if !ok {
		return console.ErrUnavailable
	}
	return store.SetDeliveryFailed(id, failed)
}

func (a consolePromptAdapter) List() ([]console.PromptRecord, error) {
	lister, ok := a.inner.(PromptListing)
	if !ok {
		return nil, console.ErrUnavailable
	}
	prompts, err := lister.List()
	if err != nil {
		return nil, err
	}
	rows := make([]console.PromptRecord, 0, len(prompts))
	for _, p := range prompts {
		if p.TurnID == "" && (p.Action != taskReviewAction || !p.DeliveryFailed) {
			continue
		}
		row, err := a.Get(p.ID)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

const approvalCancelledReply = "This approval expired because the work stopped. Review the conversation, then send your request again to start it again. Actions already performed are not undone."

func (s *Server) cancelPrompt(p *Prompt) {
	if err := s.cfg.Prompts.ExpireTurn(p.Channel, p.SessionID, p.TurnID); err != nil {
		s.log.Warn("gateway: closing cancelled approval failed", "prompt_id", p.ID, "err", err)
	}
}

// pendingPrompt reports an unanswered decision whose work still has authority to run.
func pendingPrompt(p *Prompt) bool {
	return p.Decision == PromptPending && (p.ExpiresAt.IsZero() || time.Now().Before(p.ExpiresAt))
}

func promptDeliveryFailure(reg Prompts, id string, failed bool) error {
	listing, ok := reg.(PromptListing)
	if !ok {
		return console.ErrUnavailable
	}
	err := listing.SetDeliveryFailed(id, failed)
	if errors.Is(err, ErrPromptResolved) {
		return nil
	}
	return err
}

func (s *Server) canResumePrompt(channel string) bool {
	switch channel {
	case "telegram":
		return s.cfg.Telegram != nil
	case ChannelSlack:
		return s.cfg.Slack != nil
	case ChannelSignal:
		return s.cfg.Signal != nil
	default:
		return false
	}
}

// Only the winning answer starts a continuation; its original channel keeps its own lease.
func (s *Server) resumeResolvedPrompt(p *Prompt) {
	s.chatTurns.wg.Go(func() {
		ctx, cancel := context.WithTimeout(s.chatTurns.ctx, chatTurnTimeout)
		defer cancel()
		switch p.Channel {
		case "telegram":
			s.cfg.Telegram.resumeAfterApproval(ctx, p)
		case ChannelSignal:
			s.cfg.Signal.resumeAfterApproval(ctx, p)
		case ChannelSlack:
			_, thread, _ := strings.Cut(p.SessionID, slackThreadSep)
			s.cfg.Slack.resumeAfterApproval(ctx, p, thread)
		}
	})
}

const approvalDeniedReply = "You declined the approval, so I didn’t carry out that action."

func resolvedChatApproval(p *Prompt, decision PromptDecision) *pb.ConsoleConfirmation {
	return &pb.ConsoleConfirmation{PromptId: p.ID, Reason: p.Reason, Action: p.Action, Resource: p.Resource, Preview: p.Preview, Decision: decision.String()}
}

// chatApprovalMessages retains the final reply and its decisions in the same durable turn.
func chatApprovalMessages(resp *turn.Response, start int, approvals []*pb.ConsoleConfirmation) []turn.Message {
	messages := newTurnMessages(resp.Messages, start)
	if len(approvals) == 0 {
		return messages
	}
	if len(messages) == 0 || messages[len(messages)-1].Role != "assistant" || messages[len(messages)-1].Content != resp.Reply {
		messages = append(messages, turn.Message{Role: "assistant", Content: resp.Reply})
	}
	messages[len(messages)-1].Approvals = approvals
	return messages
}
