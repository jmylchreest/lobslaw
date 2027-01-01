package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Approvals by reply. Signal has no buttons, so a confirmation is sent
// with its answers numbered, and read back from the sender's messages.
//
// A sender has at most one confirmation they can answer, and a message
// is checked against it only once the conversation's gate has let the
// message in, in order with the conversation's turns. The message
// answers it only if it arrived after the confirmation was sent, quotes
// nothing or quotes the confirmation, and is exactly one of the offered
// numbers, or yes for the first (approve once) or no for the last
// (deny). A reply shaped like an answer that is not one asks again;
// any other message cancels the confirmation, says so, and runs as a
// turn. So a message meant for something else never approves, and a
// typo narrows an answer and never widens it.
//
// The confirmation, the answers it offered and when it was sent are kept
// per sender in channel state, so a restart, or a move of the channel to
// another node, keeps them.

// signalPending is the one confirmation a sender may answer. The zero
// value is none.
type signalPending struct {
	ID      string               `json:"id"`
	Options []ConfirmationOption `json:"options"`
	// Stamps are the Signal timestamps of the confirmation and of each
	// message that asked it again, which a reply quoting one carries.
	Stamps []int64 `json:"stamps"`
	// Shown is when its send returned, in Unix nanoseconds, on the clock
	// that stamps a message's arrival. A message that arrived by then was
	// not written as an answer to it.
	Shown int64 `json:"shown"`
	// Labels are the risk labels of the operation behind a wider answer,
	// which the prompt itself does not carry. The rest of that operation
	// is the prompt's own: its action, resource and who it was raised for.
	Labels []commandrisk.RiskLabel `json:"labels,omitempty"`
	// shown is the same instant with its monotonic reading, known only to
	// the process that raised the confirmation. The wall clock can step
	// back; this cannot.
	shown time.Time
}

// raiseConfirmation registers a paused turn's prompt and asks sender.
// It runs with the conversation held, by the turn or the resumed leg
// that paused, so no message is checked against the prompt before it is
// recorded.
func (h *SignalHandler) raiseConfirmation(ctx context.Context, req turn.Request, resp *turn.Response, session SessionRef, sender string) {
	if h.cfg.Prompts == nil {
		// No registry: the turn pauses safely and says why.
		h.reply(ctx, sender, signalReasonText(resp.ConfirmationReason))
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
		Preview:      resp.ConfirmationPreview,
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
		h.reply(ctx, sender, signalReasonText(resp.ConfirmationReason))
		return
	}
	subject := grantSubject(req.Claims)
	options, scoped := confirmationOptions(resp, subject, h.cfg.ApprovalRules != nil && !resp.ConfirmationAlwaysWithheld, "Approve for this conversation")
	if signalReasonCut(resp.ConfirmationReason) {
		// The sender cannot see all of what an approval would run.
		options, scoped = []ConfirmationOption{{Verb: "deny", Label: "Deny"}}, false
	}
	stamp, err := h.sendStamped(ctx, sender, signalPromptText(Confirmation{
		ID: p.ID, Reason: resp.ConfirmationReason,
		Preview: resp.ConfirmationPreview, Action: p.Action, Resource: p.Resource, Options: options,
	}))
	if err != nil {
		// Nobody saw the question, so nobody can answer it.
		h.log.Error("signal: confirmation not delivered; denying it", "prompt_id", p.ID, "err", err)
		_ = h.cfg.Prompts.Resolve(p.ID, PromptDenied, PromptScopeOnce)
		return
	}
	shown := time.Now()
	entry := signalPending{ID: p.ID, Options: options, Shown: shown.UnixNano(), shown: shown}
	if scoped {
		entry.Labels = resp.ConfirmationLabels
	}
	if stamp != 0 {
		entry.Stamps = []int64{stamp}
	}
	if err := h.replacePending(ctx, sender, entry); err != nil {
		// A prompt no reply can be bound to could only time out; close it
		// now and say so, rather than leave a question nobody can answer.
		h.log.Error("signal: could not record the prompt; denying it", "prompt_id", p.ID, "err", err)
		_ = h.cfg.Prompts.Resolve(p.ID, PromptDenied, PromptScopeOnce)
		h.reply(ctx, sender, "I couldn't record that confirmation, so it has been cancelled and nothing was approved. Please ask again.")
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
}

// settlePending checks msg, let in by the conversation's gate under
// lease, against the confirmation waiting for its sender, and reports
// whether msg was used up: answered with, asked again about, or refused.
// A message it returns false for runs as a turn; if a confirmation was
// waiting, it has been cancelled. ctx is the message's own, outliving
// the lease for the resume an approval starts.
func (h *SignalHandler) settlePending(ctx context.Context, lease *Lease, msg signalMessage) bool {
	if h.cfg.Prompts == nil {
		return false
	}
	held := lease.Context()
	pending, p, lapsed, err := h.pendingFor(held, msg.sender, msg.claims.UserID)
	if err != nil {
		// Not run as a turn: one could pass a confirmation it should have
		// cancelled, and leave it to be answered by a later reply.
		h.log.Warn("signal: could not read the sender's pending confirmation", "sender", msg.sender, "err", err)
		h.reply(held, msg.sender, "I couldn't check whether a confirmation is waiting for your answer, so nothing was approved and I haven't acted on that message. Please send it again.")
		return true
	}
	if p == nil {
		if lapsed && looksLikeAnswer(msg.text) {
			h.reply(held, msg.sender, "That confirmation has expired or was already answered, so nothing was approved.")
			return true
		}
		return false
	}
	// Raised by this process, its monotonic send time says whether msg
	// came after it. Otherwise only the wall clock's is known, which can
	// step back, so it can say msg came before, never that it came after.
	local := !pending.shown.IsZero()
	shown := pending.shown
	if !local {
		shown = time.Unix(0, pending.Shown)
	}
	if !msg.received.After(shown) || !looksLikeAnswer(msg.text) {
		// Written before the question was asked, or not an answer to it.
		if h.cancelPending(held, msg.sender, p.ID) {
			h.reply(held, msg.sender, "Your earlier confirmation was cancelled because you sent a new message, so nothing was approved.")
		}
		return false
	}
	quotesIt := msg.quoted != 0 && slices.Contains(pending.Stamps, msg.quoted)
	switch {
	case msg.quoted != 0 && !quotesIt:
		h.reask(held, msg.sender, p, pending, "That replies to a different message; to answer this confirmation, reply with %s.")
		return true
	case !local && !quotesIt:
		// A quote of the question shows the answer came after it.
		h.reask(held, msg.sender, p, pending, "I can't tell that it was sent after this confirmation. To answer, reply to this message (swipe it) with %s.")
		return true
	}
	verb, ok := signalAnswer(msg.text, pending.Options)
	if !ok {
		h.reask(held, msg.sender, p, pending, "Please reply with %s.")
		return true
	}
	h.resolveAnswer(ctx, lease, msg, p, pending, verb)
	return true
}

// restoreScope puts back the operation behind p's wider answers when
// this handler did not raise p, after a restart or on another node, so
// a wider answer grants what it offered rather than narrowing quietly.
// It is rebuilt from the prompt record, with only the risk labels taken
// from the sender's record, and only if a wider answer was offered.
func (h *SignalHandler) restoreScope(p *Prompt, pending signalPending) {
	if p.Action == "" || p.Resource == "" || !slices.ContainsFunc(pending.Options, func(o ConfirmationOption) bool {
		return o.Verb == "approve-session" || o.Verb == "approve-session-risk" || o.Verb == "approve-always"
	}) {
		return
	}
	h.pendingScopeMu.Lock()
	defer h.pendingScopeMu.Unlock()
	if _, ok := h.pendingScope[p.ID]; ok {
		return
	}
	h.pendingScope[p.ID] = scopedOperation{
		action:   p.Action,
		resource: p.Resource,
		subject:  grantSubject(&types.Claims{UserID: p.RaisedFor}),
		labels:   pending.Labels,
	}
}

// signalCommandDropsConfirmation reports whether a command starts the
// conversation afresh or withdraws what it approved, either of which a
// paused turn should not outlive.
func signalCommandDropsConfirmation(name, args string) bool {
	return name == "new" || (name == "grants" && strings.EqualFold(strings.TrimSpace(args), "revoke"))
}

// cancelWaiting denies the confirmation waiting for msg's sender, if
// there is one, and returns what to tell them about it, or nothing. A
// command runs outside the conversation's order, so an answer can
// resolve the confirmation first; then that answer stands.
func (h *SignalHandler) cancelWaiting(ctx context.Context, msg signalMessage) string {
	if h.cfg.Prompts == nil {
		return ""
	}
	_, p, _, err := h.pendingFor(ctx, msg.sender, msg.claims.UserID)
	if err != nil {
		h.log.Warn("signal: could not read the sender's pending confirmation", "sender", msg.sender, "err", err)
		return ""
	}
	if p == nil {
		return ""
	}
	if h.cancelPending(ctx, msg.sender, p.ID) {
		return "Your waiting confirmation was cancelled too, so nothing was approved."
	}
	if cur, err := h.cfg.Prompts.Get(p.ID); err == nil && cur.Decision == PromptApproved {
		return "Your answer to the waiting confirmation had already gone through, so it stands."
	}
	return ""
}

// signalStampsKept bounds the timestamps kept for one confirmation: the
// confirmation's own and those of the latest messages asking it again.
const signalStampsKept = 16

// reask asks sender again about p, saying why with how, which takes the
// replies it accepts. A reply quoting the message it sends answers p too.
func (h *SignalHandler) reask(ctx context.Context, sender string, p *Prompt, pending signalPending, how string) {
	stamp, err := h.sendStamped(ctx, sender, "Nothing has been approved. "+fmt.Sprintf(how, signalAnswerChoices(pending.Options))+"\n\n"+
		signalPromptText(Confirmation{ID: p.ID, Reason: p.Reason, Options: pending.Options}))
	if err != nil {
		h.log.Error("signal: reply not delivered", "recipient", sender, "err", err)
		return
	}
	h.promptsMu.Lock()
	defer h.promptsMu.Unlock()
	e, _, err := h.loadPending(ctx, sender)
	if err == nil && e.ID == p.ID && stamp != 0 {
		e.Stamps = append(e.Stamps, stamp)
		if over := len(e.Stamps) - signalStampsKept; over > 0 {
			e.Stamps = append(e.Stamps[:1], e.Stamps[1+over:]...)
		}
		err = h.storePending(ctx, sender, e)
	}
	if err != nil {
		// A reply quoting it then asks again; one quoting the
		// confirmation, or none, still answers.
		h.log.Warn("signal: could not record a message asking again", "prompt_id", p.ID, "err", err)
	}
}

// resolveAnswer applies verb to p, as Telegram's and Slack's taps do,
// and resumes the paused turn on an approval. lease holds the
// conversation; it is released before the resume, which queues for the
// conversation as a continuation does on the other channels.
func (h *SignalHandler) resolveAnswer(ctx context.Context, lease *Lease, msg signalMessage, p *Prompt, pending signalPending, verb string) {
	held := lease.Context()
	// Whatever happens next, this prompt is finished here, so its
	// remembered operation goes; the grant helpers take it first when
	// they need it.
	defer h.takePendingScope(p.ID)
	// Read again: the prompt may have been answered elsewhere, or have
	// expired, since it was looked up.
	cur, err := h.cfg.Prompts.Get(p.ID)
	switch {
	case err != nil:
		h.dropPrompt(held, msg.sender, p.ID)
		h.reply(held, msg.sender, resolveFailureReply(err))
		return
	case cur.Decision != PromptPending:
		h.dropPrompt(held, msg.sender, p.ID)
		h.reply(held, msg.sender, resolveFailureReply(ErrPromptResolved))
		return
	case time.Now().After(cur.ExpiresAt):
		h.dropPrompt(held, msg.sender, p.ID)
		h.reply(held, msg.sender, "That confirmation has expired, so nothing was approved.")
		return
	}
	h.restoreScope(p, pending)
	// Read before resolving: Resolve is a CAS that can lose to another
	// node, and the loser must not consume the turn it did not win.
	prompt, getErr := h.cfg.Prompts.Get(p.ID)
	outcome, ok, err := resolvePromptVerb(verb,
		func(d PromptDecision, s PromptScope) error { return h.cfg.Prompts.Resolve(p.ID, d, s) },
		grantFns{
			session:     func() string { return h.grantForSession(held, p.ID, p.SessionID) },
			sessionRisk: func() string { return h.grantForRisk(held, p.ID, p.SessionID) },
			always:      func() string { return h.grantAlways(held, p.ID) },
			noun:        "conversation",
		})
	if !ok {
		h.log.Error("signal: an offered answer has no verb", "verb", verb)
		return
	}
	h.dropPrompt(held, msg.sender, p.ID)
	if err != nil {
		h.log.Error("signal: resolve failed", "prompt_id", p.ID, "err", err)
		h.reply(held, msg.sender, resolveFailureReply(err))
		return
	}
	h.reply(held, msg.sender, outcome.Reply)
	if outcome.Decision == PromptDenied {
		return
	}
	if getErr != nil || prompt == nil || prompt.Continuation == nil {
		h.log.Warn("signal: approve with no continuation", "prompt_id", p.ID, "err", getErr)
		h.reply(held, msg.sender, "I've lost track of that turn. Please send it again.")
		return
	}
	lease.Release()
	h.resumeAfterApproval(ctx, prompt)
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

// looksLikeAnswer reports whether text is shaped like an answer, right
// or wrong: yes, no, y or n, or a number with no letters around it. One
// that is not right is asked about again rather than run as a turn.
func looksLikeAnswer(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	switch t {
	case "yes", "no", "y", "n":
		return true
	}
	digit := false
	for _, r := range t {
		switch {
		case unicode.IsDigit(r):
			digit = true
		case unicode.IsLetter(r):
			return false
		}
	}
	return digit
}

// pendingFor is the confirmation waiting for sender, with the answers it
// offered, or nil if there is none. A recorded one that has been
// answered, has expired or was raised for someone else is dropped from
// the record, and lapsed reports that.
func (h *SignalHandler) pendingFor(ctx context.Context, sender, principal string) (signalPending, *Prompt, bool, error) {
	h.promptsMu.Lock()
	defer h.promptsMu.Unlock()
	e, dropped, err := h.loadPending(ctx, sender)
	if err != nil || e.ID == "" {
		return signalPending{}, nil, dropped, err
	}
	if m := h.pendingPrompts[sender]; m.ID == e.ID {
		e.shown = m.shown
	}
	p, err := h.cfg.Prompts.Get(e.ID)
	if err != nil && !errors.Is(err, ErrPromptNotFound) {
		return signalPending{}, nil, false, err
	}
	if err != nil || p.Decision != PromptPending || time.Now().After(p.ExpiresAt) ||
		p.Channel != ChannelSignal || p.ChannelID != sender || !signalAudience(principal, sender, p.RaisedFor) {
		if err := h.storePending(ctx, sender, signalPending{}); err != nil {
			h.log.Warn("signal: could not clear a finished confirmation from the record", "prompt_id", e.ID, "err", err)
		}
		return signalPending{}, nil, true, nil
	}
	return e, p, false, nil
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

// replacePending records next as the confirmation sender may answer. One
// still waiting before it is denied: only the newest question asked can
// be answered.
func (h *SignalHandler) replacePending(ctx context.Context, sender string, next signalPending) error {
	h.promptsMu.Lock()
	defer h.promptsMu.Unlock()
	old, _, err := h.loadPending(ctx, sender)
	if err != nil {
		return err
	}
	if old.ID != "" && old.ID != next.ID {
		if err := h.cfg.Prompts.Resolve(old.ID, PromptDenied, PromptScopeOnce); err == nil {
			h.log.Info("signal: earlier confirmation denied; a newer one replaced it", "prompt_id", old.ID)
		}
		h.takePendingScope(old.ID)
	}
	return h.storePending(ctx, sender, next)
}

// cancelPending denies the confirmation id that sender's new message
// replaced, drops it from the record, and reports whether the denial
// took: something else can resolve it first.
func (h *SignalHandler) cancelPending(ctx context.Context, sender, id string) bool {
	err := h.cfg.Prompts.Resolve(id, PromptDenied, PromptScopeOnce)
	if err != nil && !errors.Is(err, ErrPromptResolved) {
		h.log.Warn("signal: could not cancel a confirmation", "prompt_id", id, "err", err)
	}
	h.takePendingScope(id)
	h.dropPrompt(ctx, sender, id)
	return err == nil
}

// dropPrompt clears sender's record if it still names id.
func (h *SignalHandler) dropPrompt(ctx context.Context, sender, id string) {
	h.promptsMu.Lock()
	defer h.promptsMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signalCallTimeout)
	defer cancel()
	e, _, err := h.loadPending(ctx, sender)
	if err == nil && e.ID == id {
		err = h.storePending(ctx, sender, signalPending{})
	}
	if err != nil {
		h.log.Warn("signal: could not drop a finished confirmation from the record", "prompt_id", id, "err", err)
	}
}

// loadPending reads sender's record. One that cannot be parsed is
// dropped rather than refuse the sender's every message, and dropped
// reports that.
func (h *SignalHandler) loadPending(ctx context.Context, sender string) (e signalPending, dropped bool, err error) {
	if h.cfg.ChannelState == nil {
		return h.pendingPrompts[sender], false, nil
	}
	raw, err := h.cfg.ChannelState.Get(ctx, ChannelSignal, "prompts-"+sender)
	switch {
	case errors.Is(err, types.ErrNotFound):
		return signalPending{}, false, nil
	case err != nil:
		return signalPending{}, false, err
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		h.dropUnreadable(ctx, sender, err)
		return signalPending{}, true, nil
	}
	return e, false, nil
}

// dropUnreadable clears sender's unreadable record and denies the
// confirmation it named, so it cannot still be answered another way. The
// record cannot say which that was; the copy this node last wrote can.
// After a restart, or on a node that did not write it, there is no copy,
// and the confirmation waits until it expires.
func (h *SignalHandler) dropUnreadable(ctx context.Context, sender string, cause error) {
	last := h.pendingPrompts[sender]
	if err := h.storePending(ctx, sender, signalPending{}); err != nil {
		h.log.Warn("signal: could not clear the unreadable confirmation record", "sender", sender, "err", err)
	}
	if last.ID == "" {
		h.log.Warn("signal: unreadable confirmation record dropped; its confirmation is not known here and waits until it expires", "sender", sender, "err", cause)
		return
	}
	h.log.Warn("signal: unreadable confirmation record dropped; denying its confirmation", "sender", sender, "prompt_id", last.ID, "err", cause)
	if p, err := h.cfg.Prompts.Get(last.ID); err == nil && p.Channel == ChannelSignal && p.ChannelID == sender {
		if err := h.cfg.Prompts.Resolve(last.ID, PromptDenied, PromptScopeOnce); err != nil && !errors.Is(err, ErrPromptResolved) {
			h.log.Warn("signal: could not deny the unreadable record's confirmation", "prompt_id", last.ID, "err", err)
		}
	}
	h.takePendingScope(last.ID)
}

// storePending writes sender's record, and keeps a copy in memory.
func (h *SignalHandler) storePending(ctx context.Context, sender string, e signalPending) error {
	if h.cfg.ChannelState != nil {
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if err := h.cfg.ChannelState.Put(ctx, ChannelSignal, "prompts-"+sender, raw); err != nil {
			return err
		}
	}
	if e.ID == "" {
		delete(h.pendingPrompts, sender)
		return nil
	}
	if m := h.pendingPrompts[sender]; m.ID == e.ID && e.shown.IsZero() {
		e.shown = m.shown
	}
	h.pendingPrompts[sender] = e
	return nil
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
	newTurn := newTurnMessages(resp.Messages, resp.TurnStartIndex)
	h.conv.Append(responseContext(ctx, resp), session, cont.Request.TurnID, newTurn)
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
