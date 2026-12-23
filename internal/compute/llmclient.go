package compute

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/logging"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/internal/watch"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// DefaultLLMTimeout is the deadline the client applies to each
// Chat() round-trip when the caller's context has no deadline.
// Generous — LLM calls with long outputs can legitimately
// take 60+ seconds at the provider side.
const DefaultLLMTimeout = 120 * time.Second

// Sentinel errors for the OpenAI-compatible client. Callers wrap
// with fmt.Errorf where more context is useful; tests / the agent
// loop assert via errors.Is for retry / budget decisions.
var (
	// ErrLLMHTTPStatus fires on any non-2xx response. The original
	// status code + body excerpt are wrapped in the returned error's
	// message so logs carry enough for triage.
	ErrLLMHTTPStatus = errors.New("llm: non-2xx HTTP status")

	// ErrLLMRateLimit fires specifically on HTTP 429. Separate from
	// the generic status error so the agent loop can implement
	// exponential backoff (Phase 5.4) without string-parsing.
	ErrLLMRateLimit = errors.New("llm: rate limited (HTTP 429)")

	// ErrLLMUnauthorized fires on 401 / 403. Callers surface this to
	// the operator as a config error (bad API key, wrong endpoint) —
	// retrying won't help.
	ErrLLMUnauthorized = errors.New("llm: auth failed (HTTP 401/403)")

	// ErrLLMMalformed fires when the provider returned JSON that
	// doesn't conform to the OpenAI chat-completions schema we
	// expect. Means an API drift or a broken relay — not retriable.
	ErrLLMMalformed = errors.New("llm: malformed provider response")
)

// LLMClient is the real OpenAI-compatible HTTP client. Stateless
// per call; safe to share across goroutines. Implements LLMProvider.
type LLMClient struct {
	reasoningEffort    string
	chatTemplateKwargs *openAIChatTemplateKwargs
	endpoint           string // resolved full URL to /chat/completions
	apiKey             string // sent as "Authorization: Bearer ..."
	model              string // default model when ChatRequest.Model is empty
	serverTools        []ServerTool
	httpClient         *http.Client
	timeout            time.Duration
	log                *slog.Logger
}

// LLMClientConfig tunes client construction. Zero-value is usable
// for the common case (provider defaults, 120s timeout).
type LLMClientConfig struct {
	// ReasoningEffort is an optional OpenAI-compatible endpoint setting.
	ReasoningEffort string
	// EnableThinking is optional template control for compatible local servers.
	EnableThinking *bool

	// Endpoint is the provider base URL (e.g.
	// "https://openrouter.ai/api/v1") or the full chat-completions
	// URL (e.g. ".../v1/chat/completions"). Both are accepted — the
	// client appends /chat/completions when absent. Required.
	Endpoint string

	// APIKey is the Bearer token for the Authorization header.
	// Resolved by caller (config.ResolveSecret) before constructing
	// the client — this field holds the plaintext. Empty is valid
	// for local providers (Ollama) that don't authenticate.
	APIKey string

	// Model is the default model name when ChatRequest.Model is empty.
	// Typically comes from ProviderConfig.Model.
	Model string

	// Timeout overrides DefaultLLMTimeout for calls without a context
	// deadline. Zero → default. Explicit caller deadlines take precedence.
	Timeout time.Duration

	// HTTPClient lets callers inject a pre-configured client (for
	// proxies, keep-alive tuning, test doubles). Zero → a new client
	// using context deadlines. An injected client's own Timeout is retained.
	HTTPClient *http.Client

	// ServerTools is the static set of provider-side tools
	// (OpenRouter's openrouter:web_search etc.) to merge into every
	// request. Provider-static — configured once per provider, not
	// per turn.
	ServerTools []ServerTool

	// Logger is used for structured DEBUG-level traces of each
	// round-trip. Nil → slog.Default().
	Logger *slog.Logger
}

// NewLLMClient constructs a client from explicit config. Fails
// fast if Endpoint is missing — empty endpoint with no fallback is
// a configuration bug, not a runtime recoverable.
//
// Endpoint tolerates both the bare base URL (e.g.
// "https://openrouter.ai/api/v1") and the full chat-completions URL
// (e.g. "https://openrouter.ai/api/v1/chat/completions"). Most
// OpenAI-compat provider docs quote the base URL; auto-appending
// /chat/completions matches operator expectation.
// Paths appended to a provider's base endpoint by whichever
// consumer needs them.
const (
	ChatCompletionsPath = "/chat/completions"
	TranscriptionsPath  = "/audio/transcriptions"
)

// NormaliseEndpoint accepts either a base URL or a complete one.
//
// [[compute.providers]] endpoints are BASE urls — that is the form
// every vendor's documentation quotes, and LLMClient has always
// appended the path. The modality builtins inherit that same field
// and used it verbatim, so read_image against a provider entry POSTed
// to the bare base and got "HTTP 404: " with an empty body. The agent
// then reported it as a missing FILE, because a 404 is what a missing
// file looks like — sending the operator to check a path that was
// correct all along.
//
// Idempotent, so an operator who wrote the full URL is not
// second-guessed. One implementation, because a second one would
// eventually disagree about a trailing slash and the symptom would be
// this same empty 404.
func NormaliseEndpoint(endpoint, path string) string {
	e := strings.TrimRight(endpoint, "/")
	if strings.HasSuffix(e, path) {
		return e
	}
	return e + path
}

func NewLLMClient(cfg LLMClientConfig) (*LLMClient, error) {
	if cfg.Endpoint == "" {
		return nil, errors.New("LLMClient: endpoint is required")
	}
	endpoint := NormaliseEndpoint(cfg.Endpoint, ChatCompletionsPath)
	hc := cfg.HTTPClient
	if hc == nil {
		// All LLM provider HTTP traffic routes through the egress
		// proxy under role "llm" (broad — every provider host the
		// operator declared in [[compute.providers]]). Per-provider
		// roles "llm/<label>" are also generated by the ACL builder
		// for callers that want to lock down a specific client; not
		// used today, available for future fine-grained restriction.
		base := egress.For("llm").HTTPClient()
		wrapped := *base
		wrapped.Timeout = 0
		hc = &wrapped
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	var kwargs *openAIChatTemplateKwargs
	if cfg.EnableThinking != nil {
		kwargs = &openAIChatTemplateKwargs{EnableThinking: *cfg.EnableThinking}
	}
	return &LLMClient{
		reasoningEffort:    cfg.ReasoningEffort,
		chatTemplateKwargs: kwargs,
		endpoint:           endpoint,
		apiKey:             cfg.APIKey,
		model:              cfg.Model,
		serverTools:        cfg.ServerTools,
		httpClient:         hc,
		timeout:            orDefault(cfg.Timeout, DefaultLLMTimeout),
		log:                logger,
	}, nil
}

// NewLLMClientFromProvider constructs a client from a ResolveStep's
// resolved ProviderConfig. The caller is expected to have already
// resolved APIKeyRef into an actual key (via config.ResolveSecret
// at node startup).
func NewLLMClientFromProvider(p config.ProviderConfig, apiKey string) (*LLMClient, error) {
	return NewLLMClient(LLMClientConfig{
		ReasoningEffort: p.ReasoningEffort,
		EnableThinking:  p.EnableThinking,
		Endpoint:        p.Endpoint,
		APIKey:          apiKey,
		Model:           p.Model,
	})
}

// Chat satisfies LLMProvider. Marshals the request as OpenAI-shape
// JSON, POSTs to the endpoint, unmarshals the response, surfaces
// errors via the ErrLLM* sentinels where callers may want to branch.
func (c *LLMClient) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	callerCtx := ctx
	ctx, cancel := WithDefaultLLMTimeout(ctx, c.timeout)
	defer cancel()

	model := req.Model
	if model == "" {
		model = c.model
	}
	c.log.Debug("llm: request",
		"endpoint", c.endpoint,
		"model", model,
		"messages", len(req.Messages),
		"tools", len(req.Tools),
		"temperature", req.Temperature,
		"max_tokens", req.MaxTokens,
		"tool_choice", req.ToolChoice)
	for _, t := range req.Tools {
		c.log.Debug("llm: tool sent",
			"name", t.Name,
			"desc_len", len(t.Description),
			"params_len", len(t.Parameters),
			"params", string(t.Parameters))
	}
	// DEBUG logs a 512-byte excerpt of every message, including tool results.
	// Credential redaction is defense in depth; excerpts may still contain
	// private conversation or file content.
	for i, m := range req.Messages {
		c.log.Debug("llm: request.message",
			"endpoint", c.endpoint,
			"index", i,
			"role", m.Role,
			"content", truncateBody([]byte(m.Content)))
	}

	// Provider-static server tools layer onto whatever the caller
	// supplied. Dedup would be caller's problem if they pass the
	// same server tool twice; we just concat.
	if watch.Probing(ctx) || serverToolsDisabled(ctx) {
		req.ServerTools = nil
	} else {
		req.ServerTools = append(slices.Clone(req.ServerTools), c.serverTools...)
		req.ServerTools = slices.DeleteFunc(req.ServerTools, func(t ServerTool) bool { return !taskToolAllowed(ctx, t.Type) })
	}

	wire := toOpenAIRequest(req, c.model)
	wire.ReasoningEffort = c.reasoningEffort
	wire.ChatTemplateKwargs = c.chatTemplateKwargs
	body, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("llm: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("llm: build http request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	start := time.Now()
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, classifyLLMTransportError(callerCtx, fmt.Errorf("llm: http do: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()

	bodyReader := io.LimitReader(resp.Body, MaxProviderJSONBytes+1)
	if resp.StatusCode >= http.StatusBadRequest {
		bodyReader = io.LimitReader(resp.Body, maxDiagnosticBodyBytes+1)
	}
	rawBody, readErr := io.ReadAll(bodyReader)
	if readErr != nil {
		return nil, classifyLLMTransportError(callerCtx, fmt.Errorf("llm: read response body: %w", readErr))
	}

	if resp.StatusCode < http.StatusBadRequest && int64(len(rawBody)) > MaxProviderJSONBytes {
		return nil, Permanent(fmt.Errorf("llm: provider response body exceeds %d byte limit", MaxProviderJSONBytes))
	}
	if resp.StatusCode >= http.StatusBadRequest {
		excerpt := truncateBody(rawBody)
		// WARN, not DEBUG — operators need to see provider
		// failures without enabling verbose logs. Body is
		// truncated so a long error page doesn't flood stderr.
		c.log.Warn("llm: response error",
			"status", resp.StatusCode,
			"endpoint", c.endpoint,
			"model", model,
			"duration", time.Since(start),
			"body", excerpt)
		return nil, classifyHTTPError(resp.StatusCode, rawBody, excerpt)
	}

	var openResp openAIResponse
	if err := json.Unmarshal(rawBody, &openResp); err != nil {
		return nil, fmt.Errorf("%w: %v (body: %s)", ErrLLMMalformed, err, truncateBody(rawBody))
	}
	if len(openResp.Choices) == 0 {
		return nil, fmt.Errorf("%w: response had no choices", ErrLLMMalformed)
	}

	result := fromOpenAIResponse(&openResp)
	c.log.Debug("llm: response",
		"status", resp.StatusCode,
		"duration", time.Since(start),
		"content_len", len(result.Content),
		"tool_calls", len(result.ToolCalls),
		"prompt_tokens", openResp.Usage.PromptTokens,
		"cached_tokens", openResp.Usage.cachedTokens(),
		"completion_tokens", openResp.Usage.CompletionTokens,
		"total_tokens", openResp.Usage.TotalTokens,
		"finish_reason", finishReasonOrEmpty(&openResp))
	return result, nil
}

func classifyLLMTransportError(caller context.Context, err error) error {
	// The provider's own deadline may fail over; an ended turn must never do so.
	if caller.Err() != nil {
		return Permanent(fmt.Errorf("%w: %w", caller.Err(), err))
	}
	if errors.Is(err, context.Canceled) {
		return Permanent(err)
	}
	if _, ok := errors.AsType[*DriverError](err); ok {
		return err
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return Transient(err)
	}
	if _, ok := errors.AsType[tls.RecordHeaderError](err); ok {
		return Transient(err)
	}
	if _, ok := errors.AsType[tls.AlertError](err); ok {
		return Transient(err)
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return Transient(err)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return Transient(err)
	}
	// Unrecognised errors keep the legacy text scan rather than losing failover.
	return err
}

// finishReasonOrEmpty pulls the first choice's finish_reason for
// DEBUG logging. Safe on nil/empty.
func finishReasonOrEmpty(r *openAIResponse) string {
	if r == nil || len(r.Choices) == 0 {
		return ""
	}
	return r.Choices[0].FinishReason
}

// classifyHTTPError turns a non-2xx response into the right sentinel
// wrapped with enough context (status + body excerpt) for triage.
func classifyHTTPError(status int, body []byte, excerpt string) error {
	if (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) && contextLengthCode(body) {
		return Permanent(errProviderContextLength)
	}
	var err error
	switch status {
	case http.StatusTooManyRequests:
		err = fmt.Errorf("%w: %s", ErrLLMRateLimit, excerpt)
	case http.StatusUnauthorized, http.StatusForbidden:
		err = fmt.Errorf("%w (HTTP %d): %s", ErrLLMUnauthorized, status, excerpt)
	default:
		err = fmt.Errorf("%w (HTTP %d): %s", ErrLLMHTTPStatus, status, excerpt)
	}

	// Attach the failover class. The sentinels above say what went
	// wrong; the class says what to do about it, and they are not the
	// same question — a 429 is transient when it is a rate limit and
	// quota-exhausted when a plan is spent, and both arrive here
	// wearing the same status code.
	//
	// Without this an unclassified error defaults to permanent, which
	// would silently disable failover for exactly the outages it
	// exists to cover.
	return &DriverError{Class: ClassifyHTTPStatus(status, string(body)), Err: err}
}

func contextLengthCode(body []byte) bool {
	var payload struct {
		Error struct {
			Code string
			Type string
		}
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	return payload.Error.Code == "context_length_exceeded" || payload.Error.Type == "context_length_exceeded"
}

const maxDiagnosticBodyBytes = 64 << 10

// truncateBody caps a body excerpt at 512 bytes so error messages
// don't carry a full malformed page payload into logs / telemetry.
func truncateBody(body []byte) string {
	if len(body) > maxDiagnosticBodyBytes {
		return "[body omitted: diagnostic size limit exceeded]"
	}
	body = []byte(logging.SanitizeText(string(body)))
	const max = DiagnosticExcerptMaxBytes
	if len(body) <= max {
		return string(body)
	}
	return string(body[:max]) + "…[truncated]"
}

// ---------------------------------------------------------------
// OpenAI chat-completions wire shapes. Defined here (not in
// llm.go) to keep the Provider-agnostic interface distinct from
// this specific HTTP protocol. A future Anthropic-native client
// would share llm.go's types but define its own wire shapes.
// ---------------------------------------------------------------

type openAIChatTemplateKwargs struct {
	EnableThinking bool `json:"enable_thinking"`
}

type openAIRequest struct {
	ReasoningEffort    string                    `json:"reasoning_effort,omitempty"`
	ChatTemplateKwargs *openAIChatTemplateKwargs `json:"chat_template_kwargs,omitempty"`
	Model              string                    `json:"model"`
	Messages           []openAIMessage           `json:"messages"`
	MaxTokens          int                       `json:"max_tokens,omitempty"`
	Temperature        float32                   `json:"temperature,omitempty"`
	// Tools is typed as []any so function-calling tools (openAITool)
	// and provider server tools (OpenRouter's
	// openrouter:web_search — flat {type, parameters}) can coexist
	// in a single wire array.
	Tools      []any `json:"tools,omitempty"`
	ToolChoice any   `json:"tool_choice,omitempty"` // string ("auto"/"none"/"required") or object
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type openAITool struct {
	Type     string         `json:"type"` // always "function" for now
	Function openAIToolFunc `json:"function"`
}

type openAIToolFunc struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"` // "function"
	Function openAIToolCallFunc `json:"function"`
}

type openAIToolCallFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIResponse struct {
	Choices []openAIChoice `json:"choices"`
	Usage   openAIUsage    `json:"usage"`
}

type openAIChoice struct {
	Message      openAIResponseMessage `json:"message"`
	FinishReason string                `json:"finish_reason"`
}

type openAIResponseMessage struct {
	Role      string           `json:"role"`
	Content   string           `json:"content"`
	ToolCalls []openAIToolCall `json:"tool_calls"`
}

type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	// CachedTokens is the top-level shape some older proxies use.
	// Modern OpenAI + MiniMax nest it under prompt_tokens_details
	// instead (see below). Keep both so either survives.
	CachedTokens int `json:"cached_tokens,omitempty"`
	// PromptTokensDetails is the OpenAI / MiniMax structured shape.
	// MiniMax docs: "usage.prompt_tokens_details.cached_tokens".
	// Prefer this over CachedTokens when non-zero.
	PromptTokensDetails *openAITokenDetails `json:"prompt_tokens_details,omitempty"`
}

type openAITokenDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

// cachedTokens returns the cached-prefix count from either the
// top-level field or the nested details block.
func (u openAIUsage) cachedTokens() int {
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		return u.PromptTokensDetails.CachedTokens
	}
	return u.CachedTokens
}

// toOpenAIRequest translates the provider-agnostic ChatRequest to
// the wire shape. Model defaults to the client's configured model
// when req.Model is empty.
func toOpenAIRequest(req ChatRequest, defaultModel string) openAIRequest {
	model := req.Model
	if model == "" {
		model = defaultModel
	}
	out := openAIRequest{
		Model:       model,
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
	}
	out.Messages = make([]openAIMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		role := m.Role
		if role == turn.RoleCheckpoint || role == turn.RoleContinuation {
			role = "user"
		}
		msg := openAIMessage{
			Role:       role,
			Content:    m.Content,
			ToolCallID: m.ToolCallID,
		}
		for _, tc := range m.ToolCalls {
			msg.ToolCalls = append(msg.ToolCalls, openAIToolCall{
				ID:   tc.ID,
				Type: "function",
				Function: openAIToolCallFunc{
					Name:      tc.Name,
					Arguments: tc.Arguments,
				},
			})
		}
		out.Messages = append(out.Messages, msg)
	}
	for _, t := range req.Tools {
		out.Tools = append(out.Tools, openAITool{
			Type: "function",
			// Deliberately field-by-field rather than the
			// openAIToolFunc(t) conversion staticcheck suggests: this
			// is the domain->wire boundary, and the conversion only
			// happens to compile because the layouts coincide today.
			// Spelling the mapping out means a new field on Tool has
			// to be opted in to the OpenAI payload rather than
			// silently appearing on the wire.
			Function: openAIToolFunc{ //nolint:staticcheck // S1016: explicit mapping at the wire boundary
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.Parameters,
			},
		})
	}
	// Server tools use a different flat shape ({type, parameters})
	// and live alongside function tools in the same array. Emitted
	// as a map so json.Marshal produces the top-level keys without
	// a wrapper.
	for _, st := range req.ServerTools {
		entry := map[string]any{"type": st.Type}
		if len(st.Parameters) > 0 {
			entry["parameters"] = st.Parameters
		}
		out.Tools = append(out.Tools, entry)
	}
	if req.ToolChoice != "" {
		out.ToolChoice = req.ToolChoice
	}
	return out
}

// fromOpenAIResponse translates the wire shape back to the
// provider-agnostic ChatResponse. Takes the first choice (we don't
// request n > 1); subsequent choices are ignored.
func fromOpenAIResponse(r *openAIResponse) *ChatResponse {
	first := r.Choices[0]
	out := &ChatResponse{
		Content:      first.Message.Content,
		FinishReason: first.FinishReason,
		Usage: Usage{
			PromptTokens:     r.Usage.PromptTokens,
			CompletionTokens: r.Usage.CompletionTokens,
			TotalTokens:      r.Usage.TotalTokens,
			CachedTokens:     r.Usage.cachedTokens(),
		},
	}
	for _, tc := range first.Message.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}
	return out
}
