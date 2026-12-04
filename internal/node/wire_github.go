package node

import (
	"context"
	"errors"
	"fmt"

	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func (n *Node) wireGitHub(b *tools.Builtins) error {
	c := n.cfg.Security.GitHub.WithDefaults()
	if !c.Enabled {
		return nil
	}
	if n.credentialSvc == nil || n.policyEngine == nil {
		return errors.New("github requires local memory and policy services")
	}
	var secret string
	if c.ClientSecretRef != "" {
		var err error
		secret, err = n.resolveAPIKey(c.ClientSecretRef)
		if err != nil {
			return errors.New("github: could not resolve client secret")
		}
	}
	svc, err := github.New(github.Config{ClientID: c.ClientID, ClientSecret: secret, APIBaseURL: c.APIBaseURL, Client: egress.For(github.EgressRole).HTTPClient(), Credentials: n.credentialSvc.ForConnector("github")})
	if err != nil {
		return err
	}
	n.githubSvc = svc
	if err := tools.RegisterGitHubBuiltins(b, svc); err != nil {
		return err
	}
	for _, td := range tools.GitHubToolDefs() {
		if err := n.toolRegistry.Register(td); err != nil {
			return err
		}
	}
	return nil
}

func (n *Node) githubManagement() gateway.GitHubManagement {
	if n.githubSvc == nil {
		return nil
	}
	return func(ctx context.Context, claims *types.Claims, operation string, notify func(string)) (string, error) {
		if claims == nil || claims.UserID == "" {
			return "", errors.New("github: authentication required")
		}
		decision, err := n.policyEngine.Evaluate(ctx, claims, gateway.CommandAction, "github")
		if err != nil || decision.Effect != types.EffectAllow {
			return "", errors.New("github: command denied by policy")
		}
		ctx = turn.WithIdentity(ctx, turn.Identity{UserID: claims.UserID, Principal: n.identityResolver().Resolve(claims.UserID), Scope: claims.Scope, Roles: claims.Roles})
		switch operation {
		case "connect":
			info, err := n.githubSvc.Begin(ctx, notify)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Open %s and enter code %s. Install the GitHub App on your chosen repositories first. I will confirm the connected account here.", info.URL, info.Code), nil
		case "status":
			status, err := n.githubSvc.Status(ctx)
			if err != nil {
				return "", err
			}
			if status.Pending {
				return "GitHub authorisation is pending. Complete the device flow or use /github disconnect to cancel.", nil
			}
			if !status.Connected {
				return "GitHub is not connected. Connect with /github connect.", nil
			}
			return "Connected GitHub account: " + status.Login + ".", nil
		case "disconnect":
			if err := n.githubSvc.Disconnect(ctx); err != nil {
				return "", err
			}
			return "GitHub disconnected. Local credentials removed. Uninstall the app in GitHub to revoke its repository access as well.", nil
		default:
			return "", errors.New("github: unknown management operation")
		}
	}
}
