package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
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
	mcpParamName        = "name"
	mcpParamURL         = "url"
	mcpRemoteAddSummary = "add remote MCP server %q at %s; its tools and their descriptions will come from that host"
	// mcpNameForbidden would break the "<server>.<tool>" namespace or a path built from the name.
	mcpNameForbidden = "./\\ "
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
}

// MCPManagementConfig wires the builtins. Nil registry skips
// registration — single-node deployments without MCP enabled won't
// advertise these tools.
type MCPManagementConfig struct {
	Registry MCPRegistry
}

// MCPAddGate refuses a remote mcp_add that would fail or reach outside the operator's
// hosts, and asks about the rest by name and host:port; a stdio addition passes through.
func MCPAddGate(reg MCPRegistry) func(context.Context, *types.Claims, map[string]string) error {
	return func(ctx context.Context, _ *types.Claims, args map[string]string) error {
		rawURL := strings.TrimSpace(args[mcpParamURL])
		if rawURL == "" {
			return nil
		}
		name, err := mcpServerName(args)
		if err != nil {
			return err
		}
		if err := reg.NameFree(name); err != nil {
			return fmt.Errorf("%s: %w", MCPAddTool, err)
		}
		target, err := reg.RemoteAddTarget(rawURL)
		if err != nil {
			return fmt.Errorf("%s: %w", MCPAddTool, err)
		}
		return compute.ConfirmExactOperation(ctx, MCPRemoteAddAction, name+" "+rawURL,
			fmt.Sprintf(mcpRemoteAddSummary, name, target.Host),
			types.ToolEffects{State: types.ToolWrites, Network: true})
	}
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
	return b.Register("mcp_remove", newMCPRemoveHandler(cfg.Registry))
}

// MCPManagementToolDefs describes the builtins; mcp_add mentions url only
// when allowRemote, because a parameter the model can see is one it will try.
func MCPManagementToolDefs(allowRemote bool) []*types.ToolDef {
	return []*types.ToolDef{
		{
			Name:        "mcp_list",
			Path:        compute.BuiltinScheme + "mcp_list",
			Description: "List MCP (Model Context Protocol) servers running on this node. Returns {name, transport, command, url, args, tool_count, healthy, last_error, last_call_at} per server; transport is stdio (a local subprocess) or sse (a remote server). healthy reports whether the LAST CALL succeeded — or, when last_call_at is empty, only that the server completed its handshake at startup; it is not a live probe, so a server can be listed healthy and fail the next call. Use when the user asks what integrations are available; always call this before mcp_add so you can pick a unique name. Present as a markdown table.",
			ParametersSchema: []byte(`{
				"type": "object",
				"properties": {},
				"additionalProperties": false
			}`),
			RiskTier: types.RiskReversible,
		},
		mcpAddToolDef(allowRemote),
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
		spec := MCPServerSpec{
			Command: strings.TrimSpace(args["command"]),
			URL:     strings.TrimSpace(args[mcpParamURL]),
		}
		if raw, ok := args["args"]; ok && raw != "" {
			if err := json.Unmarshal([]byte(raw), &spec.Args); err != nil {
				return nil, 2, fmt.Errorf("mcp_add: args must be a JSON array of strings: %w", err)
			}
		}
		if raw, ok := args["env"]; ok && raw != "" {
			if err := json.Unmarshal([]byte(raw), &spec.Env); err != nil {
				return nil, 2, fmt.Errorf("mcp_add: env must be a JSON object of strings: %w", err)
			}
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
