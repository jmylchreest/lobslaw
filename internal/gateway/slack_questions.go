package gateway

import (
	"context"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func (h *SlackHandler) askSlack(ctx context.Context, team, user string, r *slackResponder, req turn.Request, resp *turn.Response) {
	r.out.Lock()
	defer r.out.Unlock()
	r.mu.Lock()
	r.final = true
	r.mu.Unlock()
	r.clearStatus(ctx)
	q, err := checkpoint(req, resp, team, user)
	if err != nil || h.questions == nil {
		r.write(ctx, questionFailed, nil)
		return
	}
	// Always use a fresh root for text replies. The original session ID is
	// saved separately and can itself be a threaded DM.
	ts := r.placeholder()
	if ts == "" {
		ts, err = h.api.postMessageTS(ctx, r.channel, "", "Preparing a question…")
		if err != nil || ts == "" {
			h.sendText(ctx, r.channel, "", questionFailed)
			return
		}
	}
	key := chatTurnKey(r.channel, ts)
	if err = h.questions.save(key, q); err != nil {
		r.write(ctx, questionFailed, nil)
		return
	}
	buttons := make([]any, 0, len(q.Choices)+1)
	var prompt strings.Builder
	prompt.WriteString(q.prompt(resp.Question, "Use a button or reply in this thread."))
	for i, choice := range q.Choices {
		// Slack limits button labels to 75 characters. Keep the full option
		// visible and use a numbered label when a suggestion is longer.
		label := choice
		if len([]rune(choice)) > 75 {
			label = "Option " + strconv.Itoa(i+1)
			prompt.WriteString("\n" + label + " — " + choice)
		}
		buttons = append(buttons, button(label, q.action(strconv.Itoa(i)), ""))
	}
	buttons = append(buttons, button("Stop", q.action("stop"), "danger"))
	text := prompt.String()
	blocks := []any{slackPlainSection(text), map[string]any{"type": "actions", "elements": buttons}}
	if err = h.api.updateMessage(ctx, r.channel, ts, text, blocks); err != nil {
		_, _ = h.questions.Consume(key, q.ID)
		h.sendText(ctx, r.channel, "", questionFailed)
	}
}

func (h *SlackHandler) slackAnswer(ctx context.Context, team string, ev slackEvent) bool {
	if h.questions == nil || ev.ThreadTS == "" || ev.ChannelType != "im" || !slackChannelIsDM(ev.Channel) {
		return false
	}
	text := ev.Text
	if len(ev.Files) > 0 {
		text = ""
	}
	return h.handleSlackAnswer(ctx, team, ev.User, ev.Channel, ev.ThreadTS, "", text)
}

func (h *SlackHandler) handleSlackAnswer(ctx context.Context, team, user, channel, ts, action, text string) bool {
	handler := questionHandler{
		store: h.questions, gate: h.gate, slots: h.turns, router: h.cfg.TeamRouter, caps: h.cfg.DefaultBudget,
		claims: func(ctx context.Context) *types.Claims {
			scope, ok := h.resolveScope(user)
			if !ok || !h.isAllowedChannel(channel) {
				return nil
			}
			principal := h.principalFor(ctx, team, user)
			return &types.Claims{UserID: principal, Scope: scope, Roles: h.rolesFor(principal)}
		},
		closeCard: func(q *channelQuestion, stopped bool) {
			text := q.receipt(stopped)
			_ = h.api.updateMessage(ctx, channel, ts, text, []any{slackPlainSection(text)})
		},
		notify: func(s string) { h.sendText(ctx, channel, ts, s) },
		resume: func(ctx context.Context, c *Continuation, q *channelQuestion, answer string) {
			turnCtx, r, done := h.startResponsivenessGuards(ctx, channel, ts, ts)
			defer done()
			resp, err := h.questions.resume(turnCtx, c, q, answer, h.conv)
			if err != nil {
				r.writeFinal(ctx, classifyAgentError(err), nil)
				return
			}
			switch {
			case resp.NeedsConfirmation && h.cfg.Prompts != nil:
				h.sendConfirmationBlocks(ctx, r, c.Request, resp, q.Session)
			case resp.NeedsConfirmation:
				r.writeFinal(ctx, "Confirmation required: "+resp.ConfirmationReason, nil)
			case resp.Reply == "":
				r.writeFinal(ctx, "(empty reply)", nil)
			default:
				r.writeFinal(ctx, resp.Reply, nil)
			}
			h.SendAttachments(ctx, channel, ts, resp.Attachments, h.cfg.ArtifactOpener)
		},
	}
	return handler.handle(ctx, channelReply{key: chatTurnKey(channel, ts), team: team, sender: user, action: action, text: text})
}
