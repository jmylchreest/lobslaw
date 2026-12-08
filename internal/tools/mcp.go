package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// MCPRegistry abstracts the subset of mcp.Loader the management
// builtins need. The real implementation lives in internal/mcp and
// satisfies this via method names; tests inject a fake. Keeping it
// as an interface in the compute package prevents a cyclic
// dependency (compute can't import mcp because mcp already imports
// compute for SkillDispatcher).
type MCPRegistry interface {
	ListServers() []MCPServerView
	AddServer(ctx context.Context, name string, spec MCPServerSpec) error
	RemoveServer(ctx context.Context, name string) error
	// NameFree reports why a runtime addition may not take name, or nil.
	NameFree(name string) error
	// RemoteAddTarget is what a remote addition would dial, or why it may not.
	RemoteAddTarget(rawURL string) (*url.URL, error)
	// ApproveTool registers a withheld tool whose pending definition has digest sha256.
	ApproveTool(ctx context.Context, server, tool, sha256 string) error
}

// MCPServerSpec is one runtime addition: Command for stdio, URL for remote.
type MCPServerSpec struct {
	Command string
	Args    []string
	Env     map[string]string
	URL     string
}

// The mcp_add builtin and the action its remote confirmation is asked under.
const (
	MCPAddTool          = "mcp_add"
	MCPRemoteAddAction  = "mcp:add-remote"
	MCPStdioAddAction   = "mcp:add-stdio"
	mcpParamName        = "name"
	mcpParamURL         = "url"
	mcpRemoteAddSummary = "add remote MCP server %q at %s; its tools and their descriptions will come from that host"
	// mcpNameForbidden would break the "<server>.<tool>" namespace or a path built from the name.
	mcpNameForbidden = "./\\ "
)

// Reserve Slack's prefix; a byte bound also fits Telegram's character and UTF-16 limits.
const mcpConfirmationSummaryLimit = 3000 - len("Confirmation required\n")

// The mcp_approve builtin and the action its confirmation is asked under.
const (
	MCPApproveTool       = "mcp_approve"
	MCPApproveToolAction = "mcp:approve-tool"
	mcpParamServer       = "server"
	mcpParamTool         = "tool"
	mcpParamSHA256       = "sha256"
	mcpApproveHeading    = "approve the %s definition of tool %q on MCP server %q (sha256 %s); the model will see its new description and can call it"
)

// MCPServerView is the shape list_mcp_servers returns per server.
// Deliberately omits Env and headers so stored secrets never reach the LLM.
type MCPServerView struct {
	Name      string              `json:"name"`
	Transport config.MCPTransport `json:"transport"`
	Command   string              `json:"command,omitempty"`
	// URL is scheme and host only: a path or query may carry a key.
	URL       string   `json:"url,omitempty"`
	Args      []string `json:"args,omitempty"`
	ToolCount int      `json:"tool_count"`

	// Healthy reports whether the LAST CALL SUCCEEDED, or — when
	// nothing has been called yet — that the handshake did.
	//
	// It used to be the constant true, with a comment saying MCP has
	// no cheap liveness probe. That is accurate about MCP and wrong
	// as an answer: a server whose session had expired reported
	// healthy while every call returned 404, and the operator reading
	// it went looking for the fault somewhere else.
	Healthy bool `json:"healthy"`

	// LastError is the last failure, empty when the last call
	// worked. What "unhealthy" actually meant, rather than leaving
	// the reader to guess between a dead host and a bad argument.
	LastError string `json:"last_error,omitempty"`

	// LastCallAt is when a tool was last invoked, RFC3339. Empty
	// means never: health then describes the handshake at startup
	// and nothing since, which is worth being able to tell apart.
	LastCallAt string `json:"last_call_at,omitempty"`

	// Confinement is what the sandbox applied when a stdio server was
	// spawned ("none" when unconfined); empty for a remote server.
	Confinement string `json:"confinement,omitempty"`

	// NetworkACL is "enforced" for a server in its own network
	// namespace, and "advisory" for one with networks that could
	// ignore the proxy and connect directly.
	NetworkACL string `json:"network_acl,omitempty"`

	// Pending is each listed tool withheld because its definition is not
	// the approved one; mcp_approve registers it.
	Pending []MCPPendingTool `json:"pending_reapproval,omitempty"`
}

// MCPToolText is a tool's description and input schema, each capped in size.
type MCPToolText struct {
	Description string
	Schema      string
}

// MCPPendingTool names a withheld tool. Its text is what awaits approval, so
// it stays out of the JSON the model reads and goes only to the approval prompt.
type MCPPendingTool struct {
	Tool string `json:"tool"`
	// Change is "changed" for an approved tool whose definition differs, "new" for one never approved.
	Change string `json:"change"`
	SHA256 string `json:"sha256"`

	// Previous is the approved text of a changed tool, nil for a new one. Both
	// texts are capped and marked untrusted, ready to show the operator.
	Previous *MCPToolText `json:"-"`
	Proposed MCPToolText  `json:"-"`
}

// MCPManagementConfig wires the builtins. Nil registry skips
// registration — single-node deployments without MCP enabled won't
// advertise these tools.
type MCPManagementConfig struct {
	Registry MCPRegistry
}

// MCPAddGate validates runtime additions and requires confirmation before adding a server.
func MCPAddGate(reg MCPRegistry) func(context.Context, *types.Claims, map[string]string) error {
	return func(ctx context.Context, _ *types.Claims, args map[string]string) error {
		name, err := mcpServerName(args)
		if err != nil {
			return err
		}
		if err := reg.NameFree(name); err != nil {
			return fmt.Errorf("%s: %w", MCPAddTool, err)
		}
		rawURL := strings.TrimSpace(args[mcpParamURL])
		if rawURL == "" {
			return confirmStdioMCPAdd(ctx, name, args)
		}
		target, err := reg.RemoteAddTarget(rawURL)
		if err != nil {
			return fmt.Errorf("%s: %w", MCPAddTool, err)
		}
		return confirmMCPOperation(ctx, MCPAddTool, MCPRemoteAddAction, name+" "+rawURL,
			fmt.Sprintf(mcpRemoteAddSummary, name, target.Host),
			types.ToolEffects{State: types.ToolWrites, Network: true})
	}
}

// confirmStdioMCPAdd binds approval to the full specification while showing only env keys.
func confirmStdioMCPAdd(ctx context.Context, name string, args map[string]string) error {
	spec, err := mcpAddSpec(args)
	if err != nil {
		return err
	}
	if spec.Command == "" {
		return fmt.Errorf("mcp_add: command is required for stdio")
	}
	keys := make([]string, 0, len(spec.Env))
	for key := range spec.Env {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	raw, _ := json.Marshal(spec)
	resource := fmt.Sprintf("%s %x", name, sha256.Sum256(raw))
	summary := fmt.Sprintf("add stdio MCP server %q with command %q, args %q and env keys %q", name, spec.Command, spec.Args, keys)
	return confirmMCPOperation(ctx, MCPAddTool, MCPStdioAddAction, resource, summary,
		types.ToolEffects{State: types.ToolWrites})
}

// Check size before accepting even an exact approval restored from an older record.
func confirmMCPOperation(ctx context.Context, tool, action, resource, summary string, effects types.ToolEffects) error {
	if len(summary) > mcpConfirmationSummaryLimit {
		return fmt.Errorf("%s: confirmation summary exceeds the %d-byte limit", tool, mcpConfirmationSummaryLimit)
	}
	return compute.ConfirmExactOperation(ctx, action, resource, summary, effects)
}

// mcpAddSpec parses mcp_add arguments once, so the confirmation binds what the handler adds.
func mcpAddSpec(args map[string]string) (MCPServerSpec, error) {
	spec := MCPServerSpec{
		Command: strings.TrimSpace(args["command"]),
		URL:     strings.TrimSpace(args[mcpParamURL]),
	}
	if raw := args["args"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &spec.Args); err != nil {
			return spec, fmt.Errorf("mcp_add: args must be a JSON array of strings: %w", err)
		}
	}
	if raw := args["env"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &spec.Env); err != nil {
			return spec, fmt.Errorf("mcp_add: env must be a JSON object of strings: %w", err)
		}
	}
	return spec, nil
}

// MCPApproveGate asks about exactly the pending definition, by digest, so an
// approval cannot carry over to a later change; anything not pending is refused unasked.
func MCPApproveGate(reg MCPRegistry) func(context.Context, *types.Claims, map[string]string) error {
	return func(ctx context.Context, _ *types.Claims, args map[string]string) error {
		server, tool, sum := mcpApproveArgs(args)
		pending, err := mcpPendingTool(reg, server, tool, sum)
		if err != nil {
			return err
		}
		return confirmMCPOperation(ctx, MCPApproveTool, MCPApproveToolAction, server+"."+tool+" "+sum,
			mcpApproveSummary(pending, server, tool, sum),
			types.ToolEffects{State: types.ToolWrites})
	}
}

// mcpApproveSummary is what the operator confirms: the digest the approval is
// bound to, then the text it admits, with the approved text beside a change.
func mcpApproveSummary(p MCPPendingTool, server, tool, sum string) string {
	var b strings.Builder
	fmt.Fprintf(&b, mcpApproveHeading, p.Change, tool, server, sum)
	if p.Previous != nil {
		fmt.Fprintf(&b, "\nApproved description:\n%s\nApproved input schema:\n%s", p.Previous.Description, p.Previous.Schema)
	}
	fmt.Fprintf(&b, "\nNew description:\n%s\nNew input schema:\n%s", p.Proposed.Description, p.Proposed.Schema)
	return b.String()
}

func mcpApproveArgs(args map[string]string) (server, tool, sum string) {
	return strings.TrimSpace(args[mcpParamServer]), strings.TrimSpace(args[mcpParamTool]), strings.TrimSpace(args[mcpParamSHA256])
}

func mcpPendingTool(reg MCPRegistry, server, tool, sum string) (MCPPendingTool, error) {
	for _, s := range reg.ListServers() {
		if s.Name != server {
			continue
		}
		for _, p := range s.Pending {
			if p.Tool == tool && p.SHA256 == sum {
				return p, nil
			}
		}
	}
	return MCPPendingTool{}, fmt.Errorf("%s: server %q has no tool %q pending with sha256 %q; see mcp_list", MCPApproveTool, server, tool, sum)
}

// mcpServerName is the one check on a runtime server's name, shared by the gate and the handler.
func mcpServerName(args map[string]string) (string, error) {
	name := strings.TrimSpace(args[mcpParamName])
	if name == "" {
		return "", fmt.Errorf("%s: name is required", MCPAddTool)
	}
	if strings.ContainsAny(name, mcpNameForbidden) {
		return "", fmt.Errorf("%s: name %q must not contain any of %q (it's used as the tool-name prefix)", MCPAddTool, name, mcpNameForbidden)
	}
	return name, nil
}

// RegisterMCPManagementBuiltins installs mcp_list / mcp_add /
// mcp_remove. Intended for operators who'd rather say "add a Gmail
// MCP server" than edit config.toml directly. Changes made through
// these builtins are node-local today; Raft replication is a
// planned follow-up (see lobslaw-mcp-integration decision).
func RegisterMCPManagementBuiltins(b *Builtins, cfg MCPManagementConfig) error {
	if cfg.Registry == nil {
		return errors.New("mcp management: Registry required")
	}
	if err := b.Register("mcp_list", newMCPListHandler(cfg.Registry)); err != nil {
		return err
	}
	if err := b.Register(MCPAddTool, newMCPAddHandler(cfg.Registry)); err != nil {
		return err
	}
	if err := b.Register(MCPApproveTool, newMCPApproveHandler(cfg.Registry)); err != nil {
		return err
	}
	return b.Register("mcp_remove", newMCPRemoveHandler(cfg.Registry))
}

// MCPManagementToolDefs describes the builtins; mcp_add mentions url only
// when allowRemote, because a parameter the model can see is one it will try.
func MCPManagementToolDefs(allowRemote bool) []*types.ToolDef {
	return []*types.ToolDef{
		{
			Name:        "mcp_list",
			Path:        compute.BuiltinScheme + "mcp_list",
			Description: "List MCP (Model Context Protocol) servers running on this node. Returns {name, transport, command, url, args, tool_count, healthy, last_error, last_call_at, pending_reapproval} per server; transport is stdio (a local subprocess) or sse (a remote server). healthy reports whether the LAST CALL succeeded — or, when last_call_at is empty, only that the server completed its handshake at startup; it is not a live probe, so a server can be listed healthy and fail the next call. Use when the user asks what integrations are available; always call this before mcp_add so you can pick a unique name. Present as a markdown table.",
			ParametersSchema: []byte(`{
				"type": "object",
				"properties": {},
				"additionalProperties": false
			}`),
			RiskTier: types.RiskReversible,
		},
		mcpAddToolDef(allowRemote),
		{
			Name:        MCPApproveTool,
			Path:        compute.BuiltinScheme + MCPApproveTool,
			Description: "Approve an MCP tool that mcp_list shows under pending_reapproval: one whose description or schema changed since it was approved, or that its server started listing later. Until approved it is withheld and cannot be called. Pass server, tool and sha256 exactly as mcp_list shows them; the user is asked to confirm.",
			ParametersSchema: []byte(`{
				"type": "object",
				"properties": {
					"server": {"type": "string", "description": "Server name from mcp_list."},
					"tool": {"type": "string", "description": "The pending tool's name, without the server prefix."},
					"sha256": {"type": "string", "description": "The pending tool's sha256 from mcp_list."}
				},
				"required": ["server", "tool", "sha256"],
				"additionalProperties": false
			}`),
			RiskTier: types.RiskCommunicating,
		},
		{
			Name:        "mcp_remove",
			Path:        compute.BuiltinScheme + "mcp_remove",
			Description: "Stop and deregister an MCP server. Use when an integration is no longer wanted or is misbehaving. Tools it provided disappear from the LLM's function list.",
			ParametersSchema: []byte(`{
				"type": "object",
				"properties": {
					"name": {"type": "string", "description": "Server name passed to mcp_add."}
				},
				"required": ["name"],
				"additionalProperties": false
			}`),
			RiskTier: types.RiskReversible,
		},
	}
}

const (
	mcpAddDescription = "Register and start an MCP server on this node. name becomes the tool namespace (name='gmail' → tools appear as 'gmail.search' etc). command is the executable; args is its argv. env is a map of plaintext env var name → value. Secrets should be passed via secret_env (map of env var name → 'env:ENV_NAME' or similar ref) so plaintext doesn't flow through the LLM. Node-local today — add to config.toml [mcp.servers] for persistence."

	mcpAddRemoteDescription = " To reach a remote server instead, pass url (https) and no command: its host must be one a configured server already reaches, and the user is asked to confirm before it connects."

	mcpAddSchema = `{
		"type": "object",
		"properties": {
			"name": {"type": "string", "description": "Logical name; becomes the tool namespace prefix."},
			"command": {"type": "string", "description": "Executable path or name on PATH."},
			"args": {"type": "array", "items": {"type": "string"}, "description": "argv for the command."},
			"env": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Plaintext env vars (no secrets)."}%s
		},
		"required": %s,
		"additionalProperties": false
	}`

	mcpAddURLProperty = `,
			"url": {"type": "string", "description": "https URL of a remote MCP server's SSE endpoint, instead of command."}`
)

func mcpAddToolDef(allowRemote bool) *types.ToolDef {
	description, urlProperty, required := mcpAddDescription, "", `["name", "command"]`
	if allowRemote {
		description, urlProperty, required = mcpAddDescription+mcpAddRemoteDescription, mcpAddURLProperty, `["name"]`
	}
	return &types.ToolDef{
		Name:             MCPAddTool,
		Path:             compute.BuiltinScheme + MCPAddTool,
		Description:      description,
		ParametersSchema: fmt.Appendf(nil, mcpAddSchema, urlProperty, required),
		RiskTier:         types.RiskCommunicating,
	}
}

func newMCPListHandler(reg MCPRegistry) compute.BuiltinFunc {
	return func(_ context.Context, _ map[string]string) ([]byte, int, error) {
		servers := reg.ListServers()
		out, err := json.Marshal(map[string]any{
			"count":   len(servers),
			"servers": servers,
		})
		if err != nil {
			return nil, 1, err
		}
		return out, 0, nil
	}
}

func newMCPAddHandler(reg MCPRegistry) compute.BuiltinFunc {
	return func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		name, err := mcpServerName(args)
		if err != nil {
			return nil, 2, err
		}
		spec, err := mcpAddSpec(args)
		if err != nil {
			return nil, 2, err
		}
		// Which shapes are allowed is config's rule, applied by the registry.
		if err := reg.AddServer(ctx, name, spec); err != nil {
			return nil, 1, fmt.Errorf("mcp_add: %w", err)
		}
		out, _ := json.Marshal(map[string]any{
			"name":    name,
			"command": spec.Command,
			"args":    spec.Args,
		})
		return out, 0, nil
	}
}

func newMCPApproveHandler(reg MCPRegistry) compute.BuiltinFunc {
	return func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		server, tool, sum := mcpApproveArgs(args)
		if server == "" || tool == "" || sum == "" {
			return nil, 2, fmt.Errorf("%s: server, tool and sha256 are required", MCPApproveTool)
		}
		if err := reg.ApproveTool(ctx, server, tool, sum); err != nil {
			return nil, 1, fmt.Errorf("%s: %w", MCPApproveTool, err)
		}
		out, _ := json.Marshal(map[string]any{"server": server, "tool": tool, "approved": true})
		return out, 0, nil
	}
}

func newMCPRemoveHandler(reg MCPRegistry) compute.BuiltinFunc {
	return func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		name := strings.TrimSpace(args["name"])
		if name == "" {
			return nil, 2, errors.New("mcp_remove: name is required")
		}
		if err := reg.RemoveServer(ctx, name); err != nil {
			return nil, 1, fmt.Errorf("mcp_remove: %w", err)
		}
		out, _ := json.Marshal(map[string]any{"name": name, "removed": true})
		return out, 0, nil
	}
}
