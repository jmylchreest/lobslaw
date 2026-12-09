package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Approvals by reply. Signal has no buttons, so a confirmation is sent
// with its answers numbered, and the sender's next message is read as
// the answer: exactly one of the numbers, or yes for the first (approve
// once) or no for the last (deny). Anything else asks again and
// approves nothing, so a typo can narrow an answer and never widen it.
//
// A reply answers the newest pending prompt raised for its sender in
// their conversation. Which prompts those are, and which answers each
// offered, is kept per sender through channel state, so a restart or a
// move of the channel to another node keeps both.

// signalPendingPerSender bounds the prompts remembered for one sender.
// The registry expires them; this only keeps the record from growing.
const signalPendingPerSender = 16

// signalPending is one prompt a sender may answer, with the answers it
// offered in the order they were numbered.
type signalPending struct {
	ID      string               `json:"id"`
	Options []ConfirmationOption `json:"options"`
}

// raiseConfirmation registers a paused turn's prompt and asks sender.
func (h *SignalHandler) raiseConfirmation(ctx context.Context, req turn.Request, resp *turn.Response, session SessionRef, sender string) {
	if h.cfg.Prompts == nil {
		// No registry: the turn pauses safely and says why.
		h.reply(ctx, sender, "Confirmation required: "+resp.ConfirmationReason)
		return
	}
	ttl := h.cfg.ConfirmationTTL
	if ttl <= 0 {
		ttl = DefaultPromptTTL
	}
	p, err := h.cfg.Prompts.Create(NewPrompt{
		TurnID:       req.TurnID,
		SessionID:    session.ChannelID,
		Reason:       resp.ConfirmationReason,
		Channel:      ChannelSignal,
		ChannelID:    sender,
		TTL:          ttl,
		Action:       resp.ConfirmationAction,
		Resource:     resp.ConfirmationResource,
		Continuation: &Continuation{Request: continuationRequest(req, resp), Messages: resp.Messages},
		// Who may answer, from the turn rather than the reply.
		RaisedFor: session.UserID,
	})
	if err != nil {
		h.log.Error("signal: prompt registration failed", "err", err)
		h.reply(ctx, sender, "Confirmation required: "+resp.ConfirmationReason)
		return
	}
	subject := grantSubject(req.Claims)
	options, scoped := confirmationOptions(resp, subject, h.cfg.ApprovalRules != nil, "Approve for this conversation")
	if err := h.rememberPrompt(ctx, sender, signalPending{ID: p.ID, Options: options}); err != nil {
		// A prompt no reply can be bound to could only time out; say so
		// now, and close it, rather than ask a question nobody can answer.
		h.log.Error("signal: could not record the prompt; denying it", "prompt_id", p.ID, "err", err)
		_ = h.cfg.Prompts.Resolve(p.ID, PromptDenied, PromptScopeOnce)
		h.reply(ctx, sender, "That needs your confirmation, but I couldn't record the question, so nothing was approved. Please ask again.")
		return
	}
	if scoped {
		h.pendingScopeMu.Lock()
		h.pendingScope[p.ID] = scopedOperation{
			action:   resp.ConfirmationAction,
			resource: resp.ConfirmationResource,
			subject:  subject,
			labels:   resp.ConfirmationLabels,
		}
		h.pendingScopeMu.Unlock()
		time.AfterFunc(time.Until(p.ExpiresAt), func() { h.takePendingScope(p.ID) })
	}
	_ = (&signalResponder{h: h, recipient: sender}).Prompt(ctx, Confirmation{
		ID: p.ID, Reason: resp.ConfirmationReason, Action: p.Action, Resource: p.Resource, Options: options,
	})
}

// answerPending reads msg as the answer to its sender's newest pending
// prompt, if there is one, and reports whether it did. A message that
// is not one of the offered answers is still consumed: it asks again.
func (h *SignalHandler) answerPending(ctx context.Context, msg signalMessage) bool {
	if h.cfg.Prompts == nil {
		return false
	}
	pending, p, lapsed, err := h.newestPending(ctx, msg.sender, msg.claims.UserID)
	if err != nil {
		// Not run as a turn, and not bound to an older prompt: which one
		// is newest cannot be told.
		h.log.Warn("signal: could not read the sender's pending prompts", "sender", msg.sender, "err", err)
		h.receipt(ctx, msg.sender, msg.timestamp)
		h.reply(ctx, msg.sender, "I couldn't check what is waiting for your answer, so nothing was approved. Please send that again.")
		return true
	}
	if p == nil {
		if lapsed && looksLikeAnswer(msg.text) {
			h.receipt(ctx, msg.sender, msg.timestamp)
			h.reply(ctx, msg.sender, "That confirmation has expired or was already answered, so nothing was approved.")
			return true
		}
		return false
	}
	verb, ok := signalAnswer(msg.text, pending.Options)
	if !ok {
		h.receipt(ctx, msg.sender, msg.timestamp)
		h.reply(ctx, msg.sender, fmt.Sprintf("Nothing has been approved. Please reply with one of the numbers 1 to %d, or yes, or no.\n\n", len(pending.Options))+
			signalPromptText(Confirmation{ID: p.ID, Reason: p.Reason, Options: pending.Options}))
		return true
	}
	h.resolveAnswer(ctx, msg, p, verb)
	return true
}

// resolveAnswer applies verb to p, as Telegram's and Slack's taps do,
// and resumes the paused turn on an approval.
func (h *SignalHandler) resolveAnswer(ctx context.Context, msg signalMessage, p *Prompt, verb string) {
	resumeCtx := ctx
	var lease *Lease
	if p.Continuation != nil {
		// In order with the conversation's turns, as a tap is.
		var d Disposition
		lease, d = h.gate.acquireContinuation(ctx, cacheKey(signalResumeSession(p)), p.TurnID)
		if d != Admitted {
			h.log.Warn("signal: answer admission failed", "prompt_id", p.ID, "err", ctx.Err())
			h.reply(context.WithoutCancel(ctx), msg.sender, "I couldn't take that answer just now, so nothing was approved. Please answer again.")
			return
		}
		defer lease.Release()
		ctx = lease.Context()
	}
	h.receipt(ctx, msg.sender, msg.timestamp)
	defer h.dropPrompt(ctx, msg.sender, p.ID)
	// Read again after the gate: the prompt may have been answered or
	// expired while this reply waited.
	cur, err := h.cfg.Prompts.Get(p.ID)
	switch {
	case err != nil:
		h.reply(ctx, msg.sender, resolveFailureReply(err))
		return
	case cur.Decision != PromptPending:
		h.reply(ctx, msg.sender, resolveFailureReply(ErrPromptResolved))
		return
	case time.Now().After(cur.ExpiresAt):
		h.reply(ctx, msg.sender, "That confirmation has expired, so nothing was approved.")
		return
	}
	// Whatever the verb, this prompt is finished, so its remembered
	// operation goes; the grant helpers take it first when they need it.
	defer h.takePendingScope(p.ID)
	outcome, ok := resolvePromptVerb(verb, grantFns{
		session:     func() string { return h.grantForSession(ctx, p.ID, p.SessionID) },
		sessionRisk: func() string { return h.grantForRisk(ctx, p.ID, p.SessionID) },
		always:      func() string { return h.grantAlways(ctx, p.ID) },
		noun:        "conversation",
	})
	if !ok {
		h.log.Error("signal: an offered answer has no verb", "verb", verb)
		return
	}
	// Read before resolving: Resolve is a CAS that can lose to another
	// node, and the loser must not consume the turn it did not win.
	prompt, getErr := h.cfg.Prompts.Get(p.ID)
	if err := h.cfg.Prompts.Resolve(p.ID, outcome.Decision, outcome.Scope); err != nil {
		h.log.Error("signal: resolve failed", "prompt_id", p.ID, "err", err)
		h.reply(ctx, msg.sender, resolveFailureReply(err))
		return
	}
	h.reply(ctx, msg.sender, outcome.Reply)
	if outcome.Decision == PromptDenied {
		return
	}
	if getErr != nil || prompt == nil || prompt.Continuation == nil {
		h.log.Warn("signal: approve with no continuation", "prompt_id", p.ID, "err", getErr)
		h.reply(ctx, msg.sender, "I've lost track of that turn. Please send it again.")
		return
	}
	lease.Release()
	h.resumeAfterApproval(resumeCtx, prompt)
}

// signalAnswer maps a reply onto one of the offered answers: exactly the
// number of one, in ASCII digits with no sign or leading zero, or yes
// for the first, approve once, or no for the last, deny. Anything else
// is not an answer.
func signalAnswer(text string, options []ConfirmationOption) (string, bool) {
	if len(options) == 0 {
		return "", false
	}
	t := strings.TrimSpace(text)
	switch strings.ToLower(t) {
	case "yes":
		first := options[0].Verb
		return first, first == "approve"
	case "no":
		last := options[len(options)-1].Verb
		return last, last == "deny"
	}
	if t == "" || len(t) > len(strconv.Itoa(len(options))) || t[0] == '0' {
		return "", false
	}
	for i := range len(t) {
		if t[i] < '0' || t[i] > '9' {
			return "", false
		}
	}
	n, err := strconv.Atoi(t)
	if err != nil || n < 1 || n > len(options) {
		return "", false
	}
	return options[n-1].Verb, true
}

// looksLikeAnswer reports whether text is shaped like an answer to a
// prompt, so one sent after the prompt lapsed is told so rather than
// run as a turn.
func looksLikeAnswer(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	if t == "yes" || t == "no" {
		return true
	}
	_, err := strconv.ParseUint(t, 10, 8)
	return err == nil
}

// newestPending is sender's newest prompt still waiting for them, with
// the answers it offered. Prompts that have been answered, expired or
// were raised for someone else are dropped from the record; lapsed
// reports whether any were.
func (h *SignalHandler) newestPending(ctx context.Context, sender, principal string) (signalPending, *Prompt, bool, error) {
	h.promptsMu.Lock()
	defer h.promptsMu.Unlock()
	list, err := h.loadPrompts(ctx, sender)
	if err != nil {
		return signalPending{}, nil, false, err
	}
	var (
		keep  []signalPending
		found *Prompt
		entry signalPending
	)
	for _, e := range list {
		p, err := h.cfg.Prompts.Get(e.ID)
		if err != nil && !errors.Is(err, ErrPromptNotFound) {
			return signalPending{}, nil, false, err
		}
		if err != nil || p.Decision != PromptPending || time.Now().After(p.ExpiresAt) ||
			p.Channel != ChannelSignal || p.ChannelID != sender || !signalAudience(principal, sender, p.RaisedFor) {
			continue
		}
		// The list is oldest first, so the last kept is the newest.
		found, entry = p, e
		keep = append(keep, e)
	}
	lapsed := len(keep) < len(list)
	if lapsed {
		if err := h.storePrompts(ctx, sender, keep); err != nil {
			return entry, found, lapsed, err
		}
	}
	return entry, found, lapsed, nil
}

// signalAudience reports whether the sender is who a prompt was raised
// for: their principal, or their channel-derived id for a prompt raised
// before an identity binding existed.
func signalAudience(principal, sender, raisedFor string) bool {
	if raisedFor == "" || raisedFor == types.AnonymousUserID {
		return false
	}
	return raisedFor == principal || raisedFor == signalUserIdentity(sender)
}

func (h *SignalHandler) rememberPrompt(ctx context.Context, sender string, e signalPending) error {
	h.promptsMu.Lock()
	defer h.promptsMu.Unlock()
	list, err := h.loadPrompts(ctx, sender)
	if err != nil {
		return err
	}
	list = append(list, e)
	if over := len(list) - signalPendingPerSender; over > 0 {
		list = list[over:]
	}
	return h.storePrompts(ctx, sender, list)
}

func (h *SignalHandler) dropPrompt(ctx context.Context, sender, id string) {
	h.promptsMu.Lock()
	defer h.promptsMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signalCallTimeout)
	defer cancel()
	list, err := h.loadPrompts(ctx, sender)
	if err == nil {
		kept := list[:0]
		for _, e := range list {
			if e.ID != id {
				kept = append(kept, e)
			}
		}
		err = h.storePrompts(ctx, sender, kept)
	}
	if err != nil {
		h.log.Warn("signal: could not drop an answered prompt from the record", "prompt_id", id, "err", err)
	}
}

func (h *SignalHandler) loadPrompts(ctx context.Context, sender string) ([]signalPending, error) {
	if h.cfg.ChannelState == nil {
		return h.pendingPrompts[sender], nil
	}
	raw, err := h.cfg.ChannelState.Get(ctx, ChannelSignal, "prompts-"+sender)
	switch {
	case errors.Is(err, types.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	var list []signalPending
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("signal: prompt record for %s: %w", sender, err)
	}
	return list, nil
}

func (h *SignalHandler) storePrompts(ctx context.Context, sender string, list []signalPending) error {
	if h.cfg.ChannelState == nil {
		h.pendingPrompts[sender] = list
		return nil
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return h.cfg.ChannelState.Put(ctx, ChannelSignal, "prompts-"+sender, raw)
}

// signalResumeSession is the conversation a resumed leg runs in. UserID
// carries through, so a second confirmation the leg raises is raised
// for the same person.
func signalResumeSession(p *Prompt) SessionRef {
	return SessionRef{Channel: ChannelSignal, ChannelID: p.SessionID, UserID: p.RaisedFor}
}

// resumeAfterApproval re-enters the agent loop and delivers the result
// to the sender the question was asked of.
func (h *SignalHandler) resumeAfterApproval(ctx context.Context, p *Prompt) {
	cont := p.Continuation
	sender := p.ChannelID
	session := signalResumeSession(p)

	lease, disposition := h.gate.acquireContinuation(ctx, cacheKey(session), p.TurnID)
	if disposition != Admitted {
		h.log.Warn("signal: continuation admission failed", "prompt_id", p.ID, "err", ctx.Err())
		h.reply(context.WithoutCancel(ctx), sender, "I couldn't carry on with that after your approval. Please send it again.")
		return
	}
	defer lease.Release()
	ctx = lease.Context()
	if !approvalCurrent(h.cfg.Prompts, p.ID) {
		h.log.Debug("signal: stale continuation refused", "prompt_id", p.ID)
		return
	}

	// Tools stay nil: the resuming node's own registry fills them.
	cont.Request.TurnID = p.TurnID
	cont.Request.Channel = ChannelSignal
	cont.Request.ChannelID = p.SessionID
	// Direct messages only, so nothing beyond what was saved is shared.
	cont.RestoreAudience(false)

	responder := &signalResponder{h: h, recipient: sender}
	turnCtx, cleanup := startResponsiveness(ctx, responder, ResponsivenessConfig{
		TypingInterval: orSignalTyping(h.cfg.TypingInterval),
		InterimTimeout: h.cfg.InterimTimeout,
		HardTimeout:    h.cfg.HardTimeout,
		Soul:           h.cfg.Soul,
	})
	defer cleanup()

	// From the prompt record, never the reply. Budget caps are lifted
	// inside Runner.Resume.
	turnCtx = turn.WithTurnApproval(turnCtx, p.Action, p.Resource)
	resp, err := h.runner.Resume(turnCtx, cont.Request, cont.Messages)
	err = leaseExecutionError(turnCtx, err)
	if err != nil {
		h.log.Error("signal: resume failed", "turn_id", cont.Request.TurnID, "err", err)
		h.reply(ctx, sender, classifyAgentError(err))
		return
	}
	if newTurn := newTurnMessages(resp.Messages, resp.TurnStartIndex); len(newTurn) > 0 {
		h.conv.Append(ctx, session, cont.Request.TurnID, newTurn)
	}
	if resp.NeedsConfirmation {
		h.raiseConfirmation(ctx, cont.Request, resp, session, sender)
		return
	}
	h.reply(ctx, sender, signalReplyText(resp.Reply, resp.Attachments))
}

// signalReplyText is a turn's reply as sent: an empty one says so, and
// files the turn made are mentioned, since they cannot be sent yet.
func signalReplyText(reply string, attachments []types.Attachment) string {
	if reply == "" {
		reply = "(empty reply)"
	}
	if n := len(attachments); n > 0 {
		reply += fmt.Sprintf("\n\n(This turn made %d file(s), and files can't be sent over Signal yet.)", n)
	}
	return reply
}

func (h *SignalHandler) takePendingScope(promptID string) (scopedOperation, bool) {
	h.pendingScopeMu.Lock()
	defer h.pendingScopeMu.Unlock()
	op, ok := h.pendingScope[promptID]
	delete(h.pendingScope, promptID)
	return op, ok
}

// grantForSession records "approved for the rest of this conversation",
// scoped to the conversation from the prompt, never from the reply.
func (h *SignalHandler) grantForSession(ctx context.Context, promptID, convID string) string {
	op, ok := h.takePendingScope(promptID)
	if !ok || h.cfg.Approvals == nil || convID == "" {
		return ""
	}
	grantCtx := turn.WithIdentity(ctx, turn.Identity{Channel: ChannelSignal, ChannelID: convID})
	if !h.cfg.Approvals.Grant(grantCtx, op.action, op.resource) {
		h.log.Warn("signal: could not record session approval", "action", op.action, "resource", op.resource)
		return ""
	}
	h.log.Info("signal: approved for this conversation", "action", op.action, "resource", op.resource)
	return op.resource
}

// grantForRisk records "everything of this kind is fine in this
// conversation", one grant per label.
func (h *SignalHandler) grantForRisk(ctx context.Context, promptID, convID string) string {
	op, ok := h.takePendingScope(promptID)
	if !ok || h.cfg.Approvals == nil || convID == "" || !riskGrantOffered(op.labels) {
		return ""
	}
	keys := make([]string, 0, len(op.labels))
	for _, l := range op.labels {
		key := riskGrantResource(l)
		if key == "" {
			return ""
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return ""
	}
	grantCtx := turn.WithIdentity(ctx, turn.Identity{Channel: ChannelSignal, ChannelID: convID})
	for _, key := range keys {
		if !h.cfg.Approvals.Grant(grantCtx, op.action, key) {
			h.log.Warn("signal: could not record label approval", "action", op.action, "label", key)
			return ""
		}
	}
	h.log.Info("signal: labels approved for this conversation", "action", op.action, "labels", op.labels)
	return commandrisk.RenderLabels(op.labels)
}

// grantAlways mints the revocable policy rule behind "always", bound to
// the subject the turn carried.
func (h *SignalHandler) grantAlways(ctx context.Context, promptID string) string {
	op, ok := h.takePendingScope(promptID)
	if !ok || op.subject == "" || h.cfg.ApprovalRules == nil {
		return ""
	}
	rule, err := h.cfg.ApprovalRules.Mint(ctx, policy.MintRequest{
		PromptID: promptID, Subject: op.subject, Action: op.action, Resource: op.resource,
	})
	if err != nil {
		h.log.Warn("signal: could not mint a permanent approval", "action", op.action, "resource", op.resource, "err", err)
		return ""
	}
	h.log.Info("signal: permanent approval recorded", "rule_id", rule.Id, "subject", op.subject, "action", op.action, "resource", op.resource)
	return op.resource
}
