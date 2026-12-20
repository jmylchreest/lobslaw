package compute

import (
	"encoding/json"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestSkillDispatchPreservesJSONArgumentTypes(t *testing.T) {
	t.Parallel()
	for _, resumed := range []bool{false, true} {
		name := "fresh"
		if resumed {
			name = "prepared"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const arguments = `{"repo":"jmylchreest/lobslaw","number":654,"head":"7131fe4c2c694705615d7bfef5c392bddb05608f","enabled":true,"items":[1,"2",false],"options":{"limit":3},"absent":null,"numeric_string":"654","large":9007199254740993,"__authority":"ignored"}`
			dispatcher := &fakeSkillDispatcher{known: map[string]struct{}{"warden.pr_ready": {}}}
			agent, err := NewAgent(AgentConfig{Provider: NewMockProvider(), Skills: dispatcher})
			if err != nil {
				t.Fatal(err)
			}
			req := ProcessMessageRequest{Claims: &types.Claims{UserID: "alice"}, TurnID: "turn", Budget: mkBudget(t, BudgetCaps{})}
			call := ToolCall{ID: "call", Name: "warden.pr_ready", Arguments: arguments}
			var prepared *PreparedToolCall
			if resumed {
				params, err := parseToolArgs(arguments)
				if err != nil {
					t.Fatal(err)
				}
				delete(params, "__authority")
				prepared = &PreparedToolCall{CallID: call.ID, ToolName: call.Name, TurnID: req.TurnID, OriginalArguments: arguments, Params: params, DispatchKind: "skill"}
			}
			inv, pending, err := agent.runToolCallWithPrepared(t.Context(), req, call, prepared)
			if err != nil || pending != nil || inv.Error != "" || dispatcher.calls != 1 {
				t.Fatalf("dispatch: invocation=%+v pending=%v calls=%d err=%v", inv, pending, dispatcher.calls, err)
			}
			raw, err := json.Marshal(dispatcher.lastReq.Params)
			if err != nil {
				t.Fatal(err)
			}
			var values map[string]json.RawMessage
			if err := json.Unmarshal(raw, &values); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{
				"repo": `"jmylchreest/lobslaw"`, "number": `654`, "head": `"7131fe4c2c694705615d7bfef5c392bddb05608f"`,
				"enabled": `true`, "items": `[1,"2",false]`, "options": `{"limit":3}`, "absent": `null`,
				"numeric_string": `"654"`, "large": `9007199254740993`,
			} {
				if got := string(values[key]); got != want {
					t.Errorf("%s on the wire = %s, want %s", key, got, want)
				}
			}
			if _, ok := values["__authority"]; ok {
				t.Error("synthetic argument reached the dispatcher")
			}
			var readiness struct {
				Number int `json:"number"`
			}
			if err := json.Unmarshal(raw, &readiness); err != nil || readiness.Number != 654 {
				t.Errorf("Warden integer decode: number=%d err=%v", readiness.Number, err)
			}
		})
	}
}

func TestSkillToolArgsKeepsEffectiveParameters(t *testing.T) {
	t.Parallel()
	got, err := skillToolArgs(`{"repo":"original/repo","number":654,"removed":true}`, map[string]string{
		"repo": "replacement/repo", "number": "654", "added": "true", "__authority": "ignored",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["repo"] != "replacement/repo" || got["added"] != "true" {
		t.Fatalf("effective edits were lost: %#v", got)
	}
	if got["number"] != json.Number("654") {
		t.Fatalf("unchanged integer lost its type: %#v", got["number"])
	}
	if _, ok := got["removed"]; ok {
		t.Fatal("removed parameter was restored")
	}
	if _, ok := got["__authority"]; ok {
		t.Fatal("synthetic parameter reached the dispatcher")
	}
}
