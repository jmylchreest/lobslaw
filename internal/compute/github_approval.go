package compute

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// GitHubWriteTool is the closed set of connector actions needing a repository decision.
func GitHubWriteTool(name string) bool {
	switch name {
	case "github_comment", "github_review", "github_merge", "github_create_branch", "github_commit", "github_open_pull_request":
		return true
	default:
		return false
	}
}

func (e *Executor) confirmInvocationExposure(ctx context.Context, claims *types.Claims, tool *types.ToolDef, params map[string]string) (context.Context, error) {
	if tool.Path != BuiltinScheme+tool.Name || !GitHubWriteTool(tool.Name) {
		return e.confirmTurnExposure(ctx, tool, params)
	}
	if edge := turn.CeilingRefusal(ctx, tool.Name, tool.RiskTier); edge != "" {
		return ctx, fmt.Errorf("%w: tool %q exceeds ceiling %s", ErrPolicyDenied, tool.Name, edge)
	}
	return ctx, e.checkGitHubWrite(ctx, claims, tool.Name, params)
}

func (e *Executor) checkGitHubWrite(ctx context.Context, claims *types.Claims, name string, params map[string]string) error {
	if err := checkTaskExecution(ctx); err != nil {
		return err
	}
	owner, repo := params["owner"], params["repo"]
	if owner == "" || repo == "" || strings.ContainsAny(owner+repo, "/\x00\r\n") {
		return fmt.Errorf("github: valid owner and repo required")
	}
	action := "github:" + strings.TrimPrefix(name, "github_")
	resource := strings.ToLower(owner + "/" + repo)
	dec, err := e.policyDecision(ctx, claims, action, resource)
	if err != nil {
		return err
	}
	// No rule means ask; an explicit denial beats any approval or exact allow.
	if dec.Effect == types.EffectDeny && dec.RuleID != "" {
		return fmt.Errorf("%w: %s", ErrPolicyDenied, dec.Reason)
	}
	mode, _ := ctx.Value(exposedActionsKey{}).(types.ExposedActions)
	if turn.ExposureFrom(ctx) && mode == types.ExposedActionsDeny {
		return fmt.Errorf("%w: exposed_actions=deny refuses %s", ErrPolicyDenied, name)
	}
	id, _ := turn.IdentityFrom(ctx)
	bot := id.BotID != "" && id.Principal == identity.Bot(id.BotID) && id.BotOwner != "" && claims != nil
	// A Hob's own rules also apply, so carrying its owner's claims cannot widen either.
	if bot && claims.UserID != id.Principal.String() {
		botClaims := *claims
		botClaims.UserID = id.Principal.String()
		dec, err = e.policyDecision(ctx, &botClaims, action, resource)
		if err != nil {
			return err
		}
		if dec.Effect == types.EffectDeny && dec.RuleID != "" {
			return fmt.Errorf("%w: %s", ErrPolicyDenied, dec.Reason)
		}
	}
	exact := bot && dec.Effect == types.EffectAllow && dec.Subject == "user:"+id.Principal.String() && dec.Action == action && dec.Resource == resource
	flagged := turn.RestrictionsFrom(ctx).GetFlagged()
	approval, err := githubApprovalResource(name, resource, params)
	if err != nil {
		return err
	}
	if (exact && !flagged) || turnApproved(ctx, action, approval) {
		return nil
	}
	reason := "Outbound, irreversible GitHub write"
	if turn.ExposureFrom(ctx) {
		reason = exposedActionsReason + "; " + reason
	}
	if flagged {
		reason = flaggedWorkReason + "; " + reason
	}
	summary, err := githubApprovalSummary(reason, name, resource, params)
	if err != nil {
		return err
	}
	// One-shot approval per call; never a conversation grant or standing exception.
	return &ConfirmationRequest{inner: ErrRequireConfirm, Action: action, Resource: approval, Summary: summary}
}

// githubApprovalResource binds an approval to the exact write so it cannot be reused.
func githubApprovalResource(name, resource string, params map[string]string) (string, error) {
	payload, err := json.Marshal(struct {
		Tool   string            `json:"tool"`
		Params map[string]string `json:"params"`
	}{name, params})
	if err != nil {
		return "", fmt.Errorf("github: encode write for approval: %w", err)
	}
	digest := sha256.Sum256(payload)
	return resource + "#" + params["number"] + " sha256:" + hex.EncodeToString(digest[:]), nil
}

// githubApprovalSummary refuses oversized fields so approvers see all they approve.
func githubApprovalSummary(reason, name, resource string, params map[string]string) (string, error) {
	var summary strings.Builder
	summary.WriteString(reason + ": " + name + " " + resource + "#" + params["number"])
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		value := params[key]
		if len(value) > githubApprovalPreviewBytes {
			return "", fmt.Errorf("github: %s is %d bytes, over the %d bytes an approval can show; split it into shorter writes", key, len(value), githubApprovalPreviewBytes)
		}
		summary.WriteString("\n" + key + ": " + strconv.Quote(value))
	}
	return summary.String(), nil
}
