package node

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"github.com/jmylchreest/lobslaw/internal/mcp"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// mcpRuntime is the registry the management builtins see: the loader,
// plus an egress role for each remote server added at runtime, and its
// tools in the compute registry the agent offers the model.
type mcpRuntime struct {
	*mcp.Loader
	n *Node
}

// AddServer starts the server, then offers its vetted tools to the agent like a boot-time server's.
func (r mcpRuntime) AddServer(ctx context.Context, name string, spec tools.MCPServerSpec) error {
	if err := r.connect(ctx, name, spec); err != nil {
		return err
	}
	r.n.registerMCPToolDefs(r.ServerToolDefs(name))
	return nil
}

// connect pins a remote addition's role before it dials, since an unknown role is denied by the proxy.
func (r mcpRuntime) connect(ctx context.Context, name string, spec tools.MCPServerSpec) error {
	if spec.URL == "" {
		return r.Loader.AddServer(ctx, name, spec)
	}
	target, err := r.RemoteAddTarget(spec.URL)
	if err != nil {
		return err
	}
	// Before pinning, so a taken name never lends its role a host even briefly.
	if err := r.NameFree(name); err != nil {
		return err
	}
	if !r.n.mcpRemotes.pin(name, target.Hostname()) {
		return fmt.Errorf("mcp: server %q already registered", name)
	}
	r.n.refreshMCPEgress()
	if err := r.Loader.AddServer(ctx, name, spec); err != nil {
		r.n.mcpRemotes.unpin(name)
		r.n.refreshMCPEgress()
		return err
	}
	return nil
}

// ApproveTool registers a withheld tool, replacing the definition the agent was offered before it changed.
func (r mcpRuntime) ApproveTool(_ context.Context, server, tool, sha256 string) error {
	def, err := r.Loader.ApproveTool(server, tool, sha256)
	if err != nil {
		return err
	}
	defs := []*types.ToolDef{def}
	r.n.unregisterMCPToolDefs(defs)
	r.n.registerMCPToolDefs(defs)
	return nil
}

func (r mcpRuntime) RemoveServer(ctx context.Context, name string) error {
	defs := r.ServerToolDefs(name)
	if err := r.Loader.RemoveServer(ctx, name); err != nil {
		return err
	}
	r.n.unregisterMCPToolDefs(defs)
	if r.n.mcpRemotes.unpin(name) {
		r.n.refreshMCPEgress()
	}
	return nil
}

func (n *Node) refreshMCPEgress() {
	if n.onMCPEgressRefresh != nil {
		n.onMCPEgressRefresh()
	}
	if err := n.refreshEgressACL(); err != nil {
		n.log.Warn("mcp: egress ACL refresh failed", "err", err)
	}
}

// mcpRemotePins maps each runtime remote server to the one host its role may reach.
type mcpRemotePins struct {
	mu    sync.Mutex
	hosts map[string]string
}

func (p *mcpRemotePins) pin(name, host string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, taken := p.hosts[name]; taken {
		return false
	}
	if p.hosts == nil {
		p.hosts = map[string]string{}
	}
	p.hosts[name] = host
	return true
}

func (p *mcpRemotePins) unpin(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.hosts[name]
	delete(p.hosts, name)
	return ok
}

func (p *mcpRemotePins) snapshot() map[string]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.hosts)
}
