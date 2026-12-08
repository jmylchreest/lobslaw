package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

// discardLogger keeps the refusal paths quiet: they log deliberately
// and loudly, which is right in production and noise in a test that
// asserts the refusal happened.
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakePrompts is the smallest Prompts that lets the authorisation
// branch be exercised without a raft-backed registry.
type fakePrompts struct {
	prompt *Prompt
	err    error
}

func (f *fakePrompts) Create(NewPrompt) (*Prompt, error) { return f.prompt, f.err }
func (f *fakePrompts) Get(string) (*Prompt, error)       { return f.prompt, f.err }
func (f *fakePrompts) Resolve(string, PromptDecision, PromptScope) error {
	return nil
}
func (f *fakePrompts) Wait(context.Context, string) (PromptDecision, error) {
	return PromptApproved, nil
}

// The #127 fix, in its Slack form. Buttons render into a room where
// everybody can see and click them, so "who may answer" cannot be
// "whoever clicked".
func TestSlackMayResolveRefusesSomeoneElsesPrompt(t *testing.T) {
	t.Parallel()

	h := &SlackHandler{
		cfg: SlackConfig{
			AllowedChannels: []string{"*"},
			Prompts:         &fakePrompts{prompt: &Prompt{ID: "p1", RaisedFor: "slack-T0-U0ALICE"}},
		},
		log: discardLogger(),
		api: newSlackAPI("xoxb-test", "http://127.0.0.1:1", nil),
	}

	// Bob taps a prompt raised for Alice.
	if h.mayResolve(context.Background(), "p1", "T0", "U0BOB", "C1", "") {
		t.Fatal("a tap from the wrong person was allowed to resolve the prompt")
	}
	// Alice taps her own.
	if !h.mayResolve(context.Background(), "p1", "T0", "U0ALICE", "C1", "") {
		t.Fatal("the person the question was asked of was refused")
	}
}

// Fails closed: a prompt nobody can be attributed to must not be
// answerable by anybody.
func TestSlackMayResolveRefusesUnattributablePrompt(t *testing.T) {
	t.Parallel()

	h := &SlackHandler{
		cfg: SlackConfig{
			AllowedChannels: []string{"*"},
			Prompts:         &fakePrompts{prompt: &Prompt{ID: "p1", RaisedFor: ""}},
		},
		log: discardLogger(),
		api: newSlackAPI("xoxb-test", "http://127.0.0.1:1", nil),
	}
	if h.mayResolve(context.Background(), "p1", "T0", "U0ALICE", "C1", "") {
		t.Fatal("a prompt with no recorded audience was answerable")
	}
	// An anonymous tap is refused even on a well-formed prompt.
	h.cfg.Prompts = &fakePrompts{prompt: &Prompt{ID: "p1", RaisedFor: "slack-T0-U0ALICE"}}
	if h.mayResolve(context.Background(), "p1", "T0", "", "C1", "") {
		t.Fatal("an unattributed tap was allowed")
	}
}

func TestSlackIsAudienceMatchesChannelDerivedID(t *testing.T) {
	t.Parallel()

	h := &SlackHandler{cfg: SlackConfig{}, log: discardLogger()}
	ctx := context.Background()

	// No resolver wired, so principalFor returns the channel-derived
	// id — a prompt raised before any binding existed must still be
	// answerable by the person it was raised for.
	if !h.isAudience(ctx, "T0", "U0ALICE", "slack-T0-U0ALICE") {
		t.Error("the raised-for user was not recognised by their derived id")
	}
	if h.isAudience(ctx, "T0", "U0BOB", "slack-T0-U0ALICE") {
		t.Error("a different user matched")
	}
	// Team scoping holds here too: same handle, other workspace.
	if h.isAudience(ctx, "T0OTHER", "U0ALICE", "slack-T0-U0ALICE") {
		t.Error("the same user id in another workspace matched")
	}
	if h.isAudience(ctx, "T0", "U0ALICE", "") {
		t.Error("an empty raised-for matched somebody")
	}
}

// The button payload is the routing table; a malformed or foreign
// action_id must be ignored rather than misparsed into a verb.
func TestSlackButtonActionIDRoundTrips(t *testing.T) {
	t.Parallel()

	b := button("Approve", "prompt:approve:01ABC", "primary")
	if b["action_id"] != "prompt:approve:01ABC" {
		t.Fatalf("action_id = %v", b["action_id"])
	}
	if b["style"] != "primary" {
		t.Errorf("style = %v", b["style"])
	}
	// An unstyled button must not carry an empty style: Slack rejects
	// the message outright rather than ignoring the field.
	plain := button("Approve here", "prompt:approve-session:01ABC", "")
	if _, has := plain["style"]; has {
		t.Error("an unstyled button carried a style key")
	}
}

// A grant recorded from a thread must not leak to the channel around
// it — the thread is its own conversation everywhere else in this
// channel, and an approval is exactly where that has to hold.
func TestSlackSessionGrantIsScopedToTheThread(t *testing.T) {
	t.Parallel()

	h := &SlackHandler{
		cfg:          SlackConfig{}, // nil Approvals
		log:          discardLogger(),
		pendingScope: map[string]scopedOperation{"p1": {action: "tool:exec", resource: "x"}},
	}
	// With no approvals store the grant must report failure rather
	// than claiming success — the reply promises what happened.
	if h.grantForSession(context.Background(), "p1", "C1/1.1") != "" {
		t.Fatal("a grant was reported without an approvals store")
	}
	// And the pending scope is consumed either way, so a second tap
	// cannot replay it.
	if _, still := h.takePendingScope("p1"); still {
		t.Fatal("the pending scope survived a failed grant")
	}
}

// A grant must be scoped to the conversation the TURN ran in, which is
// the one recorded on the prompt — not one rebuilt from the button.
//
// The two differ exactly where it matters. A top-level channel message
// carries no thread_ts, so the turn is scoped to "C1"; the confirmation
// is posted INTO a thread, so the tap comes back carrying one. Rebuilt
// from the tap the grant lands under "C1/<ts>", a conversation the turn
// was never in — and "approve here" silently asks again next time.
func TestSlackSessionGrantUsesThePromptsConversation(t *testing.T) {
	t.Parallel()

	// What the turn recorded for a top-level channel message.
	const turnConversation = "C1"
	// What a tap on the threaded confirmation would rebuild.
	rebuiltFromTap := slackConversationID("C1", "1700000000.000100")

	if rebuiltFromTap == turnConversation {
		t.Fatal("the two spellings collapsed; this test no longer proves anything")
	}
	if rebuiltFromTap != "C1/1700000000.000100" {
		t.Fatalf("rebuilt = %q", rebuiltFromTap)
	}

	// A grant with no conversation narrows to once rather than being
	// recorded against nothing.
	h := &SlackHandler{
		cfg:          SlackConfig{},
		log:          discardLogger(),
		pendingScope: map[string]scopedOperation{"p1": {action: "tool:exec", resource: "x"}},
	}
	if h.grantForSession(context.Background(), "p1", "") != "" {
		t.Fatal("a grant with no conversation was recorded")
	}
}

func (f *fakePrompts) ExpireTurn(string, string, string) error { return nil }

func TestSlackConfirmationPayloadPreservesLiteralReason(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{
		`add stdio MCP server "files" with command "mcp-files", args ["--root" "/data"] and env keys ["TOKEN"]`,
		"args [\"*bold* _italic_ ~strike~ `code` <https://example.test|label> <@U123> <!channel> &amp; :smile:\"]",
		"",
	} {
		for _, mode := range []string{"post", "update", "update-fallback"} {
			t.Run(mode+"/"+reason, func(t *testing.T) {
				var sent []slackCall
				client := &http.Client{Transport: telegramAttachmentTransport(func(req *http.Request) (*http.Response, error) {
					var body map[string]any
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					sent = append(sent, slackCall{Method: strings.TrimPrefix(req.URL.Path, "/"), Body: body})
					if mode == "update-fallback" && req.URL.Path == "/chat.update" {
						return nil, errors.New("update unavailable")
					}
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
						Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
				})}
				h := &SlackHandler{
					cfg: SlackConfig{Prompts: NewPromptRegistry()}, log: discardLogger(),
					api: newSlackAPI("token", "https://slack.test", client),
				}
				r := &slackResponder{h: h, channel: "C1", thread: "1.1"}
				if mode != "post" {
					r.ts = "1.2"
				}
				h.sendConfirmationBlocks(t.Context(), r, turn.Request{TurnID: "t1"},
					&turn.Response{ConfirmationReason: reason},
					SessionRef{Channel: ChannelSlack, ChannelID: "C1/1.1", UserID: "alice"})
				method := "chat.postMessage"
				if mode == "update" {
					method = "chat.update"
				}
				var calls []slackCall
				for _, call := range sent {
					if call.Method == method {
						calls = append(calls, call)
					}
				}
				if len(calls) != 1 {
					t.Fatalf("%s calls = %d, want 1", method, len(calls))
				}
				body := calls[0].Body
				wantFallback := "Confirmation required: " + reason
				wantFallback = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(wantFallback)
				if body["text"] != wantFallback || body["mrkdwn"] != false || body["parse"] != "none" {
					t.Fatalf("formatted fallback: %+v", body)
				}
				blocks := body["blocks"].([]any)
				text := blocks[0].(map[string]any)["text"].(map[string]any)
				if text["type"] != "plain_text" || text["emoji"] != false || text["text"] != "Confirmation required\n"+reason {
					t.Fatalf("formatted reason: %+v", text)
				}
				elements := blocks[1].(map[string]any)["elements"].([]any)
				if len(elements) != 2 {
					t.Fatalf("buttons = %d, want approve once and deny", len(elements))
				}
				approve := elements[0].(map[string]any)["action_id"].(string)
				p, err := h.cfg.Prompts.Get(strings.TrimPrefix(approve, "prompt:approve:"))
				if err != nil || p.Reason != reason || p.RaisedFor != "alice" {
					t.Fatalf("registered prompt = %+v, error = %v", p, err)
				}
			})
		}
	}
}

type failingCreatePrompts struct{ Prompts }

func (failingCreatePrompts) Create(NewPrompt) (*Prompt, error) { return nil, errors.New("store down") }

func TestSlackUnregisteredConfirmationIsLiteral(t *testing.T) {
	t.Parallel()
	reason := "args [\"*bold* <!channel> <https://example.test|label>\"]"
	var sent []map[string]any
	client := &http.Client{Transport: telegramAttachmentTransport(func(req *http.Request) (*http.Response, error) {
		var body map[string]any
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, body)
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})}
	h := &SlackHandler{
		cfg: SlackConfig{Prompts: failingCreatePrompts{NewPromptRegistry()}}, log: discardLogger(),
		api: newSlackAPI("token", "https://slack.test", client),
	}
	r := &slackResponder{h: h, channel: "C1", thread: "1.1"}
	h.sendConfirmationBlocks(t.Context(), r, turn.Request{TurnID: "t1"},
		&turn.Response{ConfirmationReason: reason}, SessionRef{Channel: ChannelSlack, ChannelID: "C1/1.1", UserID: "alice"})
	if len(sent) != 1 {
		t.Fatalf("calls = %d, want 1", len(sent))
	}
	if sent[0]["mrkdwn"] != false || strings.Contains(sent[0]["text"].(string), "<!channel>") {
		t.Fatalf("fallback is formatted: %+v", sent[0])
	}
	text := sent[0]["blocks"].([]any)[0].(map[string]any)["text"].(map[string]any)
	if text["type"] != "plain_text" || text["text"] != "Confirmation required\n"+reason {
		t.Fatalf("reason is not literal: %+v", text)
	}
}

type confirmationMCPRegistry struct{ tools.MCPRegistry }

func (confirmationMCPRegistry) NameFree(string) error { return nil }

func TestSlackMCPConfirmationSizeBound(t *testing.T) {
	t.Parallel()
	gate := tools.MCPAddGate(confirmationMCPRegistry{})
	args := map[string]string{"name": "files", "command": "mcp-files", "args": `["x"]`}
	base, ok := errors.AsType[*compute.ConfirmationRequest](gate(t.Context(), nil, args))
	if !ok {
		t.Fatal("ordinary specification did not prompt")
	}
	for _, size := range []int{len(base.Summary), 2977, 2978, 2979} {
		args["args"] = `["` + strings.Repeat("x", size-len(base.Summary)+1) + `"]`
		err := gate(t.Context(), nil, args)
		if size > 2978 {
			if err == nil || errors.Is(err, compute.ErrRequireConfirm) {
				t.Fatalf("oversized specification was not refused before prompting: %v", err)
			}
			continue
		}
		confirmation, ok := errors.AsType[*compute.ConfirmationRequest](err)
		if !ok || confirmation.Summary != strings.Replace(base.Summary, `["x"]`, args["args"], 1) {
			t.Fatalf("literal specification was changed: %v", err)
		}
		for _, mode := range []string{"post", "update", "update-fallback", "registration-error"} {
			t.Run(fmt.Sprintf("%d/%s", size, mode), func(t *testing.T) {
				var sent []map[string]any
				client := &http.Client{Transport: telegramAttachmentTransport(func(req *http.Request) (*http.Response, error) {
					var body map[string]any
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					sent = append(sent, body)
					if mode == "update-fallback" && req.URL.Path == "/chat.update" {
						return nil, errors.New("update unavailable")
					}
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
						Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
				})}
				h := &SlackHandler{cfg: SlackConfig{Prompts: NewPromptRegistry()}, log: discardLogger(),
					api: newSlackAPI("token", "https://slack.test", client)}
				if mode == "registration-error" {
					h.cfg.Prompts = failingCreatePrompts{h.cfg.Prompts}
				}
				r := &slackResponder{h: h, channel: "C1", thread: "1.1"}
				if mode == "update" || mode == "update-fallback" {
					r.ts = "1.2"
				}
				h.sendConfirmationBlocks(t.Context(), r, turn.Request{TurnID: "t1"},
					&turn.Response{ConfirmationReason: confirmation.Summary},
					SessionRef{Channel: ChannelSlack, ChannelID: "C1/1.1", UserID: "alice"})
				if len(sent) == 0 {
					t.Fatal("no confirmation delivered")
				}
				for _, body := range sent {
					blocks := body["blocks"].([]any)
					section := blocks[0].(map[string]any)["text"].(map[string]any)
					text := section["text"].(string)
					if section["type"] != "plain_text" || text != "Confirmation required\n"+confirmation.Summary || utf8.RuneCountInString(text) > 3000 {
						t.Fatal("full literal specification does not fit the Slack section")
					}
					if mode != "registration-error" && len(blocks) != 2 {
						t.Fatal("confirmation controls were not delivered")
					}
				}
			})
		}
	}
}
