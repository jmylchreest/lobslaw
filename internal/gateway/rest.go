// Package gateway wires user-facing channels (REST, Telegram) on
// top of the node's internal services. The agent loop doesn't know
// about HTTP or Telegram — each channel is a thin adapter that
// translates an inbound request into a turn.Request and translates
// the response back.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/gateway/ui"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/logging"
	"github.com/jmylchreest/lobslaw/internal/push"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	"github.com/jmylchreest/lobslaw/pkg/config"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// RESTConfig tunes the REST channel.
type RESTConfig struct {
	Services []config.GatewayService
	// UIWebEnabled records runtime intent even when this binary excludes web support.
	UIWebEnabled  bool
	RemoteConsole lobslawv1.ConsoleServiceClient
	Calendar      CalendarManagement
	GitHub        GitHubAccount
	CalendarOAuth http.Handler
	// IncomingDir holds temporary, owner-bound REST media uploads.
	IncomingDir string

	// Notices appends operator notices to outbound replies. Nil
	// disables them entirely, which is what a deployment that never
	// opted this channel in gets.
	Notices *Notices

	// QueueMode and QueueDebounce configure per-session turn
	// serialisation. Zero value is QueueSerial.
	QueueMode     QueueMode
	QueueDebounce time.Duration
	// QueueBurstWindow / QueueBurstReset tune the window a bursting
	// conversation earns under smart. Zero takes the defaults.
	QueueBurstWindow time.Duration
	QueueBurstReset  time.Duration

	// Leaser adds cluster-wide turn ownership on top of the in-process
	// queue. Nil is correct for a single node.
	Leaser SessionLeaser

	// RelatednessJudge is consulted by queue_mode = "smart" to decide
	// whether an arriving message continues the one being collected.
	// Nil makes smart behave as debounce.
	RelatednessJudge RelatednessJudge

	// Responsiveness timers, shared with Telegram. HardTimeout is the
	// one that matters even for a client that cannot stream: REST had
	// no cap at all, so a stalled provider hung the request until the
	// client gave up. Zero on any field takes the default; negative
	// disables that timer.
	TypingInterval time.Duration
	InterimTimeout time.Duration
	HardTimeout    time.Duration

	// Soul gates interim progress on the personality's directness, as
	// on Telegram. Nil emits them for any client that asked to stream.
	Soul func() *types.SoulConfig

	// Addr is the host:port to bind. Empty → the compiled-in
	// [config.DefaultGatewayHTTPPort] on every interface.
	Addr string

	// TLSCert / TLSKey enable HTTPS. Both empty = plaintext HTTP
	// (fine for localhost / behind a reverse proxy with TLS
	// termination elsewhere).
	TLSCert string
	TLSKey  string

	// ReadTimeout / WriteTimeout / IdleTimeout override the Go
	// defaults. Zero means "use sensible defaults".
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration

	// DefaultScope is the security scope assigned to unauthenticated
	// requests. A valid JWT (Authorization: Bearer ...) supersedes
	// this with the token's own scope claim.
	// Empty or blank scopes require authentication, including on loopback.
	DefaultScope string

	// AnonymousScope, when set, replaces DefaultScope for tokenless callers only, so
	// opening anonymous REST never changes the scope signed-in callers fall back to.
	AnonymousScope string

	// DefaultBudget yields the per-turn budget, read as each turn starts.
	// Zero caps mean unlimited. Callers typically pass caps derived
	// from config.Compute.Budgets.
	DefaultBudget turn.BudgetSource

	// JWTValidator validates inbound Authorization: Bearer tokens.
	// Nil means accept unauthenticated requests with DefaultScope
	// attribution — acceptable for localhost / reverse-proxy-
	// terminated deployments, but loud in logs so operators see it.
	// A strict DefaultScope still requires authentication when this is nil.
	JWTValidator *auth.Validator

	// RequireAuth flips "missing or bad token" from "use DefaultScope"
	// to "reject with 401". Deployments that MUST have valid JWTs
	// (anything reachable from the public internet) set this true.
	RequireAuth bool

	// AllowRemoteAnonymous admits tokenless peers off this machine, for a proxy that authenticates.
	AllowRemoteAnonymous bool

	// LoginSessionFile persists browser sessions on this gateway's local disk.
	// Empty uses an ephemeral store (primarily for tests).
	LoginSessionFile string

	// Identity maps JWT subjects and channel addresses onto [[user]].id.
	// Nil keeps Bearer "the subject is the user" behaviour; cookie
	// login still requires a matching Users entry.
	Identity *identity.Resolver

	// Users is the operator-declared enrolment catalog. Cookie login
	// requires a matching [[user]]; there is no self-signup.
	Users []config.UserConfig

	// Telegram, when non-nil, mounts the Telegram webhook handler
	// at /telegram on the same mux. Shares the server's TLS + port
	// so operators don't need a second listener.
	Telegram *TelegramHandler

	// Slack, when set, runs its Socket Mode loop for the lifetime of
	// this server. Unlike Telegram it mounts no route: Socket Mode is
	// an outbound WebSocket, which is the whole reason this channel
	// needs no public ingress.
	Slack *SlackHandler
	// Signal keeps console answers attached to the channel that owns the continuation.
	Signal *SignalHandler

	// Webhooks are generic inbound-webhook channels (Zapier,
	// IFTTT, n8n, GitHub Actions, etc.). Each is mounted at its
	// PathPrefix on the same mux. Empty slice = no webhooks.
	Webhooks []*WebhookHandler

	// Prompts is the confirmation-prompt registry. When set, the
	// REST server mounts /v1/prompts/{id} endpoints. Agents that
	// return NeedsConfirmation register a prompt here; UIs poll
	// and resolve. Nil = no prompt flow (NeedsConfirmation returns
	// as plain text like Phase 6e).
	Prompts       Prompts
	TaskApprovals TaskApprovalAPI
	Learned       LearnedReviews
	// StartBotTask handles explicit /task commands, never ordinary bot chat.
	StartBotTask func(context.Context, turn.Request) (*lobslawv1.TaskApprovalRecord, error)
	TaskIdentity *identity.Resolver

	// ConfirmationTTL is how long a pending prompt waits before
	// auto-denying on timeout. 0 → 5 minutes default.
	ConfirmationTTL time.Duration

	// Plan, when non-nil, mounts GET /v1/plan on the mux. The
	// handler wraps PlanService.GetPlan, translates the window
	// query parameter into a protobuf Duration, and returns a
	// JSON aggregate view suitable for UIs / skills.
	Plan PlanService

	// Sessions is the durable conversation transcript store, used for
	// requests that carry a session_id. Nil leaves REST on the
	// in-memory buffer — conversations then last only as long as the
	// process does.
	Sessions SessionStore

	// Compactor folds aged-out conversation into a running summary.
	// Nil disables compaction.
	Compactor SessionCompactor

	// Conversation tunes replay depth and the degraded-mode cache.
	Conversation ConversationConfig

	// Logger is used for structured log output. Nil → slog.Default().
	Logger *slog.Logger

	// Bots, Groups and Inbox are the compute-teams registries. Nil
	// leaves /v1/bots and /v1/groups unmounted — ordinary compute.
	// TeamsReady is a runtime readiness check, nil when no activation gate is needed.
	TeamsReady func() bool
	Bots       BotAPI
	Groups     GroupAPI
	Inbox      InboxAPI

	// TeamRouter picks which bot answers a channel message. Nil
	// leaves BotID empty.
	TeamRouter TeamRouter

	// Tools lists what a bot may be granted, for the console's tool
	// picker. Nil returns 503 rather than an empty list, so a console
	// can tell "nothing registered" from "this node does not say".
	Tools ToolCatalogue

	// Config is the allowlisted node configuration /v1/config
	// publishes. Nil returns 503 rather than a 404, so a console can
	// tell "this node does not say" from "wrong path".
	Config *ConfigView

	// Settings serves /v1/settings. Nil returns 503.
	Settings SettingsAdmin

	// Transcripts is the read-only session browser the console uses to
	// show what a bot actually did. Nil returns 503.
	Transcripts SessionBrowser

	// Routines and Memory back the read-only per-bot insight panes.
	// Nil on a node that runs no scheduler or hosts no memory.
	Routines RoutineAPI
	Memory   MemoryAPI
	Hearth   HearthWorkspace

	// Reviews and ReviewSkills back /v1/bots/{id}/review-responsibilities. Nil returns 503.
	Reviews      ReviewStore
	ReviewSkills ReviewSkills
}

// PlanService is the subset of lobslawv1.PlanServiceServer that the
// REST layer actually calls. Kept narrow so tests can pass a fake
// without constructing a real Raft-backed service.
type PlanService = console.PlanService

// Server is the REST channel handler. Stateful only for lifecycle
// bookkeeping (net.Listener, underlying http.Server).
type Server struct {
	// gate serialises turns per session. See turnqueue.go.
	gate *TurnGate

	servicesMu sync.RWMutex
	services   []*serviceCredential

	cfg       RESTConfig
	runner    turn.Runner
	log       *slog.Logger
	conv      *conversationLog
	logins    *loginStore
	push      *push.Service
	uploads   *restUploads
	chatTurns *chatTurns

	mu         sync.Mutex
	httpSrv    *http.Server
	listener   net.Listener
	ready      bool // flipped to true when Start() completes bind; checked by /readyz
	console    http.Handler
	remoteCaps *capabilitiesResponse

	membershipReady func() (bool, string)
}

// NewServer constructs the REST server with explicit dependencies.
// runner may be nil — /healthz still responds, /v1/messages returns
// 503. Lets a node with Compute disabled still expose health
// endpoints for load-balancer probes.
func NewServer(cfg RESTConfig, runner turn.Runner) *Server {
	if cfg.Addr == "" {
		cfg.Addr = fmt.Sprintf(":%d", config.DefaultGatewayHTTPPort)
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = restReadTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = restWriteTimeout
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = restIdleTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if rejectsUnknownUsers(cfg.anonymousScope()) {
		cfg.Logger.Info("rest: unknown users are rejected")
	}
	if cfg.AllowRemoteAnonymous && !cfg.RequireAuth && !rejectsUnknownUsers(cfg.anonymousScope()) {
		cfg.Logger.Warn("rest: anonymous requests are accepted from any address; only safe behind an authenticating proxy")
	}
	chatTurns := newChatTurns()
	chatTurns.log = cfg.Logger
	s := &Server{
		cfg:       cfg,
		runner:    runner,
		log:       cfg.Logger,
		gate:      NewTurnGate(cfg.QueueMode, cfg.QueueDebounce, cfg.Logger).WithLeaser(cfg.Leaser, 0).WithJudge(cfg.RelatednessJudge).WithBurst(cfg.QueueBurstWindow, cfg.QueueBurstReset),
		conv:      newConversationLog(cfg.Sessions, cfg.Compactor, cfg.Conversation, cfg.Logger),
		logins:    newLoginStore(),
		uploads:   newRESTUploads(cfg.IncomingDir),
		chatTurns: chatTurns,
	}
	if cfg.Prompts != nil {
		chatTurns.retirePrompt = func(ctx context.Context, owner, id string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			p, err := cfg.Prompts.Get(id)
			if errors.Is(err, ErrPromptNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if p.RaisedFor == "" || p.RaisedFor == types.AnonymousUserID || p.RaisedFor != owner {
				return ErrPromptNotFound
			}
			if err := cfg.Prompts.Resolve(id, PromptDenied, PromptScopeOnce); err != nil && !errors.Is(err, ErrPromptResolved) {
				return err
			}
			return nil
		}
	}
	s.ReloadServices(cfg.Services)
	return s
}

// registerRoutes wires HTTP adapters to their application services.
func (s *Server) registerRoutes(mux *http.ServeMux) {
	if s.cfg.Hearth != nil {
		mux.HandleFunc("/v1/hearth", s.handleHearth)
		mux.HandleFunc("/v1/hearth/", s.handleHearth)
		mux.HandleFunc("/v1/hearth/daily-agenda", s.handleDailyAgenda)
	}
	if s.cfg.Calendar != nil {
		mux.HandleFunc("/v1/calendar", s.handleCalendar)
	}
	if s.cfg.CalendarOAuth != nil {
		mux.Handle("/integrations/google/", s.cfg.CalendarOAuth)
	}
	mux.HandleFunc("/v1/github", s.handleGitHub)
	mux.HandleFunc("/v1/push", s.handlePush)
	mux.HandleFunc("/v1/messages", s.consoleRoute(s.handleMessages))
	if s.cfg.TaskApprovals != nil || s.cfg.RemoteConsole != nil {
		mux.HandleFunc("/v1/task-approvals", s.handleTaskApprovals)
		mux.HandleFunc("/v1/task-approvals/", s.handleTaskApprovals)
	}
	mux.HandleFunc("/v1/learned-reviews", s.handleLearnedReviews)
	mux.HandleFunc("/v1/learned-reviews/", s.handleLearnedReviews)
	mux.HandleFunc("/v1/uploads", s.handleUpload)
	mux.HandleFunc("/v1/chat-turns", s.handleChatTurns)
	mux.HandleFunc("/v1/chat-turns/", s.handleChatTurns)
	mux.HandleFunc("/v1/uploads/", s.handleUploadDelete)
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/readyz", s.handleReadyz)
	mux.HandleFunc("/readyz/raft", s.handleRaftReadyz)
	mux.HandleFunc("/v1/session", s.handleSession)
	mux.HandleFunc("/v1/session/code", s.handleSessionCode)
	mux.HandleFunc("/v1/tools", s.consoleRoute(s.handleTools))
	mux.HandleFunc("/v1/capabilities", s.handleCapabilities)
	// General to the gateway rather than gated on compute-teams: a
	// node with no bots still has a configuration worth reading and a
	// transcript store worth browsing. Both say 503 when unwired.
	mux.HandleFunc("/v1/config", s.handleConfig)
	mux.HandleFunc("/v1/settings", s.handleSettings)
	mux.HandleFunc("/v1/settings/", s.handleSettings)
	mux.HandleFunc("/v1/sessions/", s.consoleRoute(s.handleSessionTranscript))
	if s.cfg.Telegram != nil && s.cfg.Telegram.Mode() == TelegramModeWebhook {
		mux.Handle("/telegram", s.cfg.Telegram)
	}
	for _, wh := range s.cfg.Webhooks {
		mux.Handle(wh.PathPrefix(), wh)
		s.log.Info("gateway: webhook mounted",
			"name", wh.Name(), "path", wh.PathPrefix())
	}
	if s.cfg.Prompts != nil || s.cfg.RemoteConsole != nil {
		mux.HandleFunc("/v1/prompts/", s.consoleRoute(s.handlePrompt))
	}
	if s.cfg.Plan != nil || s.cfg.RemoteConsole != nil {
		mux.HandleFunc("/v1/plan", s.consoleRoute(s.handlePlan))
	}
	s.registerTeamRoutes(mux)
	s.mountConsole(mux)

}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerRoutes(mux)
	return s.withAccessLog(ui.WithSecurityHeaders(s.serviceBoundary(s.accountBoundary(mux))))
}

// Start binds the listener and serves. Blocks until ctx is
// cancelled or the HTTP server returns an error. A cancelled ctx
// triggers a graceful shutdown with a bounded timeout.
func (s *Server) Start(ctx context.Context) error {
	if err := s.chatTurns.open(ctx, s.cfg.LoginSessionFile); err != nil {
		return fmt.Errorf("rest: load chat journal: %w", err)
	}
	defer s.chatTurns.close()
	if err := s.logins.load(s.cfg.LoginSessionFile); err != nil {
		return fmt.Errorf("rest: load browser sessions: %w", err)
	}
	if err := s.initPush(); err != nil {
		return fmt.Errorf("rest: web push: %w", err)
	}
	if s.cfg.Telegram != nil && (s.cfg.Telegram.NotificationsEnabled() || s.cfg.Telegram.TaskDecisionsEnabled() || s.cfg.Telegram.promptDecisionsEnabled()) {
		s.cfg.Telegram.cfg.NotificationBotCheck = s.validateNotificationBot
		if s.cfg.Hearth != nil {
			s.cfg.Telegram.cfg.NotificationHold = s.cfg.Hearth.Quiet
		}
	}
	handler := s.Handler()

	if s.consoleEnabled() {
		if err := checkConsoleBind(s.cfg.Addr, s.cfg.RequireAuth); err != nil {
			return err
		}
	}

	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("rest: listen %q: %w", s.cfg.Addr, err)
	}
	s.mu.Lock()
	s.listener = ln
	s.httpSrv = &http.Server{
		Handler:      handler,
		ErrorLog:     logging.StandardLogger(s.log, slog.LevelError),
		ReadTimeout:  s.cfg.ReadTimeout,
		WriteTimeout: s.cfg.WriteTimeout,
		IdleTimeout:  s.cfg.IdleTimeout,
	}
	s.ready = true
	s.mu.Unlock()

	uploadCtx, stopUploads := context.WithCancel(ctx)
	var notificationWorkers sync.WaitGroup
	defer func() { stopUploads(); notificationWorkers.Wait(); s.uploads.close() }()
	go s.uploads.run(uploadCtx)
	if s.cfg.Hearth != nil {
		notificationWorkers.Go(func() { s.cfg.Hearth.Run(uploadCtx) })
	}
	if s.push != nil {
		notificationWorkers.Go(func() { s.runPush(uploadCtx) })
	}
	if s.cfg.Telegram != nil && (s.cfg.Telegram.NotificationsEnabled() || s.cfg.Telegram.TaskDecisionsEnabled() || s.cfg.Telegram.promptDecisionsEnabled()) {
		notificationWorkers.Go(func() { s.runTelegramNotifications(uploadCtx) })
	}

	s.log.Info("rest server listening", "addr", ln.Addr().String(), "tls", s.cfg.TLSCert != "")

	// Telegram long-poll runs alongside the HTTP server in poll
	// mode. The loop exits cleanly when ctx is cancelled; failures
	// inside it log + keep retrying (bounded backoff), so we don't
	// propagate them to errCh — a flaky Telegram API shouldn't
	// take down the whole gateway.
	if s.cfg.Telegram != nil && s.cfg.Telegram.Mode() == TelegramModePoll {
		go func() {
			if err := s.cfg.Telegram.RunLongPoll(ctx); err != nil {
				s.log.Warn("telegram long-poll exited", "err", err)
			}
		}()
	}

	// Slack's Socket Mode connection runs alongside for the same
	// reason and with the same failure policy: it is outbound, so it
	// needs no route on this server, and a Slack outage must not take
	// the gateway down with it.
	if s.cfg.Slack != nil {
		go func() {
			if err := s.cfg.Slack.RunSocketMode(ctx); err != nil {
				s.log.Warn("slack socket mode exited", "err", err)
			}
		}()
	}

	errCh := make(chan error, 1)
	go func() {
		var serveErr error
		if s.cfg.TLSCert != "" {
			serveErr = s.httpSrv.ServeTLS(ln, s.cfg.TLSCert, s.cfg.TLSKey)
		} else {
			serveErr = s.httpSrv.Serve(ln)
		}
		if !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), restShutdownTimeout)
		defer cancel()
		_ = s.httpSrv.Shutdown(shutdownCtx)
		return nil
	}
}

// Addr returns the bound listener address — useful for tests that
// let the OS pick a port (":0"). Empty before Start() binds.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// ------------------------------------------------------------------
// Handlers
// ------------------------------------------------------------------

// messageRequest is the JSON body for POST /v1/messages. Minimal
// shape — channel handlers construct the full
// turn.Request server-side from this + config +
// any auth context.
type messageRequest struct {
	UploadIDs []string `json:"upload_ids,omitempty"`
	Message   string   `json:"message"`
	TurnID    string   `json:"turn_id,omitempty"`
	Model     string   `json:"model,omitempty"` // optional override
	// SessionID opts this request into a durable conversation: the
	// prior transcript is replayed into the turn and this turn is
	// appended to it. Omitting it keeps the legacy stateless
	// behaviour, where every request starts from a blank thread.
	//
	// Opt-in rather than defaulted-per-user because REST has no
	// natural conversation boundary — a script firing independent
	// one-shot requests under one token must not accumulate them
	// into a single ever-growing thread.
	SessionID string `json:"session_id,omitempty"`
}

// messageResponse is what we return. Mirrors the internal
// ProcessMessageResponse with enough fidelity for UIs to render
// tool-call history + confirmation prompts, but with only the
// fields a channel client needs.
// confirmationRequired answers a JSON client whose turn stopped at a confirmation.
type confirmationRequired struct {
	Error                  string `json:"error"`
	Status                 string `json:"status"`
	StreamingRequired      bool   `json:"streaming_required"`
	AuthenticationRequired bool   `json:"authentication_required,omitempty"`
	ConfirmationReason     string `json:"confirmation_reason,omitempty"`
	TurnID                 string `json:"turn_id,omitempty"`
}

type messageResponse struct {
	Approvals          []*lobslawv1.ConsoleConfirmation `json:"approvals,omitempty"`
	Reply              string                           `json:"reply"`
	ContextUsage       *turn.ContextUsage               `json:"-"`
	ToolCalls          []toolCallJSON                   `json:"tool_calls,omitempty"`
	NeedsConfirmation  bool                             `json:"needs_confirmation,omitempty"`
	ConfirmationReason string                           `json:"confirmation_reason,omitempty"`
	// PromptID is set for streaming clients, which resolve it via POST /v1/prompts/<id>/resolve.
	PromptID string          `json:"prompt_id,omitempty"`
	Budget   budgetStateJSON `json:"budget,omitempty"`
	// TurnID is what `lobslaw trace <turn-id>` wants. Always set,
	// including when the server minted it.
	TurnID string `json:"turn_id,omitempty"`
}

type toolCallJSON struct {
	ExecutionStatus string `json:"execution_status,omitempty"`
	CallID          string `json:"call_id"`
	ToolName        string `json:"tool_name"`
	Args            string `json:"args,omitempty"`
	Output          string `json:"output,omitempty"`
	ExitCode        int    `json:"exit_code,omitempty"`
	Error           string `json:"error,omitempty"`
}

type budgetStateJSON struct {
	ToolCalls   int     `json:"tool_calls"`
	SpendUSD    float64 `json:"spend_usd"`
	EgressBytes int64   `json:"egress_bytes"`
}

// restSessionID composes the stored conversation id from its owner and
// the client's chosen session_id.
//
// REST session ids are arbitrary client-supplied strings in one flat
// namespace, so without the owner component any authenticated caller
// who guesses another caller's session_id would have that transcript
// replayed into their turn — and would append to it. Composing the
// owner in makes one user's thread structurally unreachable from
// another's token, rather than depending on a check somewhere further
// down remembering to compare owners.
//
// An ownership check in the store would also be the wrong shape:
// Telegram deliberately shares one session across every member of a
// group chat (the ref's UserID is the sender, the channel id is the
// chat), so "requester must equal the session's creator" is not an
// invariant the store can enforce. Whether ids are per-user is a fact
// only the channel knows, and for REST they are.
//
// Unauthenticated deployments (RequireAuth=false) collapse to the
// single "anon" owner, which is the correct reading of a node that
// cannot tell its callers apart.
func restSessionID(userID, sessionID string) string {
	return escapeSessionComponent(userID) + "/" + sessionID
}

// escapeSessionComponent makes an identity safe to embed in a session
// id. ':' is the store's own separator and rejected outright there, so
// a JWT subject containing one would silently cost that caller durable
// history. '%' is escaped first so the mapping stays injective —
// without it the user ids "a%3Ab" and "a:b" would address the same
// conversation, reintroducing the leak this exists to close.
func escapeSessionComponent(s string) string {
	s = strings.ReplaceAll(s, "%", "%25")
	return strings.ReplaceAll(s, ":", "%3A")
}

// validateSessionID rejects the separators the composed id is built
// from. Failing the request beats the silent alternative: a ':' would
// reach the store, be rejected by its own key validation, and leave
// the caller with a stateless turn while believing they were holding a
// conversation.
func validateSessionID(id string) error {
	if strings.ContainsAny(id, ":/") {
		return errors.New("session_id must not contain ':' or '/'")
	}
	return nil
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.runner == nil {
		http.Error(w, "agent not configured on this node", http.StatusServiceUnavailable)
		return
	}

	var req messageRequest
	if !s.decodeMessageRequest(w, r, &req) {
		return
	}

	authn, authErr := s.authenticateRequest(r)
	if authErr != nil {
		s.jsonErr(w, http.StatusUnauthorized, authErr.Error())
		return
	}
	if err := s.checkCookieCSRF(r, authn); err != nil {
		s.jsonErr(w, http.StatusForbidden, err.Error())
		return
	}
	claims := authn.Claims
	if len(req.UploadIDs) > 0 && !authenticatedUploadClaims(claims) {
		s.jsonErr(w, http.StatusUnauthorized, "authentication required for uploads")
		return
	}
	userID := ""
	if claims != nil {
		userID = claims.UserID
	}
	reqCtx, stopStream := s.bindStream(r.Context(), authn.LoginID)
	defer stopStream()

	attachments, releaseUploads, err := s.uploads.acquire(userID, req.UploadIDs, time.Now())
	if err != nil {
		s.jsonErr(w, http.StatusNotFound, errUploadUnavailable.Error())
		return
	}
	defer releaseUploads()
	if strings.TrimSpace(req.Message) == "" {
		req.Message = "Please examine the attached media."
	}

	var responder *restResponder
	out, err := s.runConsoleChat(reqCtx, claims, req, attachments, func() chatResponder {
		responder = newRESTResponder(w, r)
		return responder
	}, nil)
	if err != nil {
		if responder != nil && responder.Streaming() {
			_ = responder.sendError(err.Error())
		} else {
			s.chatHTTPError(w, err)
		}
		return
	}
	if responder.Streaming() {
		_ = responder.sendFinal(out)
		return
	}
	if out.NeedsConfirmation {
		writeConfirmationRequired(w, claims, out.ConfirmationReason, out.TurnID)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)

}

// writeConfirmationRequired answers a JSON client whose turn stopped at a
// confirmation, on a local runner and a forwarding gateway alike. It cannot
// answer a prompt, so it learns at once rather than at the turn's timeout.
func writeConfirmationRequired(w http.ResponseWriter, claims *types.Claims, reason, turnID string) {
	message := "confirmation needed; interactive approval requires streaming (SSE); retry with Accept: text/event-stream"
	if callerCannotAnswerPrompts(claims) {
		message = "confirmation needed; " + anonymousApprovalGuidance
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(confirmationRequired{
		Error:                  message,
		Status:                 restStatusNeedsConfirmation,
		StreamingRequired:      true,
		AuthenticationRequired: callerCannotAnswerPrompts(claims),
		ConfirmationReason:     reason,
		TurnID:                 turnID,
	})
}

// handleHealthz returns 200 as long as the server is running.
// Does NOT check downstream — a misconfigured node that can't reach
// its LLM provider still reports healthy; readyz surfaces that.
func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

// handleReadyz returns 200 when the node can accept messages
// (Agent constructed, server bound), 503 otherwise. Used by
// load balancers to decide whether to route traffic.
func (s *Server) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if !ready {
		http.Error(w, `{"status":"starting"}`, http.StatusServiceUnavailable)
		return
	}
	if s.runner == nil {
		http.Error(w, `{"status":"agent-not-configured"}`, http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ready"}`))
}

// SetMembershipReady sets the optional local Raft readiness check.
func (s *Server) SetMembershipReady(fn func() (bool, string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.membershipReady = fn
}

// handleRaftReadyz adds local Raft membership and catch-up checks to readiness.
func (s *Server) handleRaftReadyz(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	ready, check := s.ready, s.membershipReady
	s.mu.Unlock()
	if !ready || s.runner == nil || check == nil {
		s.handleReadyz(w, r)
		return
	}
	status := "ready"
	code := http.StatusOK
	if ok, reason := check(); !ok {
		status = reason
		code = http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
}

// jsonErr writes a minimal JSON error body. Kept internal so all
// error responses share the same shape.
func (s *Server) jsonErr(w http.ResponseWriter, status int, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": reason})
}

// ErrRemoteAnonymous refuses anonymous access that did not come from this machine.
var ErrRemoteAnonymous = errors.New("anonymous requests are accepted only from this machine; use a token (require_auth) or set gateway.allow_remote_anonymous behind an authenticating proxy")

// authenticate extracts + validates the Authorization: Bearer JWT,
// if one is present, and returns a *types.Claims. Behaviour when
// no token or an invalid token is presented depends on required. Uploads and
// media messages always require authentication; text messages use RequireAuth:
//
//   - RequireAuth=false + no/invalid token → synthetic "anon" claims
//     with DefaultScope — but only for a loopback peer, unless
//     AllowRemoteAnonymous says a front proxy authenticates callers.
//     Good for localhost / behind reverse proxy.
//   - RequireAuth=true  + no/invalid token → 401 error returned to
//     the caller via jsonErr. Good for internet-reachable deployments.
//
// A required request without a configured validator is refused.
// Anonymous fallback above also requires a non-empty, non-rejecting anonymous scope.
func (s *Server) authenticate(r *http.Request, required bool) (*types.Claims, error) {
	// Strict scope requires credentials even for loopback and remote-anonymous opt-ins.
	required = required || rejectsUnknownUsers(s.cfg.anonymousScope())
	token := auth.ExtractBearer(r.Header.Get("Authorization"))
	if s.serviceForToken(token) != nil {
		return nil, errServiceCredential
	}

	if s.cfg.JWTValidator == nil {
		if required {
			return nil, fmt.Errorf("auth required but no validator configured")
		}
		return s.anonymousClaims(r)
	}
	if token == "" {
		if required {
			return nil, fmt.Errorf("missing bearer token")
		}
		return s.anonymousClaims(r)
	}

	claims, err := s.validateUserToken(token)
	if err != nil {
		if required {
			s.log.Warn("rest: token validation failed", "err", err)
			return nil, errors.New("token validation failed")
		}
		s.log.Warn("jwt validation failed; falling back to anon",
			"err", err, "remote", r.RemoteAddr)
		return s.anonymousClaims(r)
	}
	if strings.HasPrefix(claims.UserID, "service:") {
		return nil, errServiceCredential
	}
	if claims.UserID == types.AnonymousUserID {
		if required {
			return nil, fmt.Errorf("token subject %q is reserved", claims.UserID)
		}
		return s.anonymousClaims(r)
	}
	if claims.Scope == "" {
		claims.Scope = s.cfg.DefaultScope
	}
	return claims, nil
}

// anonClaims builds the placeholder claims used for unauthenticated
// requests when RequireAuth is false. UserID is "anon" so audit
// logs show a distinct-from-real identity even without a JWT.
func anonClaims(scope string) *types.Claims {
	return &types.Claims{
		UserID: types.AnonymousUserID,
		Scope:  scope,
	}
}

// anonymousClaims refuses a peer off this machine unless AllowRemoteAnonymous is set.
func (s *Server) anonymousClaims(r *http.Request) (*types.Claims, error) {
	if !s.cfg.AllowRemoteAnonymous && !isLoopbackPeer(r.RemoteAddr) {
		s.log.Warn("rest: refusing anonymous access from a remote peer", "remote", r.RemoteAddr)
		return nil, ErrRemoteAnonymous
	}
	return anonClaims(s.cfg.anonymousScope()), nil
}

// anonymousScope is the scope a tokenless caller gets: AnonymousScope when set, else DefaultScope.
func (c RESTConfig) anonymousScope() string {
	if c.AnonymousScope != "" {
		return c.AnonymousScope
	}
	return c.DefaultScope
}

// handlePrompt serves two sub-routes under /v1/prompts/:
//
//	GET  /v1/prompts/<id>         — returns the prompt's current state
//	POST /v1/prompts/<id>/resolve — body {"approve": bool}; resolves
//
// Prompt state includes reason, decision, and timestamps — enough
// for a UI to render + render a decision and know when the prompt
// expires. Resolution is idempotent-on-conflict: a second attempt
// after the first (or after timeout) returns 409.
func (s *Server) handlePrompt(w http.ResponseWriter, r *http.Request) {
	authn, err := s.authenticateRequest(r)
	if err != nil {
		s.jsonErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	if err := s.checkCookieCSRF(r, authn); err != nil {
		s.jsonErr(w, http.StatusForbidden, err.Error())
		return
	}

	// Parse path: /v1/prompts/<id>[/resolve]
	path := strings.TrimPrefix(r.URL.Path, "/v1/prompts/")
	if path == "" && r.Method == http.MethodGet {
		rows, err := s.consoleOperations().PendingPrompts(r.Context(), authn.Claims)
		if err != nil {
			s.consolePromptError(w, err)
			return
		}
		respondJSON(w, http.StatusOK, rows)
		return
	}
	if path == "" {
		s.jsonErr(w, http.StatusNotFound, "missing prompt id")
		return
	}
	var id, action string
	if before, after, ok := strings.Cut(path, "/"); ok {
		id = before
		action = after
	} else {
		id = path
	}

	switch {
	case action == "" && r.Method == http.MethodGet:
		s.handlePromptGet(w, r, id, authn)
	case action == "resolve" && r.Method == http.MethodPost:
		s.handlePromptResolve(w, r, id, authn)
	case action == "" && r.Method != http.MethodGet:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	case action == "resolve" && r.Method != http.MethodPost:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	default:
		s.jsonErr(w, http.StatusNotFound, "unknown prompt action")
	}
}

func (s *Server) handlePromptGet(w http.ResponseWriter, r *http.Request, id string, authn requestAuth) {
	if s.cfg.RequireAuth || authn.FromPeer {
		view, err := s.consoleOperations().Prompt(r.Context(), authn.Claims, id)
		if err != nil {
			s.consolePromptError(w, err)
			return
		}
		respondJSON(w, http.StatusOK, view)
		return
	}

	p, err := s.cfg.Prompts.Get(id)
	if err != nil {
		if errors.Is(err, ErrPromptNotFound) {
			s.jsonErr(w, http.StatusNotFound, "prompt not found")
			return
		}
		s.log.Warn("rest: approval request failed", "prompt_id", id, "err", err)
		s.jsonErr(w, http.StatusServiceUnavailable, console.ErrUnavailable.Error())
		return
	}
	if !s.promptVisible(p, authn) {
		s.jsonErr(w, http.StatusNotFound, "prompt not found")
		return
	}
	if s.promptExpired(p) {
		s.jsonErr(w, http.StatusConflict, "prompt expired")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(promptJSON{
		ID:        p.ID,
		TurnID:    p.TurnID,
		Reason:    p.Reason,
		Channel:   p.Channel,
		Decision:  p.Decision.String(),
		CreatedAt: p.CreatedAt,
		ExpiresAt: p.ExpiresAt,
	})
}

func (s *Server) handlePromptResolve(w http.ResponseWriter, r *http.Request, id string, authn requestAuth) {
	p, err := s.cfg.Prompts.Get(id)
	if err != nil {
		if errors.Is(err, ErrPromptNotFound) {
			s.jsonErr(w, http.StatusNotFound, "prompt not found")
			return
		}
		s.log.Warn("rest: approval request failed", "prompt_id", id, "err", err)
		s.jsonErr(w, http.StatusServiceUnavailable, console.ErrUnavailable.Error())
		return
	}
	if !s.promptVisible(p, authn) {
		s.jsonErr(w, http.StatusNotFound, "prompt not found")
		return
	}
	if s.promptExpired(p) {
		s.jsonErr(w, http.StatusConflict, "prompt expired")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, restPromptMaxBytes)
	var body struct {
		Approve bool `json:"approve"`
		// Scope is "once" | "session" | "always". Absent or
		// unrecognised is "once" — a typo must narrow the grant,
		// never widen it.
		Scope string `json:"scope"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.jsonErr(w, http.StatusBadRequest, "bad JSON body: "+err.Error())
		return
	}

	if !callerCannotAnswerPrompts(authn.Claims) {
		decision, scope, err := s.consoleOperations().ResolvePrompt(r.Context(), authn.Claims, id, body.Approve, body.Scope)
		if err != nil {
			s.consolePromptError(w, err)
			return
		}
		respondJSON(w, http.StatusOK, map[string]string{"decision": decision, "scope": scope})
		return
	}
	decision := PromptDenied
	if body.Approve {
		decision = PromptApproved
	}
	scope := ParsePromptScope(body.Scope)
	if err := s.cfg.Prompts.Resolve(id, decision, scope); err != nil {
		switch {
		case errors.Is(err, ErrPromptNotFound):
			s.jsonErr(w, http.StatusNotFound, "prompt not found")
		case errors.Is(err, ErrPromptResolved):
			s.jsonErr(w, http.StatusConflict, "prompt already resolved")
		default:
			s.log.Warn("rest: approval request failed", "prompt_id", id, "err", err)
			s.jsonErr(w, http.StatusServiceUnavailable, console.ErrUnavailable.Error())
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"decision": decision.String(),
		"scope":    scope.String(),
	})
}

func (s *Server) promptVisible(p *Prompt, authn requestAuth) bool {
	if p == nil || callerCannotAnswerPrompts(authn.Claims) || p.RaisedFor == "" || p.RaisedFor == types.AnonymousUserID {
		return false
	}
	return p.RaisedFor == authn.Claims.UserID
}

func (s *Server) promptExpired(p *Prompt) bool {
	if p.Decision == PromptTimedOut {
		return true
	}
	if p.Decision != PromptPending {
		return false
	}
	return !p.ExpiresAt.IsZero() && time.Now().After(p.ExpiresAt)
}

// handlePlan wraps PlanService.GetPlan. Accepts an optional
// ?window=<duration> query param (Go-duration syntax: "24h", "30m",
// "1h30m"); empty or invalid falls back to the service default.
func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Plan == nil {
		s.jsonErr(w, http.StatusServiceUnavailable, "plan service unavailable")
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, err := s.authenticateRequest(r); err != nil {
		s.jsonErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	out, err := s.consoleOperations().Plan(r.Context(), s.consoleClaims(r), r.URL.Query().Get("window"))
	if err != nil {
		s.consoleOperationError(w, err, http.StatusInternalServerError)
		return
	}
	respondJSON(w, http.StatusOK, out)
}

// planResponseJSON mirrors the GetPlanResponse subset the REST API
// exposes. Kept narrow so the public JSON surface doesn't accidentally
// drag new proto fields into client expectations.
type planResponseJSON = console.PlanView

// promptJSON is the on-the-wire shape for prompt state. Kept
// narrow so the user-visible API doesn't accidentally leak
// internal state.
type promptJSON struct {
	ID        string    `json:"id"`
	TurnID    string    `json:"turn_id,omitempty"`
	Reason    string    `json:"reason"`
	Channel   string    `json:"channel"`
	Decision  string    `json:"decision"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}
