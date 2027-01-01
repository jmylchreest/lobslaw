package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/trace"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const catalogTestSchema = `{"type":"object","properties":{"id":{"type":"string"},"limit":{"type":"integer"}},"required":["id"]}`

func TestToolCatalog(t *testing.T) {
	admitted := []Tool{
		{Name: "inventory.update", CatalogServer: "inventory", Description: "Update an item. More detail.", Parameters: json.RawMessage(catalogTestSchema)},
		{Name: "inventory.find", CatalogServer: "inventory", Description: "Find an item. Then read its metadata.", Parameters: json.RawMessage(catalogTestSchema)},
	}
	folded, groups := foldToolCatalog(admitted, nil, nil)
	if len(folded) != 1 || folded[0].Name != "inventory" {
		t.Fatalf("catalog = %+v", folded)
	}
	want := "find{id,limit?}: Find an item.\nupdate{id,limit?}: Update an item."
	if !strings.Contains(folded[0].Description, want) {
		t.Fatalf("description = %q, want legend %q", folded[0].Description, want)
	}
	reversed := slices.Clone(admitted)
	slices.Reverse(reversed)
	again, _ := foldToolCatalog(reversed, nil, nil)
	wire := func(tools []Tool) []byte {
		raw, err := json.Marshal(toOpenAIRequest(ChatRequest{Tools: tools}, "").Tools)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if !bytes.Equal(wire(folded), wire(again)) {
		t.Fatal("catalog changed when the input order changed")
	}

	for _, tt := range []struct {
		args, tool, output, problem string
	}{
		{`{"op":"help","args":{}}`, "inventory", "find, update", ""},
		{`{"op":"help","args":{"topic":"find"}}`, "inventory", "Find an item. Then read its metadata.\n\n" + catalogTestSchema, ""},
		{`{"op":"help","args":{"topic":"unknown"}}`, "inventory", "", `unknown operation "unknown"`},
		{`{"op":"unknown","args":{}}`, "inventory", "", `unknown operation "unknown"`},
		{`{"op":"find","args":{"id":4}}`, "inventory.find", "", catalogTestSchema},
		{`{"op":"find","args":{"limit":4}}`, "inventory.find", "", catalogTestSchema},
		{`{"op":"find","args":{"id":"a","limit":1.5}}`, "inventory.find", "", catalogTestSchema},
		{`{"op":"find","args":null}`, "inventory.find", "", catalogTestSchema},
		{`{"op":"find","args":{"id":"a","limit":9007199254740993}}`, "inventory.find", "", ""},
	} {
		t.Run(tt.args, func(t *testing.T) {
			call, reply := groups["inventory"].resolve(ToolCall{ID: "call", Name: "inventory", Arguments: tt.args}, func(Tool) bool { return true })
			if call.Name != tt.tool || call.ID != "call" || reply.Output != tt.output || !strings.Contains(reply.Error, tt.problem) || (tt.problem == "" && reply.Error != "") {
				t.Fatalf("call = %+v, reply = %+v", call, reply)
			}
			if reply == (catalogReply{}) && call.Arguments != `{"id":"a","limit":9007199254740993}` {
				t.Fatalf("inner args = %q", call.Arguments)
			}
		})
	}
}

func TestToolCatalogSize(t *testing.T) {
	var flat []Tool
	for _, action := range []string{"find", "list", "read", "review", "summarize", "compare"} {
		for _, record := range []string{"assets", "orders", "shipments", "returns", "suppliers"} {
			description := fmt.Sprintf("%s inventory %s by reference and status. Results use the requested warehouse when provided. Use the returned cursor to continue through records and keep the same filters when requesting the next page.", action, record)
			schema := `{"type":"object","properties":{"reference":{"type":"string","description":"Inventory record or external order reference."},"status":{"type":"string","description":"Filter by the current lifecycle status."},"warehouse":{"type":"string","description":"Warehouse code to narrow matching records."},"limit":{"type":"integer","description":"Maximum number of matching records to return."}},"required":["reference","status"]}`
			flat = append(flat, Tool{Name: "inventory." + action + "_" + record, CatalogServer: "inventory", Description: description, Parameters: json.RawMessage(schema)})
		}
	}
	lean, _ := foldToolCatalog(flat, nil, nil)
	size := func(tools []Tool) int {
		raw, err := json.Marshal(toOpenAIRequest(ChatRequest{Tools: tools}, "").Tools)
		if err != nil {
			t.Fatal(err)
		}
		return len(raw)
	}
	flatSize, leanSize := size(flat), size(lean)
	if len(lean) != 1 || leanSize >= flatSize {
		t.Fatalf("flat = %d bytes, dispatcher = %d bytes", flatSize, leanSize)
	}
	t.Logf("native tools JSON: flat = %d bytes, dispatcher = %d bytes", flatSize, leanSize)
}

func TestToolCatalogAdmission(t *testing.T) {
	admitted := []Tool{
		{Name: "inventory.find", CatalogServer: "inventory", Parameters: json.RawMessage(catalogTestSchema)},
		{Name: "inventory.update", CatalogServer: "inventory", Parameters: json.RawMessage(catalogTestSchema)},
		{Name: "weather.today", CatalogServer: "weather"},
		{Name: "current_time", Builtin: true, Parameters: json.RawMessage(catalogTestSchema)},
		{Name: "list_files", Builtin: true},
		{Name: "external"},
	}
	provider := NewMockProvider(
		MockResponse{ToolCalls: []ToolCall{
			{ID: "blocked", Name: "inventory", Arguments: `{"op":"update","args":{}}`},
			{ID: "help", Name: "inventory", Arguments: `{"op":"help","args":{"topic":"update"}}`},
		}},
		MockResponse{Content: "done"},
	)
	a, err := NewAgent(AgentConfig{
		Provider:        provider,
		BuiltinHotTools: new([]string{"current_time"}),
		Soul:            func() *types.SoulConfig { return &types.SoulConfig{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	bot := &BotProfile{Tools: []string{"inventory.find", "current_time", "list_files", "external"}}
	resp, err := a.RunToolCallLoop(t.Context(), ProcessMessageRequest{Message: "check tools", Tools: admitted, Bot: bot, Budget: mkBudget(t, BudgetCaps{})})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ToolCalls) != 2 || resp.BudgetState.ToolCalls != 2 {
		t.Fatalf("calls = %+v, budget = %+v", resp.ToolCalls, resp.BudgetState)
	}
	for _, invocation := range resp.ToolCalls {
		if !strings.Contains(invocation.Error, `unknown operation "update"`) {
			t.Fatalf("forbidden operation was recognized: %+v", invocation)
		}
	}
	for _, call := range provider.Calls() {
		if len(call.Tools) != 4 || call.Tools[0].Name != "current_time" || call.Tools[1].Name != "external" ||
			call.Tools[2].Name != "inventory" || call.Tools[3].Name != "tools" {
			t.Fatalf("tools = %+v", call.Tools)
		}
		if !bytes.Equal(call.Tools[0].Parameters, admitted[3].Parameters) ||
			strings.Contains(string(call.Tools[2].Parameters), "update") || strings.Contains(call.Tools[2].Description, "update") {
			t.Fatalf("unexpected catalogue: %+v", call.Tools)
		}
		prompt := call.Messages[0].Content
		if !strings.Contains(prompt, "Dispatchers (choose an operation with op): inventory, tools") ||
			!strings.Contains(prompt, "Time: current_time") || strings.Contains(prompt, "inventory.find") ||
			strings.Contains(prompt, "weather") || strings.Contains(prompt, "update{") {
			t.Fatalf("unexpected Available Tools summary in %q", prompt)
		}
	}
}

func TestToolCatalogLeanProvider(t *testing.T) {
	tools := []Tool{
		{Name: "current_time", Builtin: true},
		{Name: "list_files", Builtin: true},
		{Name: "external"},
	}
	leanProvider := func(t *testing.T, lean bool, hot *[]string) (*Agent, *MockProvider) {
		t.Helper()
		provider := NewMockProvider(MockResponse{Content: "done"})
		registry := NewProviderRegistry()
		registry.Register(ProviderEntry{Label: "small", Client: provider, LeanTools: lean})
		a, err := NewAgent(AgentConfig{
			Provider:        provider,
			Providers:       registry,
			PrimaryLabel:    "small",
			BuiltinHotTools: hot,
			Soul:            func() *types.SoulConfig { return &types.SoulConfig{} },
		})
		if err != nil {
			t.Fatal(err)
		}
		return a, provider
	}
	wireTools := func(t *testing.T, a *Agent, provider *MockProvider) []string {
		t.Helper()
		if _, err := a.RunToolCallLoop(t.Context(), ProcessMessageRequest{
			Message: "check tools", Tools: tools, Budget: mkBudget(t, BudgetCaps{}),
		}); err != nil {
			t.Fatal(err)
		}
		calls := provider.Calls()
		if len(calls) != 1 {
			t.Fatalf("provider calls = %d, want 1", len(calls))
		}
		var names []string
		for _, tool := range calls[0].Tools {
			names = append(names, tool.Name)
		}
		return names
	}

	t.Run("lean folds cold builtins", func(t *testing.T) {
		a, provider := leanProvider(t, true, nil)
		if got := wireTools(t, a, provider); !slices.Equal(got, []string{"external", "tools"}) {
			t.Fatalf("wire tools = %v", got)
		}
	})
	t.Run("provider without lean keeps the flat catalogue", func(t *testing.T) {
		a, provider := leanProvider(t, false, nil)
		if got := wireTools(t, a, provider); !slices.Equal(got, []string{"current_time", "list_files", "external"}) {
			t.Fatalf("wire tools = %v", got)
		}
	})
	t.Run("configured hot tools win over lean", func(t *testing.T) {
		a, provider := leanProvider(t, true, new([]string{"current_time"}))
		if got := wireTools(t, a, provider); !slices.Equal(got, []string{"current_time", "external", "tools"}) {
			t.Fatalf("wire tools = %v", got)
		}
	})
	t.Run("lean dispatcher calls resolve to builtins", func(t *testing.T) {
		a, executor, _ := gatedAgent(t,
			&pb.PolicyRule{Id: "lean-allow", Subject: "*", Action: "tool:exec", Resource: "list_files", Effect: "allow", Priority: 50},
		)
		reg := executor.registry.(*testCatalogue)
		if err := reg.Register(&types.ToolDef{
			Name: "list_files", Path: BuiltinScheme + "list_files", RiskTier: types.RiskReversible,
		}); err != nil {
			t.Fatal(err)
		}
		var executed int
		dispatcher := newTestDispatcher()
		if err := dispatcher.Register("list_files", func(_ context.Context, _ map[string]string) ([]byte, int, error) {
			executed++
			return []byte("result"), 0, nil
		}); err != nil {
			t.Fatal(err)
		}
		executor.SetBuiltins(dispatcher)

		provider := NewMockProvider(
			MockResponse{ToolCalls: []ToolCall{
				{ID: "call-1", Name: "tools", Arguments: `{"op":"list_files","args":{}}`},
			}},
			MockResponse{Content: "done"},
		)
		registry := NewProviderRegistry()
		registry.Register(ProviderEntry{Label: "small", Client: provider, LeanTools: true})
		_, _, recorder := attributor(t)
		a.cfg.Provider = provider
		a.cfg.Providers = registry
		a.cfg.PrimaryLabel = "small"
		a.cfg.Registry = reg
		a.cfg.Traces = recorder

		resp, err := a.RunToolCallLoop(t.Context(), ProcessMessageRequest{
			TurnID: "lean-turn", Message: "list files", Claims: &types.Claims{UserID: "lean-test"},
			Tools:  []Tool{{Name: "list_files", Builtin: true}},
			Budget: mkBudget(t, BudgetCaps{}),
		})
		if err != nil || resp.NeedsConfirmation {
			t.Fatalf("resp = %+v, err = %v", resp, err)
		}
		if executed != 1 || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ToolName != "list_files" ||
			resp.ToolCalls[0].ExecutionStatus != turn.ReceiptExecuted {
			t.Fatalf("executed = %d, receipts = %+v", executed, resp.ToolCalls)
		}
	})
}

func TestToolCatalogFlatAndCollisions(t *testing.T) {
	flat := []Tool{{Name: "inventory.find"}, {Name: "current_time", Builtin: true}}
	got, groups := foldToolCatalog(flat, nil, nil)
	if groups != nil || !slices.EqualFunc(got, flat, func(a, b Tool) bool { return a.Name == b.Name }) {
		t.Fatalf("flat catalogue changed: %+v", got)
	}
	admitted := []Tool{
		{Name: "current_time", Builtin: true},
		{Name: "inventory.find", CatalogServer: "inventory"},
		{Name: "tools.help", CatalogServer: "tools"},
		{Name: "tools.~help", CatalogServer: "tools"},
	}
	got, groups = foldToolCatalog(admitted, new([]string), func(name string) bool { return name == "inventory" })
	if len(got) != 3 || got[0].Name != "current_time" || got[1].Name != "inventory.find" || got[2].Name != "tools" {
		t.Fatalf("unexpected result after name collisions: %+v", got)
	}
	for alias, want := range map[string]string{"~help": "tools.help", "~~help": "tools.~help"} {
		call, reply := groups["tools"].resolve(ToolCall{Name: "tools", Arguments: fmt.Sprintf(`{"op":%q,"args":{}}`, alias)}, func(Tool) bool { return true })
		if call.Name != want || reply != (catalogReply{}) {
			t.Fatalf("%q: call = %+v, reply = %+v", alias, call, reply)
		}
	}
	// The same name can belong to a different group after admission changes.
	_, reply := (&Agent{}).resolveCatalogCall(ProcessMessageRequest{catalogs: groups}, ToolCall{
		Name: "tools", CatalogDispatcher: "builtin", Arguments: `{"op":"~help","args":{}}`,
	})
	if !strings.Contains(reply.Error, ErrToolNotFound.Error()) {
		t.Fatalf("a saved builtin call was accepted by the MCP dispatcher: %+v", reply)
	}
}

type catalogTaskBackend struct {
	TaskApprovalBackend
	pause *pb.PauseTaskApprovalRequest
}

func (b *catalogTaskBackend) PauseTaskApproval(_ context.Context, req *pb.PauseTaskApprovalRequest) (*pb.PauseTaskApprovalResponse, error) {
	b.pause = req
	return &pb.PauseTaskApprovalResponse{Record: &pb.TaskApprovalRecord{}}, nil
}

type catalogResolvedCase struct{ name, dispatcher, op, denied, deniedOp string }

// catalogResolvedRun carries one case's agent and observations between
// the pause, checkpoint and resume steps.
type catalogResolvedRun struct {
	a         *Agent
	req       ProcessMessageRequest
	paused    *ProcessMessageResponse
	isBuiltin bool
	executed  *int
	params    *map[string]string
	skill     *fakeSkillDispatcher
	provider  *MockProvider
	sink      *capturingSink
	recorder  *trace.Recorder
}

func TestToolCatalogResolvedPolicyApprovalAndTrace(t *testing.T) {
	for _, tt := range []catalogResolvedCase{
		{"inventory.apply", "inventory", "apply", "inventory.remove", "remove"},
		{"catalog_apply", "tools", "catalog_apply", "catalog_remove", "catalog_remove"},
	} {
		t.Run(tt.dispatcher, func(t *testing.T) {
			run := pauseCatalogResolvedCase(t, tt)
			saved := checkpointCatalogResolvedCase(t, tt, run)
			resumeCatalogResolvedCase(t, tt, run, saved)
		})
	}
}

// pauseCatalogResolvedCase runs a denied and a confirmation-gated
// dispatcher call and checks both were judged under the resolved name.
func pauseCatalogResolvedCase(t *testing.T, tt catalogResolvedCase) *catalogResolvedRun {
	t.Helper()
	a, executor, _ := gatedAgent(t,
		&pb.PolicyRule{Id: "catalog-deny", Subject: "*", Action: "tool:exec", Resource: tt.denied, Effect: "deny", Priority: 50},
		&pb.PolicyRule{Id: "catalog-confirm", Subject: "*", Action: "tool:exec", Resource: tt.name, Effect: "require_confirmation", Priority: 50},
		&pb.PolicyRule{Id: "catalog-alias", Subject: "*", Action: "tool:exec", Resource: tt.dispatcher, Effect: "allow", Priority: 50},
	)
	reg := executor.registry.(*testCatalogue)
	isBuiltin := tt.dispatcher == builtinCatalogName
	for _, name := range []string{tt.name, tt.denied} {
		d := &types.ToolDef{Name: name, RiskTier: types.RiskCommunicating, ParametersSchema: json.RawMessage(catalogTestSchema)}
		if isBuiltin {
			d.Path = BuiltinScheme + name
		} else {
			d.Path, d.CatalogServer = "mcp:"+name, tt.dispatcher
		}
		if err := reg.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	var executed int
	var params map[string]string
	dispatcher := newTestDispatcher()
	if err := dispatcher.Register(tt.name, func(_ context.Context, args map[string]string) ([]byte, int, error) {
		executed++
		params = args
		return []byte("result"), 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	executor.SetBuiltins(dispatcher)
	skill := &fakeSkillDispatcher{known: map[string]struct{}{tt.name: {}, tt.denied: {}}}
	if isBuiltin {
		a.cfg.BuiltinHotTools = new([]string)
	} else {
		a.cfg.Skills = skill
	}
	_, sink, recorder := attributor(t)
	a.cfg.Traces = recorder
	a.cfg.Registry = reg
	call := func(id, op string) ToolCall {
		return ToolCall{ID: id, Name: tt.dispatcher, Arguments: fmt.Sprintf(`{"op":%q,"args":{"id":"record","limit":7}}`, op)}
	}
	provider := NewMockProvider(
		MockResponse{ToolCalls: []ToolCall{call("deny", tt.deniedOp), call("ask", tt.op)}},
		MockResponse{Content: "done"},
	)
	a.cfg.Provider = provider
	req := ProcessMessageRequest{
		TurnID: "catalog-turn", Message: "apply update",
		Claims: &types.Claims{UserID: "catalog-test"}, Budget: mkBudget(t, BudgetCaps{}),
	}
	paused, err := a.RunToolCallLoop(t.Context(), req)
	if err != nil || paused == nil || !paused.NeedsConfirmation || paused.ConfirmationAction != "tool:exec" || paused.ConfirmationResource != tt.name {
		t.Fatalf("paused = %+v, err = %v", paused, err)
	}
	if executed+skill.calls != 0 || len(paused.ToolCalls) != 2 || paused.ToolCalls[0].ToolName != tt.denied ||
		paused.ToolCalls[0].Error != "You don't have permission to use this tool." || paused.ToolCalls[1].ToolName != tt.name {
		t.Fatalf("paused calls = %+v, executions = %d", paused.ToolCalls, executed+skill.calls)
	}

	return &catalogResolvedRun{a: a, req: req, paused: paused, isBuiltin: isBuiltin, executed: &executed, params: &params,
		skill: skill, provider: provider, sink: sink, recorder: recorder}
}

// checkpointCatalogResolvedCase pauses the task and round-trips the
// continuation, which must keep the model's envelope for replay.
func checkpointCatalogResolvedCase(t *testing.T, tt catalogResolvedCase, run *catalogResolvedRun) *TaskContinuation {
	t.Helper()
	req, paused := run.req, run.paused
	backend := &catalogTaskBackend{}
	if _, err := PauseTask(t.Context(), backend, &pb.TaskApprovalRecord{}, req, paused); err != nil {
		t.Fatal(err)
	}
	if backend.pause.Operation.ToolName != tt.name || backend.pause.Receipts[1].ToolName != tt.name ||
		backend.pause.Receipts[0].ToolName != tt.denied {
		t.Fatalf("approval operation or audit receipts used the envelope name: %+v", backend.pause)
	}
	raw, err := proto.Marshal(backend.pause.Continuation)
	if err != nil {
		t.Fatal(err)
	}
	wire := &pb.Continuation{}
	if err := proto.Unmarshal(raw, wire); err != nil {
		t.Fatal(err)
	}
	saved, err := DecodeContinuation(wire, BudgetCaps{})
	if err != nil {
		t.Fatal(err)
	}
	pending, _, found := pendingToolCall(saved.Messages)
	if !found || pending.CatalogDispatcher == "" || pending.Name != tt.dispatcher {
		t.Fatalf("lost the wire call in the checkpoint: %+v", pending)
	}
	return saved
}

// resumeCatalogResolvedCase approves the paused call and checks the
// execution, receipts and traces all name the resolved tool.
func resumeCatalogResolvedCase(t *testing.T, tt catalogResolvedCase, run *catalogResolvedRun, saved *TaskContinuation) {
	t.Helper()
	a, req, paused, isBuiltin, skill, provider, sink, recorder := run.a, run.req, run.paused, run.isBuiltin, run.skill, run.provider, run.sink, run.recorder
	req.Budget = saved.Request.Budget
	approved := WithTurnApproval(t.Context(), paused.ConfirmationAction, paused.ConfirmationResource)
	finished, err := a.ResumeFromConfirmation(approved, req, saved.Messages)
	if err != nil || finished == nil || finished.NeedsConfirmation || finished.Reply != "done" {
		t.Fatalf("finished = %+v, err = %v", finished, err)
	}
	if finished.UntrustedExposure == isBuiltin {
		t.Fatalf("unexpected output exposure for %q: %v", tt.name, finished.UntrustedExposure)
	}
	if len(finished.ToolCalls) != 1 || finished.ToolCalls[0].ToolName != tt.name ||
		finished.ToolCalls[0].ExecutionStatus != turn.ReceiptExecuted {
		t.Fatalf("wrong execution receipts: %+v", finished.ToolCalls)
	}
	if *run.executed+skill.calls != 1 || (isBuiltin && ((*run.params)["id"] != "record" || (*run.params)["limit"] != "7")) ||
		(!isBuiltin && (skill.lastReq.Name != tt.name || skill.lastReq.Params["limit"] != json.Number("7"))) {
		t.Fatalf("executions = %d, builtin params = %+v, skill request = %+v", *run.executed+skill.calls, *run.params, skill.lastReq)
	}
	calls := provider.Calls()
	last := calls[len(calls)-1].Messages
	if result := last[len(last)-1]; result.ToolCallID != "ask" || !strings.Contains(result.Content, "tool:"+tt.name+":output") {
		t.Fatalf("unexpected provider result: %+v", result)
	}
	if err := recorder.Close(); err != nil {
		t.Fatal(err)
	}
	var traceNames []string
	for _, span := range sink.spans() {
		if span.Kind == trace.KindToolCall {
			traceNames = append(traceNames, span.Name)
		}
	}
	if !slices.Equal(traceNames, []string{tt.denied, tt.name, tt.name}) {
		t.Fatalf("trace tool names = %v", traceNames)
	}
}

func TestToolCatalogResumeCannotRunACollidingTool(t *testing.T) {
	const name = "inventory.find"
	a, executor, _ := gatedAgent(t,
		&pb.PolicyRule{Id: "catalog-confirm", Subject: "*", Action: "tool:exec", Resource: name, Effect: "require_confirmation", Priority: 50},
		&pb.PolicyRule{Id: "catalog-alias", Subject: "*", Action: "tool:exec", Resource: "inventory", Effect: "allow", Priority: 50},
	)
	reg := executor.registry.(*testCatalogue)
	if err := reg.Register(&types.ToolDef{Name: name, Path: "mcp:" + name, CatalogServer: "inventory", RiskTier: types.RiskCommunicating}); err != nil {
		t.Fatal(err)
	}
	skill := &fakeSkillDispatcher{known: map[string]struct{}{name: {}}}
	a.cfg.Registry, a.cfg.Skills = reg, skill
	a.cfg.Provider = NewMockProvider(
		MockResponse{ToolCalls: []ToolCall{
			{ID: "first", Name: "inventory", Arguments: `{"op":"find","args":{}}`},
			{ID: "second", Name: "inventory", Arguments: `{"op":"find","args":{}}`},
		}},
		MockResponse{Content: "done"},
	)
	req := ProcessMessageRequest{
		TurnID: "catalog-turn", Message: "check inventory",
		Claims: &types.Claims{UserID: "catalog-test"}, Budget: mkBudget(t, BudgetCaps{}),
	}
	paused, err := a.RunToolCallLoop(t.Context(), req)
	if err != nil || paused == nil || !paused.NeedsConfirmation {
		t.Fatalf("paused = %+v, err = %v", paused, err)
	}
	// Another tool takes the model-facing name while the batch waits.
	skill.known["inventory"] = struct{}{}
	ctx := WithTurnApproval(t.Context(), paused.ConfirmationAction, paused.ConfirmationResource)
	finished, err := a.ResumeFromConfirmation(ctx, req, paused.Messages)
	if err != nil || finished == nil || finished.NeedsConfirmation || len(finished.ToolCalls) != 2 || skill.calls != 0 {
		t.Fatalf("finished = %+v, err = %v, calls = %d", finished, err, skill.calls)
	}
	for _, invocation := range finished.ToolCalls {
		if !strings.Contains(invocation.Error, ErrToolNotFound.Error()) {
			t.Fatalf("unexpected result for stale catalog call: %+v", invocation)
		}
	}
}

func TestToolCatalogLeanResumeKeepsTheFold(t *testing.T) {
	a, executor, _ := gatedAgent(t,
		&pb.PolicyRule{Id: "lean-confirm", Subject: "*", Action: "tool:exec", Resource: "list_files", Effect: "require_confirmation", Priority: 50},
	)
	reg := executor.registry.(*testCatalogue)
	if err := reg.Register(&types.ToolDef{Name: "list_files", Path: BuiltinScheme + "list_files", RiskTier: types.RiskReversible}); err != nil {
		t.Fatal(err)
	}
	var executed int
	dispatcher := newTestDispatcher()
	if err := dispatcher.Register("list_files", func(context.Context, map[string]string) ([]byte, int, error) {
		executed++
		return []byte("result"), 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	executor.SetBuiltins(dispatcher)
	provider := NewMockProvider(
		MockResponse{ToolCalls: []ToolCall{{ID: "call-1", Name: builtinCatalogName, Arguments: `{"op":"list_files","args":{}}`}}},
		MockResponse{Content: "done"},
	)
	providers := NewProviderRegistry()
	providers.Register(ProviderEntry{Label: "small", Client: provider, LeanTools: true})
	a.cfg.Provider, a.cfg.Providers, a.cfg.PrimaryLabel, a.cfg.Registry = provider, providers, "small", reg
	req := ProcessMessageRequest{
		TurnID: "lean-turn", Message: "list files", Claims: &types.Claims{UserID: "lean-test"},
		Tools: []Tool{{Name: "list_files", Builtin: true}}, Budget: mkBudget(t, BudgetCaps{}),
	}
	paused, err := a.RunToolCallLoop(t.Context(), req)
	if err != nil || paused == nil || !paused.NeedsConfirmation || executed != 0 {
		t.Fatalf("paused = %+v, err = %v, executed = %d", paused, err, executed)
	}
	// The resume starts on a flat provider, as a hinted turn does once its route is gone.
	providers.Register(ProviderEntry{Label: "small", Client: provider})
	ctx := WithTurnApproval(t.Context(), paused.ConfirmationAction, paused.ConfirmationResource)
	finished, err := a.ResumeFromConfirmation(ctx, req, paused.Messages)
	if err != nil || finished == nil || finished.NeedsConfirmation || executed != 1 {
		t.Fatalf("finished = %+v, err = %v, executed = %d", finished, err, executed)
	}
	if !slices.ContainsFunc(finished.ToolCalls, func(call ToolInvocation) bool {
		return call.ToolName == "list_files" && call.ExecutionStatus == turn.ReceiptExecuted
	}) {
		t.Fatalf("receipts = %+v", finished.ToolCalls)
	}
}

func TestToolCatalogPreservesExposureGate(t *testing.T) {
	const name = "inventory.update"
	a, executor, _ := gatedAgent(t, &pb.PolicyRule{
		Id: "catalog-allow", Subject: "*", Action: "tool:exec", Resource: name, Effect: "allow", Priority: 50,
	})
	reg := executor.registry.(*testCatalogue)
	if err := reg.Register(&types.ToolDef{Name: name, Path: "mcp:" + name, CatalogServer: "inventory", RiskTier: types.RiskCommunicating}); err != nil {
		t.Fatal(err)
	}
	skill := &fakeSkillDispatcher{known: map[string]struct{}{name: {}}}
	a.cfg.Registry, a.cfg.Skills = reg, skill
	a.cfg.Provider = NewMockProvider(MockResponse{ToolCalls: []ToolCall{
		{ID: "update", Name: "inventory", Arguments: `{"op":"update","args":{}}`},
	}})
	resp, err := a.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		TurnID: "catalog-turn", Message: "update inventory", UntrustedExposure: true,
		Claims: &types.Claims{UserID: "catalog-test"}, Budget: mkBudget(t, BudgetCaps{}),
	})
	if err != nil || resp == nil || !resp.NeedsConfirmation || resp.ConfirmationAction != turnExposureAction ||
		resp.ConfirmationResource != name || skill.calls != 0 {
		t.Fatalf("exposure gate: resp = %+v, err = %v, calls = %d", resp, err, skill.calls)
	}
}

func TestCheckCatalogSchemaMapsAndUnknownKeys(t *testing.T) {
	const typedMap = `{"type":"object","properties":{"labels":{"type":"object","additionalProperties":{"type":"string"}}}}`
	const closed = `{"type":"object","properties":{"id":{"type":"string"}},"additionalProperties":false}`
	const open = `{"type":"object","properties":{"id":{"type":"string"}}}`
	const patterned = `{"type":"object","patternProperties":{"^label_":{"type":"string"}},"additionalProperties":false}`
	const patternedTyped = `{"type":"object","patternProperties":{"^label_":{"type":"string"}},"additionalProperties":{"type":"number"}}`
	const declaredAndPatterned = `{"type":"object","properties":{"label_id":{"type":"string"}},"patternProperties":{"_id$":{"type":"integer"}}}`
	const nonSpace = `{"type":"object","patternProperties":{"^\\S+$":{"type":"string"}},"additionalProperties":{"type":"number"}}`
	for _, tt := range []struct {
		name, schema, args, want string
	}{
		{"typed map accepts its value type", typedMap, `{"labels":{"team":"red"}}`, ""},
		{"typed map refuses another type", typedMap, `{"labels":{"team":7}}`, "args.labels.team must have type string"},
		{"closed object refuses unknown keys", closed, `{"id":"a","extra":1}`, "args.extra is not allowed"},
		{"closed object accepts declared keys", closed, `{"id":"a"}`, ""},
		{"open object accepts unknown keys", open, `{"id":"a","extra":1}`, ""},
		{"declared field is still typed", open, `{"id":1}`, "args.id must have type string"},
		{"pattern key is not additional", patterned, `{"label_team":"red"}`, ""},
		{"pattern key is left to the tool", patterned, `{"label_team":7}`, ""},
		{"undeclared key is left to the tool when patterns exist", patterned, `{"other":"x"}`, ""},
		{"pattern key skips a typed fallback", patternedTyped, `{"label_team":"red"}`, ""},
		{"undeclared key skips a typed fallback when patterns exist", patternedTyped, `{"other":"x"}`, ""},
		{"unicode whitespace key is left to the tool", nonSpace, "{\"\u00a0\":7}", ""},
		{"ascii space key is left to the tool", nonSpace, `{" ":7}`, ""},
		{"ascii key is left to the tool", nonSpace, `{"a":7}`, ""},
		{"declared key is checked when patterns exist", declaredAndPatterned, `{"label_id":5}`, "args.label_id must have type string"},
		{"declared key is not checked against patterns", declaredAndPatterned, `{"label_id":"abc"}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args, ok := catalogArgs(json.RawMessage(tt.args))
			if !ok {
				t.Fatalf("bad fixture %s", tt.args)
			}
			if got := checkCatalogSchema(json.RawMessage(tt.schema), args, "args"); got != tt.want {
				t.Fatalf("checkCatalogSchema = %q, want %q", got, tt.want)
			}
		})
	}
}
