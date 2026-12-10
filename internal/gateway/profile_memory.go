package gateway

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type ProfileMemory interface {
	Generation(ctx context.Context, ref SessionRef) string
	Command(ctx context.Context, ref SessionRef, action, field string) (string, error)
}

const ProfileMemoryCommand = "profile_memory"

func registerProfileMemory(cs *CommandSet, service ProfileMemory) {
	if service == nil {
		return
	}
	cs.Register(&Command{
		Name: ProfileMemoryCommand, Summary: "manage automatic private profile memory",
		Handler: func(ctx context.Context, req CommandRequest) (string, error) {
			if req.Shared || !req.profileDM || req.Claims == nil || req.Claims.UserID == "" || req.Claims.UserID == types.AnonymousUserID {
				return "", errors.New("profile memory requires an authenticated private conversation")
			}
			action, field, _ := strings.Cut(strings.TrimSpace(req.Args), " ")
			ref := req.Session
			ref.UserID = req.Claims.UserID
			return service.Command(ctx, ref, strings.ToLower(action), strings.TrimSpace(field))
		},
	})
}

type ProfileTurn struct {
	Generation string
	Text       string
	Scope      string
	Order      uint64
	EventUnix  int64
	Resume     bool
	Complete   bool
}

type profileSessionStore interface {
	AppendProfileTurn(ctx context.Context, ref SessionRef, turnID string, msgs []turn.Message, supersede bool, profile ProfileTurn) error
}

func profileTurn(ctx context.Context, service ProfileMemory, req turn.Request, plain string, order uint64, eventUnix int64) *ProfileTurn {
	if service == nil || req.SharedConversation || req.BotID != "" || req.Principal.IsBot() ||
		req.Claims == nil || req.Claims.UserID == "" || req.Claims.UserID == types.AnonymousUserID || plain == "" || plain != req.Message || order == 0 || eventUnix <= 0 ||
		len(req.Attachments) != 0 || req.UntrustedExposure || req.ConnectorProvenance == turn.ProvenanceDerived {
		return nil
	}
	generation := service.Generation(ctx, SessionRef{Channel: req.Channel, ChannelID: req.ChannelID, UserID: req.Claims.UserID})
	if generation == "" {
		return nil
	}
	return &ProfileTurn{Generation: generation, Text: plain, Scope: req.Claims.Scope, Order: order, EventUnix: eventUnix}
}

func appendProfileTurn(ctx context.Context, c *conversationLog, ref SessionRef, turnID string, msgs []turn.Message, edit bool, profile *ProfileTurn, resp *turn.Response) {
	if profile != nil {
		clean := !resp.UntrustedExposure && resp.ConnectorProvenance == turn.ProvenanceClean
		profile.Complete = clean && !resp.NeedsConfirmation && strings.TrimSpace(resp.Reply) != ""
		if !profile.Complete && (!clean || !resp.NeedsConfirmation) {
			profile = nil
		}
	}
	c.appendTurn(ctx, ref, turnID, msgs, edit, profile)
}

func verifiedTelegramProfileDM(msg *tgMessage) bool {
	return msg.Chat.Type == "private" && msg.From != nil && !msg.From.IsBot && msg.From.ID > 0 && msg.From.ID == msg.Chat.ID
}

func resumeProfileTurn(service ProfileMemory, req turn.Request) *ProfileTurn {
	if service == nil || req.SharedConversation || req.BotID != "" || req.Principal.IsBot() || req.Claims == nil || req.Claims.UserID == "" {
		return nil
	}
	return &ProfileTurn{Resume: true}
}

func slackProfileEvent(ts string) (uint64, int64) {
	const slackFractionDigits = 6
	sec, fraction, ok := strings.Cut(ts, ".")
	if !ok || len(fraction) != slackFractionDigits {
		return 0, 0
	}
	n, _ := strconv.ParseUint(sec+fraction, 10, 64)
	const microsPerSecond = 1_000_000
	return n, int64(n / microsPerSecond)
}
