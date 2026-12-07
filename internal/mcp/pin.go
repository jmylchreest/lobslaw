package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// withheldTool is a listed tool whose definition is not the one approved for it.
type withheldTool struct {
	tool   Tool
	digest string
	change string
}

// What happened to a withheld tool's definition, as mcp_list reports it.
const (
	toolChanged = "changed"
	toolNew     = "new"
)

// toolDigest is the sha256 of the tool's RFC 8785 canonical JSON, so key
// order and whitespace in its schema are not a change.
func toolDigest(t Tool) (string, error) {
	raw, err := json.Marshal(struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema jsontext.Value `json:"inputSchema,omitzero"`
	}{t.Name, t.Description, t.InputSchema})
	if err != nil {
		return "", err
	}
	// Not json.Deterministic: it orders Go maps, and the schema is a raw value it copies as sent.
	v := jsontext.Value(raw)
	if err := v.Canonicalize(); err != nil {
		return "", err
	}
	sum := sha256.Sum256(v)
	return hex.EncodeToString(sum[:]), nil
}

// toolPinsLocked returns the server's approved definitions, and whether
// this is its first start, when whatever it lists becomes the approved set.
func (l *Loader) toolPinsLocked(server string) (map[string]string, bool) {
	if pins, ok := l.pins[server]; ok {
		return pins, false
	}
	pins := map[string]string{}
	l.pins[server] = pins
	return pins, true
}

// admitLocked returns t's digest, or withholds t on srv when it is not the
// definition approved for it. Withheld by default: a change is never auto-accepted.
func (l *Loader) admitLocked(srv *managedServer, pins map[string]string, first bool, t Tool) (string, bool) {
	digest, err := toolDigest(t)
	if err != nil {
		l.warned.Warn(l.log, "unpinnable\x00"+srv.name+"\x00"+t.Name,
			"mcp: tool withheld; its definition could not be canonicalised to pin it",
			"server", srv.name, "tool", t.Name, "err", err)
		return "", false
	}
	approved, known := pins[t.Name]
	if first || approved == digest {
		return digest, true
	}
	change := toolNew
	if known {
		change = toolChanged
	}
	if srv.withheld == nil {
		srv.withheld = map[string]withheldTool{}
	}
	srv.withheld[t.Name] = withheldTool{tool: t, digest: digest, change: change}
	l.warned.Warn(l.log, "withheld\x00"+srv.name+"\x00"+t.Name+"\x00"+digest,
		"mcp: tool withheld until re-approved; its definition is not the approved one",
		"server", srv.name, "tool", t.Name, "change", change, "sha256", digest)
	return "", false
}

// ApproveTool registers a withheld tool and pins its definition. sha256
// must be the one pending, so an approval covers exactly what was shown.
func (l *Loader) ApproveTool(server, tool, sha256 string) (*types.ToolDef, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	srv, ok := l.servers[server]
	if !ok {
		return nil, fmt.Errorf("mcp: server %q is not running", server)
	}
	w, ok := srv.withheld[tool]
	if !ok {
		return nil, fmt.Errorf("mcp: server %q has no tool %q pending re-approval", server, tool)
	}
	if w.digest != sha256 {
		return nil, fmt.Errorf("mcp: tool %q on server %q is now pending as sha256 %s, not %s", tool, server, w.digest, sha256)
	}
	t, ok := l.vetTool(server, srv.cfg, w.tool)
	if !ok {
		return nil, fmt.Errorf("mcp: tool %q on server %q: its schema could not be vetted", tool, server)
	}
	t.Name = server + "." + tool
	mt := &managedTool{tool: t, rawName: tool, server: srv}
	l.tools[t.Name] = mt
	l.pins[server][tool] = w.digest
	delete(srv.withheld, tool)
	l.log.Info("mcp: tool re-approved", "server", server, "tool", tool, "sha256", w.digest)
	return mt.toolDef(), nil
}

// pendingView lists the server's withheld tools for mcp_list, by name and
// digest only: their text is what is not yet approved to reach the model.
func (srv *managedServer) pendingView() []tools.MCPPendingTool {
	if len(srv.withheld) == 0 {
		return nil
	}
	out := make([]tools.MCPPendingTool, 0, len(srv.withheld))
	for _, name := range slices.Sorted(maps.Keys(srv.withheld)) {
		w := srv.withheld[name]
		out = append(out, tools.MCPPendingTool{Tool: name, Change: w.change, SHA256: w.digest})
	}
	return out
}

// missingToolErr names a withheld tool as such, so the model reports it rather than retrying.
func (l *Loader) missingToolErr(qualified string) error {
	server, raw, _ := strings.Cut(qualified, ".")
	l.mu.Lock()
	defer l.mu.Unlock()
	if srv, ok := l.servers[server]; ok {
		if _, held := srv.withheld[raw]; held {
			return fmt.Errorf("mcp: tool %q is withheld until its definition is re-approved; see mcp_list", qualified)
		}
	}
	return fmt.Errorf("mcp: tool %q not found", qualified)
}
