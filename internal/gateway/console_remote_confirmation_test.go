package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

// splitConfirmationGateway is a web-only gateway forwarding to a compute
// backend whose runner always stops at a confirmation.
func splitConfirmationGateway(t *testing.T) (front *Server, registry *PromptRegistry, runner *approvalConsoleRunner) {
	t.Helper()
	runner = &approvalConsoleRunner{resumed: make(chan turn.Request, 1)}
	registry = NewPromptRegistry()
	backend := startWebREST(t, runner, func(c *RESTConfig) {
		c.Prompts = registry
		c.RequireAuth = false
	})
	client := testConsoleClient(t, backend)
	front = startWebREST(t, nil, func(c *RESTConfig) {
		c.RemoteConsole = client
		c.RequireAuth = false
	})
	return front, registry, runner
}

// A JSON caller on a split gateway gets the same 409 as on a local runner,
// at once, and the backend never raises a prompt nobody can answer.
func TestSplitGatewayJSONConfirmationMatchesLocal(t *testing.T) {
	t.Parallel()
	for _, authenticated := range []bool{false, true} {
		front, registry, runner := splitConfirmationGateway(t)
		header := http.Header{}
		if authenticated {
			header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice@idp", nil))
		}
		started := time.Now()
		resp := doJSON(t, http.MethodPost, webBaseURL(front)+"/v1/messages", `{"message":"write","session_id":"chat"}`, header)
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(started); elapsed > 5*time.Second {
			t.Fatalf("authenticated=%v: the JSON turn waited %v on a prompt", authenticated, elapsed)
		}
		if resp.StatusCode != http.StatusConflict || resp.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("authenticated=%v: response = %d %s: %s", authenticated, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
		var out struct {
			Error                  string `json:"error"`
			Status                 string `json:"status"`
			StreamingRequired      bool   `json:"streaming_required"`
			AuthenticationRequired bool   `json:"authentication_required"`
			ConfirmationReason     string `json:"confirmation_reason"`
			TurnID                 string `json:"turn_id"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		if out.Status != "needs_confirmation" || !out.StreamingRequired || out.ConfirmationReason != "write needs approval" || out.TurnID == "" {
			t.Fatalf("authenticated=%v: missing confirmation details: %s", authenticated, body)
		}
		wantError := "confirmation needed; interactive approval requires streaming (SSE); retry with Accept: text/event-stream"
		if !authenticated {
			wantError = "confirmation needed; " + anonymousApprovalGuidance
		}
		if out.Error != wantError || out.AuthenticationRequired == authenticated {
			t.Fatalf("authenticated=%v: incorrect retry guidance: %s", authenticated, body)
		}
		registry.mu.Lock()
		raised := len(registry.prompts)
		registry.mu.Unlock()
		if raised != 0 || len(runner.resumed) != 0 {
			t.Fatalf("authenticated=%v: JSON confirmation raised a prompt or resumed the action", authenticated)
		}
	}
}

// An authenticated SSE caller on a split gateway still gets an interactive
// prompt it can resolve.
func TestSplitGatewaySSEConfirmationStillPrompts(t *testing.T) {
	t.Parallel()
	front, _, _ := splitConfirmationGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webBaseURL(front)+"/v1/messages", strings.NewReader(`{"message":"write"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice@idp", nil))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	lines := bufio.NewScanner(resp.Body)
	for lines.Scan() {
		if lines.Text() == "event: needs_confirmation" {
			return
		}
		if lines.Text() == "event: final" {
			t.Fatal("SSE turn finished without an interactive prompt")
		}
	}
	t.Fatalf("SSE stream ended without a prompt: %v", lines.Err())
}
