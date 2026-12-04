package gateway

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// GitHubManagement handles a user's GitHub connection commands.
type GitHubManagement func(context.Context, *types.Claims, string, func(string)) (string, error)

func (h *TelegramHandler) registerGitHubCommand() {
	if h.cfg.GitHub == nil {
		return
	}
	h.commands.Register(&Command{Name: "github", Summary: "connect, inspect or disconnect your GitHub account privately", Handler: func(ctx context.Context, req CommandRequest) (string, error) {
		if req.Shared {
			return "", errors.New("github: use a private conversation")
		}
		fields := strings.Fields(req.Args)
		operation := "status"
		if len(fields) > 1 {
			return "Use /github connect, /github status or /github disconnect.", nil
		}
		if len(fields) == 1 {
			operation = fields[0]
		}
		if operation != "connect" && operation != "status" && operation != "disconnect" {
			return "Use /github connect, /github status or /github disconnect.", nil
		}
		chat, err := strconv.ParseInt(req.Session.ChannelID, 10, 64)
		if err != nil {
			return "", errors.New("github: private chat address unavailable")
		}
		return h.cfg.GitHub(ctx, req.Claims, operation, func(message string) { h.sendText(chat, message) })
	}})
}
