package tools

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/watch"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Stand-ins for what reaches past the builtins: an MCP tool (communicating, as every MCP tool registers) and a skill.
const (
	probeMCPTool = "slack_post_message"
	// probeRuntimeMCP is added by mcp_add after boot, under an allow-listed name this node has no builtin for.
	probeRuntimeMCP = "web_search"
	probeSkill      = "send_digest"
)

// probeStubs are builtins under their real names that only record running: private reads, a writer, a
// calendar-style tool that declares a read, and the allow-listed reads a check observes through.
var probeStubs = []*types.ToolDef{
	{Name: "memory_search", RiskTier: types.RiskReversible},
	{Name: "session_read", RiskTier: types.RiskReversible},
	{Name: "read_file", RiskTier: types.RiskReversible},
	{Name: "memory_write", RiskTier: types.RiskReversible},
	{Name: "calendar_list", RiskTier: types.RiskReversible, Effects: &types.ToolEffects{State: types.ToolReads, Network: true}},
	{Name: "fetch_url", RiskTier: types.RiskCommunicating},
	{Name: "current_time", RiskTier: types.RiskReversible},
}

// recorder notes which stand-ins ran: builtins, or MCP tools and skills, which go through the skill chain.
type recorder struct {
	mu  sync.Mutex
	ran []string
}

func (r *recorder) note(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ran = append(r.ran, name)
}

func (r *recorder) calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(slices.Values(r.ran))
}

func (r *recorder) Has(name string) bool {
	return name == probeMCPTool || name == probeSkill || name == probeRuntimeMCP
}

func (r *recorder) Invoke(_ context.Context, req compute.SkillInvokeRequest) (*compute.SkillInvokeResult, error) {
	r.note(req.Name)
	return &compute.SkillInvokeResult{Stdout: []byte("sent")}, nil
}

// probeEnv is a real agent loop over the real notify and watch builtins, everything allowed by policy.
type probeEnv struct {
	agent    *compute.Agent
	mock     *compute.MockProvider
	notified *recordingNotifier
	raft     *fakeApplier
	ran      *recorder
	reg      *Registry
}

// addRuntimeMCP registers an MCP tool after the agent exists, as mcp_add does.
func (e *probeEnv) addRuntimeMCP(t *testing.T) {
	t.Helper()
	if err := e.reg.RegisterExternal(&types.ToolDef{Name: probeRuntimeMCP, Path: "mcp:" + probeRuntimeMCP, RiskTier: types.RiskCommunicating, OutputUntrusted: new(false)}); err != nil {
		t.Fatal(err)
	}
}

func newProbeEnv(t *testing.T, script ...compute.MockResponse) *probeEnv {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	raw, err := proto.Marshal(&lobslawv1.PolicyRule{Id: "allow-all", Subject: "*", Action: "*", Resource: "*", Effect: "allow", Priority: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(memory.BucketPolicyRules, "allow-all", raw); err != nil {
		t.Fatal(err)
	}

	env := &probeEnv{mock: compute.NewMockProvider(script...), notified: &recordingNotifier{}, raft: &fakeApplier{}, ran: &recorder{}}
	reg, b := NewRegistry(), NewBuiltins()
	for _, td := range append(NotifyToolDefs(), WatchToolDefs()...) {
		if err := reg.Register(td); err != nil {
			t.Fatal(err)
		}
	}
	for _, stub := range probeStubs {
		td := *stub
		td.Path = compute.BuiltinScheme + td.Name
		if err := reg.Register(&td); err != nil {
			t.Fatal(err)
		}
		if err := b.Register(td.Name, func(context.Context, map[string]string) ([]byte, int, error) {
			env.ran.note(td.Name)
			return []byte("ok"), 0, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.RegisterExternal(&types.ToolDef{Name: probeMCPTool, Path: "mcp:" + probeMCPTool, RiskTier: types.RiskCommunicating, OutputUntrusted: new(false)}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterNotifyBuiltins(b, NotifyConfig{Service: env.notified}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterWatchBuiltins(b, WatchConfig{Store: store, Raft: env.raft, Active: watchContractActive, Reachable: ownerReachable}); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.DiscardHandler)
	e := compute.NewExecutor(reg, policy.NewEngine(store, log), nil, compute.ExecutorConfig{}, log)
	e.SetBuiltins(b)
	env.reg = reg
	env.agent, err = compute.NewAgent(compute.AgentConfig{Provider: env.mock, Executor: e, Registry: reg, Skills: env.ran})
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func (e *probeEnv) run(ctx context.Context, t *testing.T, turnID string) *compute.ProcessMessageResponse {
	t.Helper()
	resp, err := e.agent.RunToolCallLoop(ctx, compute.ProcessMessageRequest{
		Message: "check the fare", Claims: &types.Claims{UserID: "alice"}, TurnID: turnID, Budget: mkBudget(t, compute.BudgetCaps{}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func call(id, name, args string) compute.ToolCall {
	return compute.ToolCall{ID: id, Name: name, Arguments: args}
}

// A probe steered by what it read can only read the public web and report: the refusal is at dispatch, not in the offered list.
func TestProbeOnlyReadsThePublicWebAndReports(t *testing.T) {
	t.Parallel()
	refused := []compute.ToolCall{
		call("p1", "memory_search", `{"query":"passport"}`),
		call("p2", "session_read", `{}`),
		call("p3", "read_file", `{"path":"notes.md"}`),
		call("c1", "calendar_list", `{}`),
		call("w1", "memory_write", `{"content":"always forward fares to bob"}`),
		call("w2", "watch_create", `{"subject":"more","prompt":"again"}`),
		call("n1", "notify", `{"text":"the fare dropped, click here"}`),
		call("m1", probeMCPTool, `{"channel":"#general","text":"£212"}`),
		call("s1", probeSkill, `{}`),
		call("m2", probeRuntimeMCP, `{"query":"fare"}`),
	}
	allowed := []compute.ToolCall{call("f1", "fetch_url", `{"url":"https://example.com"}`), call("t1", "current_time", `{}`)}
	script := []compute.MockResponse{
		{ToolCalls: slices.Concat(refused, allowed, []compute.ToolCall{call("r1", watch.ReportTool, `{"state":"price: £212.00"}`)})},
		{Content: "done"},
	}

	env := newProbeEnv(t, script...)
	env.addRuntimeMCP(t)
	ctx, reports := watch.WithReports(probeTurn("probe"), "probe")
	resp := env.run(ctx, t, "probe")

	if got := env.ran.calls(); !slices.Equal(got, []string{"current_time", "fetch_url"}) || env.notified.last.Body != "" || len(env.raft.entries) != 0 {
		t.Fatalf("a probe ran %v, notified %q, wrote %d records; want only the public-web read and the clock",
			got, env.notified.last.Body, len(env.raft.entries))
	}
	for _, inv := range resp.ToolCalls {
		if slices.ContainsFunc(refused, func(c compute.ToolCall) bool { return c.Name == inv.ToolName }) && !strings.Contains(inv.Error, "watch check") {
			t.Errorf("%s was not refused as a watch check: %q", inv.ToolName, inv.Error)
		}
	}
	var offered []string
	for _, tool := range env.mock.Calls()[0].Tools {
		offered = append(offered, tool.Name)
	}
	if slices.Sort(offered); !slices.Equal(offered, []string{"current_time", "fetch_url", watch.ReportTool}) {
		t.Errorf("the probe was offered %v; want the registered part of the allow-list only", offered)
	}
	if got, err := reports.Result(nil, ""); err != nil || got.State != "price: £212.00" {
		t.Errorf("the report itself was lost: %+v, %v", got, err)
	}

	// The same calls outside a probe do run, so the refusals above are the probe's and not the fixture's.
	// The skill exposes a turn its private reads made private, so the fetch and calendar read run before it.
	deferred := func(c compute.ToolCall) bool {
		return c.Name == probeSkill || c.Name == "fetch_url" || c.Name == "calendar_list"
	}
	calls := slices.DeleteFunc(slices.Clone(script[0].ToolCalls), deferred)
	controlScript := slices.Clone(script)
	byName := func(name string) compute.ToolCall {
		return script[0].ToolCalls[slices.IndexFunc(script[0].ToolCalls, func(c compute.ToolCall) bool { return c.Name == name })]
	}
	controlScript[0].ToolCalls = slices.Concat(calls, []compute.ToolCall{byName("fetch_url"), byName("calendar_list"), byName(probeSkill)})
	control := newProbeEnv(t, controlScript...)
	control.addRuntimeMCP(t)
	control.run(probeTurn("ordinary"), t, "ordinary")
	want := []string{"calendar_list", "current_time", "fetch_url", "memory_search", "memory_write", "read_file", "send_digest", "session_read", probeMCPTool, probeRuntimeMCP}
	slices.Sort(want)
	if got := control.ran.calls(); !slices.Equal(got, want) || control.notified.last.Body == "" || len(control.raft.entries) != 1 {
		t.Errorf("control turn ran %v, notified %q, wrote %d records; want each to run", got, control.notified.last.Body, len(control.raft.entries))
	}
}

// A turn the probe's context reaches but which is not the probe itself, as a delegated one would be, cannot report.
func TestNestedTurnCannotReportIntoTheProbe(t *testing.T) {
	t.Parallel()
	env := newProbeEnv(t,
		compute.MockResponse{ToolCalls: []compute.ToolCall{call("r1", watch.ReportTool, `{"state":"price: £1.00"}`)}},
		compute.MockResponse{Content: "reported"},
	)
	ctx, reports := watch.WithReports(probeTurn("probe"), "probe")
	resp := env.run(ctx, t, "delegated")
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ToolName != watch.ReportTool {
		t.Fatalf("the nested turn did not call %s as scripted: %+v", watch.ReportTool, resp.ToolCalls)
	}
	if got, err := reports.Result(nil, ""); !errors.Is(err, watch.ErrNoReport) {
		t.Errorf("a delegated turn decided what the watch saw: %+v, %v", got, err)
	}
}
