package gateway

import (
	"context"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// handleMessage runs one Slack message as a turn.
//
// Deliberately the same sequence as the Telegram handler's: authorise,
// serialise on the conversation, load the transcript, run the agent
// under the responsiveness guards, persist the whole thread, reply.
// Where the two differ it is because Slack differs — the reply goes to
// a thread, and the conversation may have an audience.
func (h *SlackHandler) handleMessage(ctx context.Context, teamID string, ev slackEvent) {
	if !h.isAllowedChannel(ev.Channel) {
		// Deliberately silent to the room. A bot that announces its own
		// refusal in a channel it was not permitted to speak in has
		// just spoken in that channel.
		h.log.Info("slack: channel not in allowed_channels — dropping",
			"channel", ev.Channel, "user", ev.User)
		return
	}

	scope, ok := h.resolveScope(ev.User)
	if !ok {
		h.log.Warn("slack: no scope authorised for user — dropping",
			"slack_user_id", ev.User, "channel", ev.Channel)
		return
	}

	claims := &types.Claims{
		UserID: h.principalFor(ctx, teamID, ev.User),
		Scope:  scope,
	}
	claims.Roles = h.rolesFor(claims.UserID)

	if h.slackAnswer(ctx, teamID, ev) {
		return
	}
	convID := conversationID(ev)
	thread := replyThread(ev)
	shared := isSharedSlackConversation(ev)
	turnID := "slack-" + ev.Channel + "-" + ev.TS

	h.log.Debug("slack: message received",
		"turn_id", turnID,
		"slack_user_id", ev.User,
		"channel", ev.Channel,
		"conversation", convID,
		"shared", shared,
		"scope", scope)

	sessionRef := SessionRef{
		Channel:   ChannelSlack,
		ChannelID: convID,
		UserID:    claims.UserID,
	}

	// Files are never folded: the queue merges text only (#455).
	lease, disposition := h.gate.acquire(ctx, cacheKey(sessionRef), turnID, ev.Text, len(slackFilesToAttachments(ev.Files)) > 0)
	switch disposition {
	case Folded:
		h.log.Debug("slack: message folded into an in-flight turn",
			"turn_id", turnID, "conversation", convID)
		return
	case Dropped:
		h.log.Info("slack: message dropped by queue policy",
			"turn_id", turnID, "conversation", convID, "mode", h.gate.Mode())
		if h.gate.Mode() == QueueOff {
			h.sendText(ctx, ev.Channel, thread,
				"Still working on your previous message — send that again once I've replied.")
		}
		return
	}
	defer lease.Release()
	ctx = lease.Context()
	// Approval resumes bypass this cap: an approved action must never be dropped.
	if !h.turns.TryAcquire() {
		h.log.Warn("slack: turn capacity reached; asking the user to retry", "turn_id", turnID, "conversation", convID)
		h.sendText(ctx, ev.Channel, thread, turnCapacityReply)
		return
	}
	defer h.turns.Release()

	if !shared {
		if notice := h.questions.blocked(sessionRef, turnID); notice != "" {
			h.sendText(ctx, ev.Channel, thread, notice)
			return
		}
	}
	prior := h.conv.Load(ctx, sessionRef)

	// lease.Batch is this message plus anything folded into it while
	// it waited; using ev.Text alone would drop the fragments the gate
	// promised to answer.
	body := strings.Join(lease.Batch, "\n")
	if body == "" {
		body = ev.Text
	}
	body = stripBotMention(body, h.selfUserID())

	// Materialise any shared files so the vision/audio/pdf builtins can
	// open them by path. Best-effort: a download failure costs that
	// attachment, not the turn.
	im := IncomingMessage{
		Channel:     ChannelSlack,
		UserID:      claims.UserID,
		ChatID:      convID,
		Attachments: slackFilesToAttachments(ev.Files),
	}
	if err := h.downloadAttachments(ctx, turnID, &im); err != nil {
		h.log.Warn("slack: attachment download dir prep failed", "err", err, "turn_id", turnID)
	}
	if body == "" && im.HasMedia() {
		// A file with no comment still needs something for the model to
		// anchor on, or the turn is an empty user message.
		body = "(no comment — please inspect the attached file and respond)"
	}

	userID := claims.UserID
	agentReq := turn.Request{
		CheckpointQuestions: h.questions != nil && !shared && teamID != "" && ev.User != "" && slackChannelIsDM(ev.Channel),
		Message:             body,
		Attachments:         im.Attachments,
		Claims:              claims,
		TurnID:              turnID,
		Caps:                h.cfg.DefaultBudget,
		ConversationHistory: prior.Messages,
		ConversationSummary: prior.Summary,
		UntrustedExposure:   prior.UntrustedExposure,
		ConnectorProvenance: prior.ConnectorProvenance,
		Channel:             ChannelSlack,
		ChannelID:           convID,
		SharedConversation:  shared,
		BotID:               resolveTeamBot(ctx, h.cfg.TeamRouter, ChannelSlack, convID, userID),
	}

	// The placeholder goes up here, before the agent runs, and every
	// branch below rewrites it rather than posting again.
	turnCtx, responder, cleanup := h.startResponsivenessGuards(ctx, ev.Channel, thread, statusThread(ev))
	defer cleanup()

	resp, err := h.runner.Run(turnCtx, agentReq)
	err = leaseExecutionError(turnCtx, err)
	if err != nil {
		h.log.Error("slack: agent error", "turn_id", turnID, "err", err)
		// Into the placeholder: an error left beside a stale "working
		// on it" reads as two separate things having gone wrong.
		responder.writeFinal(ctx, classifyAgentError(err), nil)
		return
	}

	if resp.Question != nil {
		h.askSlack(turnCtx, teamID, ev.User, responder, agentReq, resp)
		h.SendAttachments(ctx, ev.Channel, thread, resp.Attachments, h.cfg.ArtifactOpener)
		return
	}
	if newTurn := newTurnMessages(resp.Messages, resp.TurnStartIndex); len(newTurn) > 0 {
		h.conv.Append(ctx, sessionRef, turnID, newTurn)
	}

	switch {
	case resp.NeedsConfirmation && h.cfg.Prompts != nil:
		// No return: files the turn made before pausing go with the prompt, as the resume never has them.
		h.sendConfirmationBlocks(ctx, responder, agentReq, resp, sessionRef)
	case resp.NeedsConfirmation:
		// No registry wired — render the reason as text. The turn
		// pauses safely either way; it just cannot be resumed by a tap.
		responder.writeFinal(ctx, "Confirmation required: "+resp.ConfirmationReason, nil)
	case resp.Reply == "":
		responder.writeFinal(ctx, "(empty reply)", nil)
	case shared:
		// No notice in a room. The nudge says how many proposals the
		// OPERATOR has waiting — their queue, not the channel's, and
		// the subject allowlist only decides who may be told, never
		// who is standing behind them. cmd/lobslaw's own comment warns
		// that a channel allowlist alone "would tell a group chat what
		// the operator has pending"; in Slack a group chat is the
		// normal case rather than the exception.
		responder.writeFinal(ctx, resp.Reply, nil)
	default:
		// Three subject spellings, because the operator's list could
		// hold any of them and matching only one is how a nudge ends up
		// configured, reported enabled, and unable to fire:
		//   - the resolved principal, when they bound an alias;
		//   - the channel-derived id, when they did not;
		//   - the bare Slack id, which is what ownerSubjects defaults
		//     to and the only one written in a config file by hand.
		responder.writeFinal(ctx, h.cfg.Notices.Append(ctx,
			ChannelSlack, convID, grantSubject(claims), resp.Reply,
			slackChannelSubject(teamID, ev.User), "user:"+ev.User), nil)
	}
	// After the text: a file the turn produced is context for the
	// reply, not a replacement for it.
	h.SendAttachments(ctx, ev.Channel, thread, resp.Attachments, h.cfg.ArtifactOpener)
}

// stripBotMention removes the leading "<@U…>" an app_mention carries.
//
// Slack delivers the raw mention markup in the text, so without this
// every turn in a channel begins with a token the model has to guess
// the meaning of, and a message that is ONLY a mention arrives as
// non-empty text with no content.
func stripBotMention(text, botUserID string) string {
	if botUserID == "" {
		return text
	}
	return strings.TrimSpace(strings.ReplaceAll(text, "<@"+botUserID+">", ""))
}

// sendText posts a reply, threading it when thread is set. Errors are
// logged rather than returned: the turn has already happened, and
// there is nowhere left to report a delivery failure to.
func (h *SlackHandler) sendText(ctx context.Context, channel, thread, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if err := h.api.postMessage(ctx, channel, thread, text); err != nil {
		h.log.Error("slack: postMessage failed",
			"channel", channel, "thread", thread, "err", err)
	}
}
