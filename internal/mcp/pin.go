package mcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// withheldTool is a listed tool whose definition is not the one approved for it.
type withheldTool struct {
	tool   Tool
	digest string
	change string
	// previous is the approved text of a changed tool; nil for a new one.
	previous *tools.MCPToolText
}

// pin is an approved definition: its digest, and its text kept capped so
// the operator can be shown what a later change replaces.
type pin struct {
	digest string
	text   tools.MCPToolText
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

// approvalText is t's description and schema as kept for the operator: the
// schema compacted, each field capped at approvalTextMax bytes.
func approvalText(t Tool) tools.MCPToolText {
	schema := string(t.InputSchema)
	if v := jsontext.Value(bytes.Clone(t.InputSchema)); v.Compact() == nil {
		schema = string(v)
	}
	return tools.MCPToolText{Description: capText(t.Description), Schema: capText(schema)}
}

// capText cuts s to approvalTextMax bytes on a rune boundary and says so.
func capText(s string) string {
	if len(s) <= approvalTextMax {
		return s
	}
	cut := approvalTextMax
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s [truncated: %d of %d bytes shown]", s[:cut], cut, len(s))
}

// shownText is what the confirmation prompt carries for text: server-authored,
// so quoted onto one line (it cannot start a line of the prompt's own wording)
// and marked untrusted. Empty text says so rather than showing an empty block.
func shownText(source, text string) string {
	if text == "" {
		return "(none)"
	}
	return strings.TrimSpace(untrustedText(source, strconv.Quote(text)))
}

// shownTexts is text, ready for the prompt, for tool on server.
func shownTexts(server, tool string, text tools.MCPToolText) tools.MCPToolText {
	source := "mcp:" + server + "." + tool
	return tools.MCPToolText{
		Description: shownText(source+" description", text.Description),
		Schema:      shownText(source+" input schema", text.Schema),
	}
}

// toolPinsLocked returns the server's approved definitions, and whether
// this is its first start, when whatever it lists becomes the approved set.
func (l *Loader) toolPinsLocked(server string) (map[string]pin, bool) {
	if pins, ok := l.pins[server]; ok {
		return pins, false
	}
	pins := map[string]pin{}
	l.pins[server] = pins
	return pins, true
}

// admitLocked returns t's pin, or withholds t on srv when it is not the
// definition approved for it. Withheld by default: a change is never auto-accepted.
func (l *Loader) admitLocked(srv *managedServer, pins map[string]pin, first bool, t Tool) (pin, bool) {
	digest, err := toolDigest(t)
	if err != nil {
		l.warned.Warn(l.log, "unpinnable\x00"+srv.name+"\x00"+t.Name,
			"mcp: tool withheld; its definition could not be canonicalised to pin it",
			"server", srv.name, "tool", t.Name, "err", err)
		return pin{}, false
	}
	approved, known := pins[t.Name]
	if first || approved.digest == digest {
		return pin{digest: digest, text: approvalText(t)}, true
	}
	w := withheldTool{tool: t, digest: digest, change: toolNew}
	if known {
		w.change = toolChanged
		w.previous = &approved.text
	}
	if srv.withheld == nil {
		srv.withheld = map[string]withheldTool{}
	}
	srv.withheld[t.Name] = w
	l.warned.Warn(l.log, "withheld\x00"+srv.name+"\x00"+t.Name+"\x00"+digest,
		"mcp: tool withheld until re-approved; its definition is not the approved one",
		"server", srv.name, "tool", t.Name, "change", w.change, "sha256", digest)
	return pin{}, false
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
	mt := &managedTool{tool: t, rawName: tool, server: srv, digest: w.digest}
	l.tools[t.Name] = mt
	l.pins[server][tool] = pin{digest: w.digest, text: approvalText(w.tool)}
	delete(srv.withheld, tool)
	l.log.Info("mcp: tool re-approved", "server", server, "tool", tool, "sha256", w.digest)
	return mt.toolDef(), nil
}

// pendingView lists the server's withheld tools by name and digest. Their text
// rides along for the approval prompt but stays out of mcp_list's JSON: it is
// what is not yet approved to reach the model.
func (srv *managedServer) pendingView() []tools.MCPPendingTool {
	if len(srv.withheld) == 0 {
		return nil
	}
	out := make([]tools.MCPPendingTool, 0, len(srv.withheld))
	for _, name := range slices.Sorted(maps.Keys(srv.withheld)) {
		w := srv.withheld[name]
		p := tools.MCPPendingTool{Tool: name, Change: w.change, SHA256: w.digest, Proposed: shownTexts(srv.name, name, approvalText(w.tool))}
		if w.previous != nil {
			prev := shownTexts(srv.name, name, *w.previous)
			p.Previous = &prev
		}
		out = append(out, p)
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
