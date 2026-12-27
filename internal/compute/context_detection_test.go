package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestProbeContextWindow(t *testing.T) {
	t.Parallel()
	const (
		modelMatch = `{"data":[{"id":"other","meta":{"n_ctx":8192}},{"id":"model","meta":{"n_ctx":65536}}]}`
		single     = `{"data":[{"id":"model"}]}`
		multiple   = `{"data":[{"id":"model"},{"id":"other"}]}`
		props      = `{"default_generation_settings":{"n_ctx":65536}}`
		namedProps = `{"model_alias":"model","default_generation_settings":{"n_ctx":65536}}`
	)
	cases := []struct {
		name, models, props string
		want                int
	}{
		{"exact match", modelMatch, "", 65536},
		{"no match", `{"data":[{"id":"Model","meta":{"n_ctx":8192}}]}`, namedProps, 0},
		{"singleton props fallback", single, props, 65536},
		{"named props when models endpoint is absent", "", namedProps, 65536},
		{"unidentified props when models endpoint is absent", "", props, 0},
		{"multiple models and unidentified props", multiple, props, 0},
		{"conflicting props alias", single, strings.ReplaceAll(namedProps, `"model"`, `"other"`), 0},
		{"oversized body", modelMatch + strings.Repeat(" ", maxContextProbeBytes), "", 0},
		{"malformed body", modelMatch + "{}", "", 0},
		{"implausible window", strings.ReplaceAll(modelMatch, "65536", "10000001"), "", 0},
		{"nonpositive window", strings.ReplaceAll(modelMatch, "65536", "-1"), "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer test-key" {
					t.Error("metadata request did not use GET and the chat credential")
				}
				var body string
				switch r.URL.EscapedPath() {
				case "/proxy%2Fprefix/v1/models":
					body = tc.models
				case "/proxy%2Fprefix/props":
					body = tc.props
					if tc.name == "exact match" || tc.name == "no match" {
						t.Errorf("unexpected props probe for %s", tc.name)
					}
				default:
					t.Errorf("unexpected path %q", r.URL.EscapedPath())
				}
				if body == "" {
					http.NotFound(w, r)
					return
				}
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()
			driver, err := OpenAIChatFactory(ChatDriverConfig{
				Endpoint: server.URL + "/proxy%2Fprefix/v1/chat/completions", Model: "model", HTTPClient: server.Client(),
				Credential: &StaticCredential{Value: "test-key"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := driver.(*LLMClient).probeContextWindow(t.Context()); got != tc.want {
				t.Fatalf("window = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestProbeContextWindowTimeout(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Stall mid-body to exercise the deadline through the body read.
		_, _ = io.WriteString(w, `{"data":[`)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	client := contextProbeTestClient(t, server, server.URL, slog.Default())
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if got := client.probeContextWindow(ctx); got != 0 || ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("window = %d, context error = %v", got, ctx.Err())
	}
}

func TestProbeContextWindowRejectsRedirect(t *testing.T) {
	t.Parallel()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("metadata probe followed a cross-origin redirect")
		_, _ = io.WriteString(w, `{"data":[{"id":"model","meta":{"n_ctx":65536}}]}`)
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, strings.Replace(target.URL, "127.0.0.1", "localhost", 1)+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	client := contextProbeTestClient(t, source, source.URL+"/v1", slog.Default())
	if got := client.probeContextWindow(t.Context()); got != 0 {
		t.Fatalf("redirect gave window %d", got)
	}
	if client.httpClient.CheckRedirect != nil {
		t.Fatal("probe changed chat redirect policy")
	}
}

func TestContextDetectionExplicitOrDisabled(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected probe of %q", r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()
	client := contextProbeTestClient(t, server, server.URL, slog.Default())
	reg := NewProviderRegistry()
	reg.Register(ProviderEntry{Label: "explicit", Client: client, ContextTokens: 8192, AutoContextTokens: true})
	reg.Register(ProviderEntry{Label: "disabled", Client: client})
	reg.Register(ProviderEntry{Label: "mock", Client: NewMockProvider(), AutoContextTokens: true})
	reg.StartContextDetection(t.Context(), DefaultResponseReserveTokens)
	agent := &Agent{cfg: AgentConfig{ContextBudget: DefaultContextBudget()}}
	for _, entry := range reg.List() {
		req, _, err := agent.fitAttempt(t.Context(), ChatRequest{}, entry)
		want := 0
		if entry.Label == "explicit" {
			want = DefaultResponseReserveTokens
		}
		if err != nil || entry.contextDetection != nil || req.MaxTokens != want {
			t.Fatalf("%s: max tokens = %d, detector attached = %t, err = %v", entry.Label, req.MaxTokens, entry.contextDetection != nil, err)
		}
	}
}

func TestContextDetectionRetriesAndWarnsOnce(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		switch attempts.Add(1) {
		case 1:
			_, _ = io.WriteString(w, `{"data":[{"id":"model","meta":{"n_ctx":4096}}]}`)
		case 2:
			http.Error(w, "test-key", http.StatusServiceUnavailable)
		default:
			_, _ = io.WriteString(w, `{"data":[{"id":"model","meta":{"n_ctx":65536}}]}`)
		}
	}))
	defer server.Close()
	var logs bytes.Buffer
	client := contextProbeTestClient(t, server, server.URL, slog.New(slog.NewTextHandler(&logs, nil)))
	detection := &contextWindowDetection{client: client}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	// A long recheck interval ends the run on the deadline, not on more probes.
	detection.run(ctx, "local-llama", DefaultResponseReserveTokens, 10*time.Millisecond, time.Hour)
	if got := detection.tokens.Load(); got != 65536 || attempts.Load() != 3 {
		t.Fatalf("window = %d after %d attempts", got, attempts.Load())
	}
	log := logs.String()
	if strings.Count(log, "level=WARN") != 1 || !strings.Contains(log, "local-llama") ||
		!strings.Contains(log, "set context_tokens") || !strings.Contains(log, "does not exceed") || strings.Contains(log, "test-key") {
		t.Fatalf("unexpected warning: %q", log)
	}
}

func TestContextDetectionWindowGrowsAndShrinks(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		n := calls.Add(1)
		tokens := 12288
		switch {
		case n <= 2:
			tokens = 8192
		case n <= 4:
			tokens = 16384
		}
		_, _ = io.WriteString(w, fmt.Sprintf(`{"data":[{"id":"model","meta":{"n_ctx":%d}}]}`, tokens))
	}))
	defer server.Close()
	var logs bytes.Buffer
	client := contextProbeTestClient(t, server, server.URL, slog.New(slog.NewTextHandler(&logs, nil)))
	detection := &contextWindowDetection{client: client}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		detection.run(ctx, "local-llama", 4096, 5*time.Millisecond, 5*time.Millisecond)
		close(done)
	}()
	defer cancel()
	if !waitForProbeTokens(t, detection, 12288) {
		t.Fatalf("window = %d, want it to follow the server through 8192, 16384 and back down", detection.tokens.Load())
	}
	cancel()
	waitForRunDone(t, done)
	log := logs.String()
	if got := strings.Count(log, "context window changed"); got != 2 {
		t.Fatalf("want one info log per change, got %d in %q", got, log)
	}
	if !strings.Contains(log, "from=8192 to=16384") || !strings.Contains(log, "from=16384 to=12288") {
		t.Fatalf("logs missing the grow and shrink changes: %q", log)
	}
	if strings.Contains(log, "level=WARN") {
		t.Fatalf("unexpected warning: %q", log)
	}
}

func TestContextDetectionRecheckFailureKeepsLastValue(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if calls.Add(1) > 1 {
			http.Error(w, "metadata unavailable", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"model","meta":{"n_ctx":65536}}]}`)
	}))
	defer server.Close()
	var logs bytes.Buffer
	client := contextProbeTestClient(t, server, server.URL, slog.New(slog.NewTextHandler(&logs, nil)))
	detection := &contextWindowDetection{client: client}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		detection.run(ctx, "local-llama", 4096, 5*time.Millisecond, 5*time.Millisecond)
		close(done)
	}()
	defer cancel()
	if !waitForProbeTokens(t, detection, 65536) {
		t.Fatalf("window = %d, want 65536 from the first probe", detection.tokens.Load())
	}
	if !waitForProbeCount(t, &calls, 4) {
		t.Fatal("rechecks did not run against the failing server")
	}
	if got := detection.tokens.Load(); got != 65536 {
		t.Fatalf("window = %d after failing rechecks, want 65536 kept", got)
	}
	cancel()
	waitForRunDone(t, done)
	log := logs.String()
	if strings.Contains(log, "level=WARN") || strings.Contains(log, "context window changed") {
		t.Fatalf("failed rechecks must stay silent above debug: %q", log)
	}
}

func TestContextDetectionWindowDropsToReserveAndRecovers(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		tokens := 65536
		if n := calls.Add(1); n > 1 && n <= 3 {
			tokens = 1024
		}
		_, _ = io.WriteString(w, fmt.Sprintf(`{"data":[{"id":"model","meta":{"n_ctx":%d}}]}`, tokens))
	}))
	defer server.Close()
	var logs bytes.Buffer
	client := contextProbeTestClient(t, server, server.URL, slog.New(slog.NewTextHandler(&logs, nil)))
	detection := &contextWindowDetection{client: client}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		detection.run(ctx, "local-llama", 4096, 5*time.Millisecond, 5*time.Millisecond)
		close(done)
	}()
	defer cancel()
	if !waitForProbeTokens(t, detection, 65536) {
		t.Fatalf("window = %d, want 65536 from the first probe", detection.tokens.Load())
	}
	if !waitForProbeCount(t, &calls, 5) {
		t.Fatal("rechecks did not run")
	}
	if got := detection.tokens.Load(); got != 65536 {
		t.Fatalf("window = %d after recovery, want 65536 stored again", got)
	}
	cancel()
	waitForRunDone(t, done)
	log := logs.String()
	if got := strings.Count(log, "context fitting inactive"); got != 1 {
		t.Fatalf("want one warning for the low window, got %d in %q", got, log)
	}
	if !strings.Contains(log, "does not exceed") || !strings.Contains(log, "from=0 to=65536") {
		t.Fatalf("logs missing the low-window warning or the recovery change: %q", log)
	}
}

func TestContextDetectionLostWindowRetriesAtTheFasterRate(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		tokens := 32768
		switch calls.Add(1) {
		case 1:
			tokens = 65536
		case 2:
			tokens = 1024
		}
		_, _ = io.WriteString(w, fmt.Sprintf(`{"data":[{"id":"model","meta":{"n_ctx":%d}}]}`, tokens))
	}))
	defer server.Close()
	client := contextProbeTestClient(t, server, server.URL, slog.New(slog.DiscardHandler))
	detection := &contextWindowDetection{client: client}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	const recheck = 2 * time.Second
	go func() {
		detection.run(ctx, "local-llama", 4096, 5*time.Millisecond, recheck)
		close(done)
	}()
	defer cancel()
	if !waitForProbeCount(t, &calls, 2) {
		t.Fatal("the first recheck did not run")
	}
	lostAt := time.Now()
	if !waitForProbeTokens(t, detection, 32768) {
		t.Fatalf("window = %d, want the recovered 32768", detection.tokens.Load())
	}
	if waited := time.Since(lostAt); waited >= recheck/2 {
		t.Fatalf("recovery took %v; a lost window should be retried at the retry interval, not the recheck one", waited)
	}
	cancel()
	waitForRunDone(t, done)
}

func TestPinnedContextWindowIgnoresLaterRechecks(t *testing.T) {
	t.Parallel()
	detection := &contextWindowDetection{client: &LLMClient{model: "model"}}
	detection.tokens.Store(16384)
	entry := ProviderEntry{Label: "local", contextDetection: detection}
	pinned := entry.pinContextWindow("model")
	detection.tokens.Store(8192)
	if got := pinned.ContextWindow("model"); got != 16384 {
		t.Fatalf("pinned window = %d after a recheck, want the 16384 read when the attempt began", got)
	}
	if got := entry.ContextWindow("model"); got != 8192 {
		t.Fatalf("unpinned window = %d, want the rechecked 8192", got)
	}
	if got := entry.pinContextWindow("other").ContextWindow("other"); got != 0 {
		t.Fatalf("window for another model = %d, want 0", got)
	}
	explicit := ProviderEntry{ContextTokens: 4096, contextDetection: detection}.pinContextWindow("model")
	if explicit.ContextWindow("model") != 4096 {
		t.Fatal("an explicit context_tokens must win over detection")
	}
}

func TestForcedFollowUpUsesAWindowShrunkBetweenRounds(t *testing.T) {
	t.Parallel()
	// The forced final reply must be fitted to the window published after the first round, as a fresh turn would be.
	lastCall := func(first, later int32) int {
		detection := &contextWindowDetection{client: &LLMClient{model: "model"}}
		detection.tokens.Store(first)
		provider := NewMockProviderFunc(func(req ChatRequest, call int) (MockResponse, error) {
			if call == 0 {
				detection.tokens.Store(later)
				return MockResponse{ToolCalls: []ToolCall{{ID: "call", Name: "missing_tool", Arguments: `{}`}}}, nil
			}
			return MockResponse{Content: "summary"}, nil
		})
		reg := NewProviderRegistry()
		reg.Register(ProviderEntry{Label: "local", Model: "model", contextDetection: detection, Client: provider, TrustTier: types.TrustPrivate})
		a := &Agent{cfg: AgentConfig{Providers: reg, PrimaryLabel: "local", ContextBudget: ContextBudgetFromConfig(config.ContextConfig{}),
			MaxToolLoops: 1, Logger: slog.New(slog.DiscardHandler),
			Soul: func() *types.SoulConfig { return &types.SoulConfig{MinTrustTier: types.TrustPrivate} }}}
		var history []Message
		for i := range 150 {
			history = append(history, Message{Role: "assistant", Seq: uint64(i + 1), Content: fmt.Sprintf("%03d%397s", i, "")})
		}
		if _, err := a.RunToolCallLoop(t.Context(), ProcessMessageRequest{
			Message: "hello", SystemPrompt: strings.Repeat("system ", 700), ConversationSummary: "prior summary",
			ConversationHistory: history, Budget: mkBudget(t, BudgetCaps{}), ConnectorProvenance: turn.ProvenanceClean,
		}); err != nil {
			t.Fatal(err)
		}
		calls := provider.Calls()
		if len(calls) != 2 {
			return -len(calls)
		}
		return len(calls[1].Messages)
	}
	large, small, shrunk := lastCall(16384, 16384), lastCall(8192, 8192), lastCall(16384, 8192)
	if large == small {
		t.Fatalf("fixture does not separate the windows: %d messages at both", large)
	}
	if shrunk != small {
		t.Fatalf("forced reply after a shrink sent %d messages, want the %d a steady 8192 window sends (16384 sends %d)", shrunk, small, large)
	}
}

func TestDispatchProviderUsesOneWindowReading(t *testing.T) {
	t.Parallel()
	detection := &contextWindowDetection{client: &LLMClient{model: "model"}}
	detection.tokens.Store(16384)
	provider := NewMockProviderFunc(func(ChatRequest, int) (MockResponse, error) {
		// A recheck publishing a smaller window mid-attempt must not reach this attempt's later stages.
		detection.tokens.Store(8192)
		return MockResponse{Content: "ok"}, nil
	})
	a := &Agent{cfg: AgentConfig{ContextBudget: DefaultContextBudget(), Logger: slog.New(slog.DiscardHandler)}}
	attempt := 0
	result, err := a.dispatchProvider(t.Context(), ChatRequest{Model: "model", Messages: []Message{{Role: "user", Content: "hi"}}},
		ProviderEntry{Label: "local", contextDetection: detection, Client: provider}, &attempt)
	if err != nil {
		t.Fatal(err)
	}
	if got := result.entry.ContextWindow("model"); got != 16384 || result.fit.window != 16384 {
		t.Fatalf("attempt window = %d (fit %d), want the 16384 read when it began", got, result.fit.window)
	}
}

func TestContextDetectionCancellationStopsLoop(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"model","meta":{"n_ctx":65536}}]}`)
	}))
	defer server.Close()
	client := contextProbeTestClient(t, server, server.URL, slog.New(slog.NewTextHandler(io.Discard, nil)))
	detection := &contextWindowDetection{client: client}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		detection.run(ctx, "local-llama", 4096, 5*time.Millisecond, time.Hour)
		close(done)
	}()
	defer cancel()
	if !waitForProbeTokens(t, detection, 65536) {
		t.Fatalf("window = %d, want 65536 before cancelling", detection.tokens.Load())
	}
	cancel()
	waitForRunDone(t, done)
}

// waitForProbeTokens polls until the detected window reaches want or the deadline passes.
func waitForProbeTokens(t *testing.T, detection *contextWindowDetection, want int32) bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if detection.tokens.Load() == want {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}

// waitForProbeCount polls until the metadata server has served want probes.
func waitForProbeCount(t *testing.T, calls *atomic.Int32, want int32) bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if calls.Load() >= want {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}

// waitForRunDone fails the test if the run goroutine has not returned after cancellation.
func waitForRunDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("run did not return after the context was cancelled")
	}
}

func TestContextDetectionConcurrentDispatchAndFitting(t *testing.T) {
	t.Parallel()
	var probes atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if probes.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, `{"data":[{"id":"model","meta":{"n_ctx":65536}}]}`)
		case "/v1/chat/completions":
			var req openAIRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			msg := req.Messages[0]
			if msg.Role == "tool" && (req.MaxTokens != DefaultResponseReserveTokens ||
				!strings.Contains(msg.Content, "were withheld") || len(msg.Content) >= 65_536*estimatedBytesPerToken) {
				t.Error("HTTP request was not fitted to the detected window")
			}
			if msg.Role == "user" && req.MaxTokens != 0 {
				t.Error("applied a reply cap before detection completed")
			}
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	drivers := NewDriverSet()
	drivers.RegisterChat(DriverOpenAI, OpenAIChatFactory)
	client, err := drivers.Chat("", ChatDriverConfig{
		Endpoint: server.URL + "/v1", Model: "model", HTTPClient: server.Client(), MaxConcurrent: 4, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	reg := NewProviderRegistry()
	reg.Register(ProviderEntry{Label: "local", Model: "model", Client: client, AutoContextTokens: true})
	agent := &Agent{cfg: AgentConfig{Providers: reg, PrimaryLabel: "local", ContextBudget: DefaultContextBudget(), Logger: logger}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reg.StartContextDetection(ctx, DefaultResponseReserveTokens)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("probe did not start")
	}
	var turns sync.WaitGroup
	for range 16 {
		turns.Go(func() {
			turnCtx, stop := context.WithTimeout(ctx, time.Second)
			defer stop()
			if _, err := agent.dispatchWithBackup(turnCtx, ChatRequest{Messages: []Message{{Role: "user", Content: "hello"}}}); err != nil {
				t.Errorf("dispatch during probe: %v", err)
			}
		})
	}
	turns.Wait()
	close(release)
	entry, _ := reg.Get("local")
	for entry.contextDetection.tokens.Load() == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	req := ChatRequest{Messages: []Message{{Role: "tool", Content: strings.Repeat("a", 70_000*estimatedBytesPerToken)}}}
	result, err := agent.dispatchWithBackup(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.sent[0].Content, "were withheld") || probes.Load() != 1 {
		t.Fatalf("expected fitted request and one probe, got %d probes", probes.Load())
	}
	req.Model = "other"
	if fitted, _, err := agent.fitAttempt(ctx, req, entry); err != nil || fitted.MaxTokens != 0 || fitted.Messages[0].Content != req.Messages[0].Content {
		t.Fatal("fitted an override for a different model")
	}
}

func contextProbeTestClient(t *testing.T, server *httptest.Server, endpoint string, logger *slog.Logger) *LLMClient {
	t.Helper()
	client, err := NewLLMClient(LLMClientConfig{
		Endpoint: endpoint, Model: "model", APIKey: "test-key", HTTPClient: server.Client(), Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}
