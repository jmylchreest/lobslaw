package gateway

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const (
	questionFailed      = "I couldn't save or deliver the question. Work stopped."
	questionClosed      = "This question is closed or expired. No further work was started."
	questionStopped     = "Stopped. Actions already completed are unchanged."
	questionPending     = "Please answer the pending question or select Stop before starting another request."
	questionUnavailable = "I couldn't verify this question. No further work was started."
)

func checkpoint(req turn.Request, resp *turn.Response, team, sender string) (*channelQuestion, error) {
	if req.SharedConversation || !req.CheckpointQuestions || req.Claims == nil || req.Claims.UserID == "" || req.Claims.UserID == types.AnonymousUserID || sender == "" || resp.Question == nil {
		return nil, errors.New("not a private question")
	}
	c := &turn.Continuation{Request: continuationRequest(req, resp), Messages: resp.Messages}
	raw, err := proto.Marshal(turn.EncodeContinuation(c))
	if err != nil {
		return nil, err
	}
	expires := time.Now().UTC().Add(DefaultPromptTTL)
	if d := req.Claims.ExpiresAt; !d.IsZero() && d.Before(expires) {
		expires = d
	}
	return &channelQuestion{
		ID: ids.New(), Text: resp.Question.Text, Expires: expires,
		Session: SessionRef{Channel: req.Channel, ChannelID: req.ChannelID, UserID: req.Claims.UserID},
		TurnID:  req.TurnID, Sender: sender, Team: team, Choices: resp.Question.Options,
		Start: resp.TurnStartIndex, Caps: resp.QuestionCaps, Continuation: raw,
	}, nil
}

func (q *channelQuestion) prompt(question *turn.Question, instruction string) string {
	text := question.Text
	if question.Reason != "" {
		text += "\n" + question.Reason
	}
	return text + "\n\n" + instruction + " Answers provide information only. Leave out secrets. Work stops at " + q.Expires.Format("15:04:05 UTC") + "."
}

func (q *channelQuestion) action(choice string) string { return "ask:" + q.ID + ":" + choice }

type channelReply struct {
	key, team, sender, action, text string
}

func (r channelReply) answer(q *channelQuestion) (string, bool, string) {
	if r.action == "" {
		text := strings.TrimSpace(r.text)
		a := turn.Answer{AnswerID: "reply", QuestionID: q.ID, Text: text}
		if !a.Valid() {
			return "", false, "Reply with 1 to 2,000 characters of text."
		}
		return text, false, ""
	}
	if r.action == q.action("stop") {
		return "", true, ""
	}
	for i, option := range q.Choices {
		if r.action == q.action(strconv.Itoa(i)) {
			return option, false, ""
		}
	}
	return "", false, questionUnavailable
}

type questionHandler struct {
	store  *questionStore
	gate   *TurnGate
	slots  lifecycle.Slots
	router TeamRouter
	caps   turn.BudgetCaps
	// Resolve current access again after acquiring the conversation lease.
	claims    func(context.Context) *types.Claims
	notify    func(string)
	closeCard func(*channelQuestion, bool)
	resume    func(context.Context, *Continuation, *channelQuestion, string)
}

// Intercept only replies bound to a question's exact message. A failed
// lookup must never convert an answer into an independent instruction.
func (h questionHandler) handle(ctx context.Context, r channelReply) bool {
	q, err := h.store.find(r.key)
	if err != nil {
		h.notify(questionUnavailable)
		return true
	}
	if q == nil {
		return r.action != ""
	}
	if r.team != q.Team || r.sender != q.Sender {
		return true
	}
	if q.Continuation == nil || !time.Now().Before(q.Expires) {
		h.notify(questionClosed)
		return true
	}

	answer, stop, problem := r.answer(q)
	if problem != "" {
		h.notify(problem)
		return true
	}
	lease, disposition := h.gate.acquireContinuation(ctx, cacheKey(q.Session), q.TurnID)
	if disposition != Admitted {
		h.notify(questionUnavailable)
		return true
	}
	defer lease.Release()
	h.resolve(lease.Context(), q, r.key, answer, stop)
	return true
}

func (h questionHandler) resolve(ctx context.Context, q *channelQuestion, key, answer string, stop bool) {
	c, err := q.restore(h.caps)
	if err != nil || !h.authorized(ctx, q, c) {
		h.notify(questionUnavailable)
		return
	}
	if !stop {
		if !h.slots.TryAcquire() {
			h.notify(turnCapacityReply)
			return
		}
		defer h.slots.Release()
	}
	if ctx.Err() != nil {
		return
	}
	won, err := h.store.Consume(key, q.ID)
	if err != nil {
		h.notify(questionUnavailable)
		return
	}
	if !won {
		h.notify(questionClosed)
		return
	}
	h.closeCard(q, stop)
	if stop {
		h.notify(questionStopped)
		return
	}
	h.resume(ctx, c, q, answer)
}

func (h questionHandler) authorized(ctx context.Context, q *channelQuestion, c *Continuation) bool {
	claims := h.claims(ctx)
	saved := c.Request.Claims
	if claims == nil || claims.UserID != q.Session.UserID || saved.UserID != claims.UserID || claims.Scope != saved.Scope || !slices.Equal(claims.Roles, saved.Roles) {
		return false
	}
	if resolveTeamBot(ctx, h.router, q.Session.Channel, q.Session.ChannelID, claims.UserID) != c.Request.BotID {
		return false
	}
	c.Request.Claims = claims
	return true
}

// The opening leg was deliberately kept out of history while the last
// assistant message had no tool result. Append both legs together once.
func (s *questionStore) resume(ctx context.Context, c *Continuation, q *channelQuestion, answer string, conv *conversationLog) (*turn.Response, error) {
	resp, err := s.runner.ResumeQuestion(ctx, c.Request, c.Messages, answer, q.Caps)
	if err = leaseExecutionError(ctx, err); err != nil {
		return nil, err
	}
	if resp == nil || resp.Question != nil {
		return nil, errors.New("invalid answer continuation")
	}
	if messages := newTurnMessages(resp.Messages, q.Start); len(messages) > 0 {
		conv.Append(ctx, q.Session, q.TurnID, messages)
	}
	return resp, nil
}

// Forget is invoked by the command dispatcher after authorizing /new.
// A pending checkpoint must not bring the forgotten context back.
type questionResetter struct {
	*conversationLog
	questions *questionStore
}

func (r questionResetter) Forget(ctx context.Context, ref SessionRef) error {
	if r.questions != nil {
		if err := r.questions.CancelSession(ref); err != nil {
			return err
		}
	}
	return r.conversationLog.Forget(ctx, ref)
}

func (q *channelQuestion) receipt(stopped bool) string {
	if stopped {
		return q.Text + "\n\nStopped."
	}
	return q.Text + "\n\nAnswer received."
}
