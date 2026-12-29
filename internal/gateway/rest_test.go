package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestRESTJSONConfirmationRequiresStreaming(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		configured    bool
		flushable     bool
		accept        string
		authenticated bool
	}{
		{name: "anonymous with registry", configured: true, flushable: true},
		{name: "authenticated with registry", configured: true, flushable: true, authenticated: true},
		{name: "without registry", flushable: true},
		{name: "SSE without flusher", configured: true, accept: "text/event-stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				registry := NewPromptRegistry()
				runner := &approvalConsoleRunner{resumed: make(chan turn.Request, 1)}
				cfg := RESTConfig{DefaultScope: "public", JWTValidator: webAuthValidator(t), QueueMode: QueueOff, TypingInterval: -1, InterimTimeout: -1, HardTimeout: time.Minute}
				if tc.configured {
					cfg.Prompts = registry
				}
				s := NewServer(cfg, runner)
				started := time.Now()
				// A second turn in the same session must be admitted after the first returns.
				for range 2 {
					w := httptest.NewRecorder()
					var writer http.ResponseWriter = w
					if !tc.flushable {
						writer = struct{ http.ResponseWriter }{w}
					}
					r := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"write","session_id":"chat"}`))
					r.RemoteAddr = "127.0.0.1:1234" // httptest defaults to a remote peer; anonymous confirmation must be loopback
					r.Header.Set("Accept", tc.accept)
					if tc.authenticated {
						r.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice", nil))
					}
					s.handleMessages(writer, r)
					if elapsed := time.Since(started); elapsed != 0 {
						t.Fatalf("confirmation advanced the clock by %v", elapsed)
					}
					if w.Code != http.StatusConflict || w.Header().Get("Content-Type") != "application/json" {
						t.Fatalf("response = %d %s: %s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
					}
					var out struct {
						Error                  string `json:"error"`
						Status                 string `json:"status"`
						StreamingRequired      bool   `json:"streaming_required"`
						AuthenticationRequired bool   `json:"authentication_required"`
						PromptID               string `json:"prompt_id"`
						TurnID                 string `json:"turn_id"`
						ConfirmationReason     string `json:"confirmation_reason"`
					}
					if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
						t.Fatal(err)
					}
					if out.Status != "needs_confirmation" || !out.StreamingRequired || out.PromptID != "" || out.ConfirmationReason != "write needs approval" {
						t.Fatalf("missing confirmation details: %+v", out)
					}
					wantError := "confirmation needed; interactive approval requires streaming (SSE); retry with Accept: text/event-stream"
					if !tc.authenticated {
						wantError = "confirmation needed; approval requires an authenticated caller; retry with a bearer token and Accept: text/event-stream"
					}
					if out.Error != wantError || out.AuthenticationRequired == tc.authenticated {
						t.Fatalf("incorrect retry guidance: %+v", out)
					}
					if tc.authenticated && bytes.Contains(w.Body.Bytes(), []byte(`"authentication_required"`)) {
						t.Fatal("authenticated response shape changed")
					}
					if out.TurnID == "" {
						t.Fatal("missing turn ID")
					}
				}
				if len(registry.prompts) != 0 || len(runner.resumed) != 0 {
					t.Fatal("JSON confirmation left a prompt or resumed the action")
				}
			})
		})
	}
}

func TestRESTSSEConfirmationResumes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		registry := NewPromptRegistry()
		runner := &approvalConsoleRunner{resumed: make(chan turn.Request, 1), floor: types.TrustLocal}
		s := NewServer(RESTConfig{Prompts: registry, JWTValidator: webAuthValidator(t), TypingInterval: -1, InterimTimeout: -1, HardTimeout: time.Minute}, runner)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"write"}`))
		r.Header.Set("Accept", "text/event-stream")
		r.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice", nil))
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.handleMessages(w, r)
		}()
		synctest.Wait()
		if !strings.Contains(w.Body.String(), "event: needs_confirmation") || strings.Contains(w.Body.String(), "event: final") {
			t.Fatalf("expected an interactive confirmation: %s", w.Body.String())
		}
		var event struct {
			PromptID string `json:"prompt_id"`
			Reason   string `json:"reason"`
		}
		_, data, _ := strings.Cut(w.Body.String(), "data: ")
		data, _, _ = strings.Cut(data, "\n")
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			t.Fatal(err)
		}
		if event.PromptID == "" || event.Reason != "write needs approval" {
			t.Fatalf("missing confirmation details: %+v", event)
		}
		resolve := httptest.NewRequest(http.MethodPost, "/v1/prompts/"+event.PromptID+"/resolve", strings.NewReader(`{"approve":true}`))
		resolve.Header.Set("Authorization", r.Header.Get("Authorization"))
		answer := httptest.NewRecorder()
		s.handlePrompt(answer, resolve)
		if answer.Code != http.StatusOK {
			t.Fatalf("owner could not answer: %d %s", answer.Code, answer.Body.String())
		}
		<-done
		select {
		case req := <-runner.resumed:
			if req.RoutingFloor != types.TrustLocal {
				t.Fatalf("approval lost routing floor: %v", req.RoutingFloor)
			}
		default:
			t.Fatal("SSE approval did not resume")
		}
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(w.Body.String(), `"reply":"done"`) || len(runner.resumed) != 0 {
			t.Fatalf("SSE approval did not resume: %d %s", w.Code, w.Body.String())
		}
	})
}

// startREST spins up a Server bound to a random port and runs it
// in a background goroutine. Returns the base URL and a cancel
// function for cleanup.
func startREST(t *testing.T, agent *compute.Agent) (string, func()) {
	t.Helper()
	srv := NewServer(RESTConfig{Addr: "127.0.0.1:0", DefaultScope: "public"}, compute.Adapt(agent))
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		_ = srv.Start(ctx)
	})
	// Wait briefly for Start to bind.
	deadline := time.Now().Add(time.Second)
	for srv.Addr() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if srv.Addr() == "" {
		cancel()
		wg.Wait()
		t.Fatal("server didn't bind within 1s")
	}
	url := "http://" + srv.Addr()
	cleanup := func() {
		cancel()
		wg.Wait()
	}
	t.Cleanup(cleanup)
	return url, cleanup
}

// mockAgent is an AgentConfig ready to construct a real compute.Agent
// backed by a MockProvider with scripted responses — used by tests
// that want the HTTP layer exercised through a real agent loop.
func mockAgent(t *testing.T, responses ...compute.MockResponse) *compute.Agent {
	t.Helper()
	provider := compute.NewMockProvider(responses...)
	agent, err := compute.NewAgent(compute.AgentConfig{
		Provider: provider,
	})
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

func TestRESTHealthzAlwaysOK(t *testing.T) {
	t.Parallel()
	url, _ := startREST(t, nil) // agent nil is fine for healthz

	resp, err := http.Get(url + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("healthz status: %d", resp.StatusCode)
	}
}

func TestRESTReadyzReflectsAgentConfigured(t *testing.T) {
	t.Parallel()
	// No agent → 503.
	url, _ := startREST(t, nil)
	resp, _ := http.Get(url + "/readyz")
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("without agent, readyz should be 503; got %d", resp.StatusCode)
	}

	// With agent → 200.
	agent := mockAgent(t, compute.MockResponse{Content: "hi"})
	url2, _ := startREST(t, agent)
	resp2, _ := http.Get(url2 + "/readyz")
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusOK {
		t.Errorf("with agent, readyz should be 200; got %d", resp2.StatusCode)
	}
}

func TestRESTMessagesNoAgent503(t *testing.T) {
	t.Parallel()
	url, _ := startREST(t, nil)
	body := strings.NewReader(`{"message":"hi"}`)
	resp, err := http.Post(url+"/v1/messages", "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("no agent → 503; got %d", resp.StatusCode)
	}
}

func TestRESTMessagesHappyPath(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "42 — a fine answer"})
	url, _ := startREST(t, agent)

	body := bytes.NewBufferString(`{"message":"what is the meaning of life?"}`)
	resp, err := http.Post(url+"/v1/messages", "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status: %d body=%s", resp.StatusCode, raw)
	}
	var out messageResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Reply, "42") {
		t.Errorf("reply: %q", out.Reply)
	}
	if out.NeedsConfirmation {
		t.Error("no confirmation expected")
	}
}

func TestRESTMessagesRequiresPOST(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "ok"})
	url, _ := startREST(t, agent)
	resp, err := http.Get(url + "/v1/messages")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET should be 405; got %d", resp.StatusCode)
	}
}

func TestRESTMessagesRejectsBadJSON(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "ok"})
	url, _ := startREST(t, agent)
	resp, err := http.Post(url+"/v1/messages", "application/json", strings.NewReader("not json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("want 400; got %d", resp.StatusCode)
	}
}

func TestRESTMessagesRejectsEmptyMessage(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "ok"})
	url, _ := startREST(t, agent)
	resp, err := http.Post(url+"/v1/messages", "application/json", strings.NewReader(`{"message":""}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("empty message should 400; got %d", resp.StatusCode)
	}
}

// --- JWT integration ---------------------------------------------------

const restTestSecret = "rest-jwt-test-secret-at-least-32-bytes"

// startRESTWithAuth spins up a Server with a pre-configured
// JWT validator + RequireAuth=true. Used by auth-specific tests.
func startRESTWithAuth(t *testing.T, agent *compute.Agent, requireAuth bool) (string, func()) {
	t.Helper()
	validator, err := auth.NewValidator(auth.Config{
		AllowHS256:  true,
		HS256Secret: restTestSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(RESTConfig{
		Addr:         "127.0.0.1:0",
		JWTValidator: validator,
		RequireAuth:  requireAuth,
		DefaultScope: "public",
	}, agent)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		_ = srv.Start(ctx)
	})
	deadline := time.Now().Add(time.Second)
	for srv.Addr() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if srv.Addr() == "" {
		cancel()
		wg.Wait()
		t.Fatal("server didn't bind")
	}
	cleanup := func() {
		cancel()
		wg.Wait()
	}
	t.Cleanup(cleanup)
	return "http://" + srv.Addr(), cleanup
}

// mintValidJWT produces an HS256 token with the test secret + the
// given scope + a future expiry. Drop-in for Authorization headers.
func mintValidJWT(t *testing.T, scope string) string {
	t.Helper()
	tok := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{
		"sub":   "test-user",
		"scope": scope,
		"exp":   time.Now().Add(time.Hour).Unix(),
	})
	s, err := tok.SignedString([]byte(restTestSecret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRESTRequireAuthRejectsUnauthenticated(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "hi"})
	url, _ := startRESTWithAuth(t, agent, true)

	resp, err := http.Post(url+"/v1/messages", "application/json", strings.NewReader(`{"message":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("RequireAuth + no token should 401; got %d", resp.StatusCode)
	}
}

func TestRESTRequireAuthAcceptsValidJWT(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "authenticated!"})
	url, _ := startRESTWithAuth(t, agent, true)

	req, _ := http.NewRequest(http.MethodPost, url+"/v1/messages",
		strings.NewReader(`{"message":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+mintValidJWT(t, "operator"))

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("valid JWT should allow; got %d body=%s", resp.StatusCode, raw)
	}
	var out messageResponse
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.Reply != "authenticated!" {
		t.Errorf("reply: %q", out.Reply)
	}
}

func TestRESTRequireAuthRejectsInvalidJWT(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "hi"})
	url, _ := startRESTWithAuth(t, agent, true)

	// Forge a token with the WRONG secret.
	tok := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{
		"sub": "attacker",
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	bad, _ := tok.SignedString([]byte("wrong-secret-obviously-not-right"))

	req, _ := http.NewRequest(http.MethodPost, url+"/v1/messages",
		strings.NewReader(`{"message":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bad)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("SECURITY: bad-secret token should 401; got %d", resp.StatusCode)
	}
}

// TestRESTOptionalAuthFallsBackToAnon — when RequireAuth=false and
// no/bad token is supplied, the request STILL succeeds with the
// default scope. Supports local dev + reverse-proxy-terminated
// deployments where the channel front is already trusted.
func TestRESTOptionalAuthFallsBackToAnon(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "anon ok"})
	url, _ := startRESTWithAuth(t, agent, false) // RequireAuth=false

	resp, err := http.Post(url+"/v1/messages", "application/json", strings.NewReader(`{"message":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("RequireAuth=false should allow anon; got %d", resp.StatusCode)
	}
}

// TestRESTRequireAuthNoValidatorIs401 — a deployment that sets
// RequireAuth=true but forgets to configure a JWT validator must
// fail-closed (every request 401), NOT fail-open.
func TestRESTRequireAuthNoValidatorIs401(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "ignored"})
	srv := NewServer(RESTConfig{
		Addr:         "127.0.0.1:0",
		RequireAuth:  true,
		JWTValidator: nil, // oops
	}, agent)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Start(ctx) }()
	for srv.Addr() == "" {
		time.Sleep(5 * time.Millisecond)
	}

	resp, err := http.Post("http://"+srv.Addr()+"/v1/messages", "application/json",
		strings.NewReader(`{"message":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("SECURITY: require_auth+nil_validator must reject; got %d", resp.StatusCode)
	}
}

func TestRESTAddrExposedAfterStart(t *testing.T) {
	t.Parallel()
	srv := NewServer(RESTConfig{Addr: "127.0.0.1:0"}, nil)
	if srv.Addr() != "" {
		t.Errorf("Addr before Start should be empty; got %q", srv.Addr())
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = srv.Start(ctx)
		close(done)
	}()
	// Wait for bind.
	deadline := time.Now().Add(time.Second)
	for srv.Addr() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if srv.Addr() == "" {
		cancel()
		<-done
		t.Fatal("server didn't bind within 1s")
	}
	if !strings.HasPrefix(srv.Addr(), "127.0.0.1:") {
		t.Errorf("Addr format: %q", srv.Addr())
	}
	cancel()
	<-done
}

// A turn with no id is a turn with no trace: spans key off the turn
// id, so an empty one made `trace list` come back empty on a node
// with tracing switched ON. Telegram has always minted one; this
// path passed through whatever the caller sent.
func TestRESTMintsATurnIDWhenTheCallerSendsNone(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "ok"})
	url, _ := startREST(t, agent)

	out := postMessage(t, url, messageRequest{Message: "hello"})
	if out.TurnID == "" {
		t.Fatal("no turn id was minted; this turn's spans are unreachable by `lobslaw trace`")
	}
}

// Two turns must not share an id, or their spans merge into one
// trace and the per-turn cost question has no answer.
func TestRESTMintedTurnIDsAreDistinct(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t,
		compute.MockResponse{Content: "one"},
		compute.MockResponse{Content: "two"})
	url, _ := startREST(t, agent)

	first := postMessage(t, url, messageRequest{Message: "hello"})
	second := postMessage(t, url, messageRequest{Message: "hello again"})
	if first.TurnID == second.TurnID {
		t.Errorf("both turns got id %q; their spans would merge", first.TurnID)
	}
}

// A caller that supplies its own id is correlating these turns with
// something on its side. Minting over it would break that.
func TestRESTKeepsACallerSuppliedTurnID(t *testing.T) {
	t.Parallel()
	agent := mockAgent(t, compute.MockResponse{Content: "ok"})
	url, _ := startREST(t, agent)

	out := postMessage(t, url, messageRequest{Message: "hello", TurnID: "caller-owned-1"})
	if out.TurnID != "caller-owned-1" {
		t.Errorf("turn id = %q, want the caller's own %q", out.TurnID, "caller-owned-1")
	}
}

func TestRESTAnonymousSSEConfirmationRequiresAuthentication(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		registry := NewPromptRegistry()
		runner := &approvalConsoleRunner{resumed: make(chan turn.Request, 1)}
		s := NewServer(RESTConfig{DefaultScope: "public", Prompts: registry, TypingInterval: -1, InterimTimeout: -1, HardTimeout: time.Minute}, runner)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"write"}`))
		r.RemoteAddr = "127.0.0.1:1234" // anonymous SSE confirmation requires a loopback peer
		r.Header.Set("Accept", "text/event-stream")
		started := time.Now()
		s.handleMessages(w, r)
		if elapsed := time.Since(started); elapsed != 0 {
			t.Errorf("confirmation advanced the clock by %v", elapsed)
		}
		events := readSSE(t, bufio.NewReader(w.Body))
		if w.Code != http.StatusOK || len(events) != 1 || events[0].Name != "final" {
			t.Fatalf("expected an immediate final event: %d %s", w.Code, w.Body.String())
		}
		out := events[0].Data
		wantReason := "write needs approval; approval requires an authenticated caller; retry with a bearer token and Accept: text/event-stream"
		if out["needs_confirmation"] != true || out["confirmation_reason"] != wantReason || out["prompt_id"] != nil || out["turn_id"] == "" {
			t.Errorf("missing authentication guidance: %+v", out)
		}
		if len(registry.prompts) != 0 || len(runner.resumed) != 0 {
			t.Fatal("anonymous confirmation registered a prompt or resumed the action")
		}
	})
}
