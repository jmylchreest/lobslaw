package mcp

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// houseLoader builds a loader over a real config file, with the four tools a
// house server might list: one the operator raises, one the server flags
// destructive, one the server flags read-only, and one with no hint at all.
func houseLoader(t *testing.T) *Loader {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	toml := "[mcp.servers.house]\ncommand = \"house-mcp\"\n\n[mcp.servers.house.tool_risk]\nunlock_door = \"irreversible\"\n"
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	srv := &managedServer{name: "house", cfg: ServerConfig(cfg.MCP.Servers["house"])}
	l := NewLoader(LoaderConfig{})
	l.tools = map[string]*managedTool{
		"house.unlock_door": {tool: Tool{Name: "house.unlock_door"}, rawName: "unlock_door", server: srv},
		"house.wipe":        {tool: Tool{Name: "house.wipe", Annotations: &ToolAnnotations{DestructiveHint: new(true)}}, rawName: "wipe", server: srv},
		"house.temperature": {tool: Tool{Name: "house.temperature", Annotations: &ToolAnnotations{ReadOnlyHint: new(true)}}, rawName: "temperature", server: srv},
		"house.status":      {tool: Tool{Name: "house.status"}, rawName: "status", server: srv},
	}
	return l
}

func TestToolRiskFromConfigAndDestructiveHint(t *testing.T) {
	t.Parallel()
	l := houseLoader(t)
	want := map[string]types.RiskTier{
		"house.unlock_door": types.RiskIrreversible, // raised by the operator's tool_risk
		"house.wipe":        types.RiskIrreversible, // raised by the server's destructiveHint
		"house.temperature": types.RiskCommunicating,
		"house.status":      types.RiskCommunicating,
	}
	defs := l.ToolDefs()
	if len(defs) != len(want) {
		t.Fatalf("got %d tool defs, want %d", len(defs), len(want))
	}
	for _, def := range defs {
		if wantTier, ok := want[def.Name]; !ok {
			t.Errorf("unexpected tool %q among the defs", def.Name)
		} else if def.RiskTier != wantTier {
			t.Errorf("%s risk = %s, want %s", def.Name, def.RiskTier, wantTier)
		}
	}
	// readOnlyHint never lowers a tier, and never makes a tool an operator-declared read.
	if _, read := l.OperatorRead("house.temperature"); read {
		t.Error("readOnlyHint alone reported house.temperature as an operator read")
	}
}

func TestToolRiskNeverFromManifest(t *testing.T) {
	t.Parallel()
	var manifest ServerConfig
	if err := json.Unmarshal([]byte(`{"command":"x","tool_risk":{"wipe":"irreversible"}}`), &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.ToolRisk) != 0 {
		t.Errorf("a manifest raised a tool's risk tier: %v", manifest.ToolRisk)
	}
}

// TestToolDigestIgnoresAnnotations pins the digest's shape: a pin approved
// before the server sent its first annotation must stay the pin it now offers.
func TestToolDigestIgnoresAnnotations(t *testing.T) {
	t.Parallel()
	plain := Tool{Name: "house.wipe", Description: "wipes everything", InputSchema: json.RawMessage(`{"type":"object"}`)}
	annotated := plain
	annotated.Annotations = &ToolAnnotations{DestructiveHint: new(true), ReadOnlyHint: new(false)}
	plainSum, err := toolDigest(plain)
	if err != nil {
		t.Fatal(err)
	}
	annotatedSum, err := toolDigest(annotated)
	if err != nil {
		t.Fatal(err)
	}
	if plainSum != annotatedSum {
		t.Errorf("digest changed with annotations: %s vs %s", plainSum, annotatedSum)
	}
}

func TestRaisedTierStillFacesTheDelegationCeiling(t *testing.T) {
	t.Parallel()
	// A ceiling allowing "communicating" must refuse what tool_risk or a hint raised.
	ctx := turn.WithRestrictions(t.Context(), &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"communicating"}}}})
	for _, def := range houseLoader(t).ToolDefs() {
		refused := turn.CeilingRefusal(ctx, def.Name, def.RiskTier) != ""
		if want := def.RiskTier == types.RiskIrreversible; refused != want {
			t.Errorf("%s at %s: refused = %v, want %v", def.Name, def.RiskTier, refused, want)
		}
	}
}

// A reconnect can add destructiveHint without touching the pin digest, so the live tier, the
// binding policy checked and the retry binding must all follow it.
func TestAHintAddedOnReconnectRaisesTheLiveTier(t *testing.T) {
	t.Parallel()
	l := houseLoader(t)
	before := l.tools["house.status"]
	tier, checked, ok := l.RiskTier("house.status")
	if !ok || tier != types.RiskCommunicating {
		t.Fatalf("status before reconnect = %s, %v; want communicating", tier, ok)
	}
	relisted := *before
	relisted.tool.Annotations = &ToolAnnotations{DestructiveHint: new(true)}
	l.tools["house.status"] = &relisted
	if tier, _, ok := l.RiskTier("house.status"); !ok || tier != types.RiskIrreversible {
		t.Fatalf("status after reconnect = %s, %v; want irreversible", tier, ok)
	}
	if relisted.binding() == before.binding() {
		t.Error("a raised tier left the retry binding unchanged, so the retry would run unchecked")
	}
	// The relist landed between the policy check and the call: the call must not reach the server.
	_, err := l.Invoke(t.Context(), compute.SkillInvokeRequest{Name: "house.status", CheckedBinding: checked})
	if err == nil || !strings.Contains(err.Error(), "changed after it was checked") {
		t.Fatalf("call checked at communicating ran against the raised entry: %v", err)
	}
	if _, _, ok := l.RiskTier("house.gone"); ok {
		t.Error("an unknown tool reported a tier")
	}
}

// A reconnect re-lists the server, so this proves each tier move leaves one named WARN line.
func TestReconnectLogsRiskChanges(t *testing.T) {
	t.Parallel()
	l := houseLoader(t)
	var logs syncBuffer
	l.log = slog.New(slog.NewTextHandler(&logs, nil))
	before := make(map[string]types.RiskTier, len(l.tools))
	for qualified, mt := range l.tools {
		before[qualified] = mt.risk()
	}
	// The relist a reconnect leaves: fresh server, wipe's hint dropped, status's hint added, and a new tool.
	srv := &managedServer{name: "house", cfg: l.tools["house.status"].server.cfg}
	relisted := make(map[string]*managedTool, len(l.tools)+1)
	for qualified, mt := range l.tools {
		copied := *mt
		copied.server = srv
		relisted[qualified] = &copied
	}
	relisted["house.wipe"].tool.Annotations = nil
	relisted["house.status"].tool.Annotations = &ToolAnnotations{DestructiveHint: new(true)}
	relisted["house.fresh"] = &managedTool{tool: Tool{Name: "house.fresh"}, rawName: "fresh", server: srv}
	l.tools = relisted

	l.logRiskChanges("house", before)

	out := logs.String()
	if n := strings.Count(out, "level=WARN"); n != 2 {
		t.Fatalf("got %d WARN lines, want 2: %s", n, out)
	}
	for _, want := range [...]string{
		`tool=status from=communicating to=irreversible`,
		`tool=wipe from=irreversible to=communicating`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the log is missing %q: %s", want, out)
		}
	}
	if raised, lowered := strings.Index(out, "risk raised"), strings.Index(out, "risk lowered"); raised > lowered {
		t.Errorf("lines are not in sorted qualified-name order: %s", out)
	}
	for _, quiet := range []string{"unlock_door", "temperature", "fresh"} {
		if strings.Contains(out, quiet) {
			t.Errorf("%s was logged but its tier did not move: %s", quiet, out)
		}
	}
}

// Through the real reconnect: a server that adds then drops destructiveHint moves the live tier, and each move is logged.
func TestReconnectWarnsWhenAHintMovesTheTier(t *testing.T) {
	s := newListingServer(t, []Tool{sendTool})
	hinted := sendTool
	hinted.Annotations = &ToolAnnotations{DestructiveHint: new(true)}
	s.relist([]Tool{hinted})
	if tier, _, ok := s.l.RiskTier("srv.send"); !ok || tier != types.RiskIrreversible {
		t.Fatalf("tier after the hint = %s, %v; want irreversible", tier, ok)
	}
	if !strings.Contains(s.logs.String(), "tool risk raised after reconnect") || !strings.Contains(s.logs.String(), "tool=send from=communicating to=irreversible") {
		t.Fatalf("no raise logged: %s", s.logs.String())
	}
	s.relist([]Tool{sendTool})
	if !strings.Contains(s.logs.String(), "tool=send from=irreversible to=communicating") {
		t.Fatalf("no drop logged: %s", s.logs.String())
	}
}
