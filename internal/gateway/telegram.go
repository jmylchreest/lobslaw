package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/httpbody"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/logging"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// TelegramMode picks between inbound webhooks and outbound long-
// polling. Poll mode is the right default for personal deployments
// behind NAT — the bot makes outbound-only calls to the Telegram
// API, no public HTTPS endpoint required. Webhook mode is still
// supported for public cloud deployments where setWebhook is
// operationally preferable.
// defaultTelegramAPIBase is Telegram's public Bot API host. Overridable
// because a local Bot API server is the supported way to lift the
// 20MB download limit, which is the difference between receiving a
// video attachment and refusing it.
const defaultTelegramAPIBase = "https://api.telegram.org"

type TelegramMode string

const (
	TelegramModeWebhook TelegramMode = "webhook"
	TelegramModePoll    TelegramMode = "poll"
)

// TelegramConfig configures the Telegram channel — either as an
// inbound webhook receiver or an outbound long-poll client.
type TelegramConfig struct {
	// Selective task notices use numeric private-chat bindings and durable
	// message-to-agent context, never model-supplied routing arguments.
	NotifyTasks            bool
	ConsoleURL             string
	NotificationRecipients map[int64]string
	NotificationBotCheck   func(context.Context, string, string) error
	// BotToken is the full Telegram Bot API token. Resolved from
	// config.toml via env:TELEGRAM_BOT_TOKEN or similar.
	BotToken string

	// QueueBurstWindow / QueueBurstReset tune the window a bursting
	// conversation earns under smart. Zero takes the defaults.
	QueueBurstWindow time.Duration
	QueueBurstReset  time.Duration

	// RelatednessJudge is consulted by queue_mode = "smart" to decide
	// whether an arriving message continues the one being collected.
	// Nil makes smart behave as debounce.
	RelatednessJudge RelatednessJudge

	// IncomingDir is where inbound attachments are written. Empty →
	// DefaultIncomingDownloadDir. The vision/audio/pdf builtins read
	// from the SAME value, so a file landing somewhere the agent may
	// not look is not expressible.
	IncomingDir string

	// Notices appends operator notices to outbound replies. Nil
	// disables them entirely, which is what a deployment that never
	// opted this channel in gets.
	Notices *Notices

	// TaskApprovals shares owner decisions with REST without exposing execution claims.
	TaskApprovals TaskApprovalAPI

	// QueueMode and QueueDebounce configure per-conversation turn
	// serialisation. Zero value is QueueSerial, which is both the
	// safe default and the one that drops nothing.
	QueueMode     QueueMode
	QueueDebounce time.Duration

	// Leaser adds cluster-wide turn ownership on top of the in-process
	// queue. Nil is correct for a single node.
	Leaser SessionLeaser

	// ArtifactOpener resolves a produced file's reference to its
	// bytes. Nil means files a turn generates cannot be delivered —
	// the handler says so rather than dropping them silently.
	ArtifactOpener ArtifactOpener

	// TeamRouter picks the coordinator for this user. Nil leaves BotID empty.
	TeamRouter TeamRouter

	// Mode picks between webhook (inbound, default) and poll
	// (outbound). Empty → webhook for back-compat with Phase 6e
	// deployments.
	Mode TelegramMode

	// WebhookSecret is the random token supplied to Telegram via
	// setWebhook(secret_token=...). Every inbound update carries it
	// in the X-Telegram-Bot-Api-Secret-Token header; we reject any
	// request where it doesn't match. Required in webhook mode,
	// ignored in poll mode.
	WebhookSecret string

	// UserIDScopes maps Telegram user IDs to lobslaw security
	// scopes. Unknown users map to UnknownUserScope (or are rejected
	// when that's empty).
	UserIDScopes map[int64]string

	// Roles returns the policy roles the operator declared for a
	// channel user id, from [[user]] roles. Telegram has no token to
	// carry a `roles` claim the way REST does, so without this every
	// turn from this channel is role-less and no rule written against
	// subject = "role:…" can ever match it. Nil → no roles, which is
	// the correct reading of a deployment that declared none.
	Roles func(userID string) []string

	// Identity resolves a Telegram numeric id to the canonical
	// principal an operator bound it to. Nil keeps the channel's own
	// derived id, which is today's behaviour.
	Identity *identity.Resolver

	// Enrolments applies an operator-enrolment decision reached over
	// this channel. Nil disables channel approval; the CLI path still
	// works, so an enrolment is never stranded by this being unset.
	Enrolments EnrolmentDecider

	// UnknownUserScope is the scope assigned to unmapped user IDs.
	// Empty → reject unknown users with 403. Useful defaults:
	// "" (strict), "public" (open bot with least-privilege scope).
	UnknownUserScope string

	// DefaultBudget applies per message. Same field shape as the
	// REST channel.
	DefaultBudget turn.BudgetCaps

	// TypingInterval refreshes the typing indicator (Telegram
	// clears it at ~5s). 0 disables. Default 4s applied by
	// handleMessage when unset.
	TypingInterval time.Duration

	// Old corrections must not trigger new work.
	EditWindow time.Duration

	// InterimTimeout sends a "still working on this" message if
	// the turn exceeds this duration AND the SOUL's directness
	// score is low (chatty). 0 disables. Default 30s.
	InterimTimeout time.Duration

	// HardTimeout cancels the turn context and lets the agent's
	// forceSummaryReply produce a graceful user-visible wrap-up.
	// 0 disables. Default 90s.
	HardTimeout time.Duration

	// Soul supplies the current SoulConfig on demand. Used to gate
	// interim messages on EmotiveStyle.Directness — high directness
	// (>=7) means "no filler chatter", so interim messages are
	// suppressed. Nil → interim messages are universal.
	Soul func() *types.SoulConfig

	// Prompts is the confirmation-prompt registry (shared with REST
	// if configured there). When nil, NeedsConfirmation surfaces
	// as plain text (Phase 6e fallback). When set, the bot sends an
	// inline keyboard with Approve / Deny buttons; the button's
	// callback_data carries the prompt ID.
	Prompts Prompts

	// Learned exposes owner-scoped human review, never agent approval tools.
	Learned  LearnedReviews
	Calendar CalendarManagement
	GitHub   GitHubManagement

	// ConfirmationTTL mirrors RESTConfig.ConfirmationTTL. 0 → 5min.
	ConfirmationTTL time.Duration

	// HTTPClient is the client used to POST replies back to the
	// Telegram Bot API. Nil → a new http.Client with 30s timeout.
	// Injectable for tests that want to intercept the reply path.
	HTTPClient *http.Client

	// APIBase is the Telegram Bot API URL. Default
	// "https://api.telegram.org". Overridable for tests that use
	// an httptest.Server.
	APIBase string

	// Logger is used for structured log output. Nil → slog.Default().
	Logger *slog.Logger

	// Gate, when non-nil, restricts the long-poll loop to nodes that
	// own the "telegram-poll" singleton — typically the raft leader.
	// Nil → poll unconditionally (single-node / gateway-only setups).
	Gate singleton.Gate

	// ChannelState persists the Telegram update_id offset across
	// restarts. Without it every restart calls getUpdates(offset=0),
	// Telegram replays its 24h backlog, the agent re-processes every
	// recent message including request-completion replies, and the
	// user gets duplicate commitments + duplicate replies. Nil → no
	// persistence (the legacy in-memory-only behaviour, fine for
	// tests + ephemeral single-shot runs).
	ChannelState ChannelStateStore

	// Sessions is the durable conversation transcript store. Nil
	// leaves the handler on its in-memory buffer — conversations then
	// reset on restart, as they did before sessions existed.
	Sessions SessionStore

	// Compactor folds aged-out conversation into a running summary.
	// Nil disables compaction.
	Compactor SessionCompactor

	// Conversation tunes replay depth and the degraded-mode cache.
	Conversation ConversationConfig

	// Approvals records "approve for the rest of this chat" grants.
	// The executor consults the same instance, so a grant recorded
	// here suppresses the next prompt for that operation. Nil leaves
	// every confirmation one-shot.
	Approvals SessionApprover

	// ApprovalRules mints the permanent rule behind "always". Nil
	// hides the button rather than showing one that does nothing —
	// a node without raft has nowhere to record a lasting grant.
	ApprovalRules *policy.ApprovalRules

	// SessionGrants backs /grants. Nil leaves the command
	// unregistered rather than answering "none" on a node that
	// cannot answer at all.
	SessionGrants SessionGrants
	ProfileMemory ProfileMemory

	// CommandAuthorizer gates slash commands through the policy engine.
	// Nil refuses every command rather than allowing them: a command is
	// a privileged operation, and an unwired authorizer is an
	// incomplete deployment, not a permissive one.
	CommandAuthorizer CommandAuthorizer
}

// grantSubject is the policy subject a permanent grant binds to.
//
// Read from the turn's claims rather than from the callback payload:
// the callback is attacker-shaped input, and a subject taken from it
// would let a crafted tap mint a rule for somebody else.
//
// KNOWN HAZARD, and not one "always" introduces: for Telegram this
// identity is the @username when the user has one, which is
// reassignable. A rename orphans the grant (safe), and whoever claims
// the freed handle next inherits it (not safe). The same is true of
// every operator-authored `user:tg-@name` rule and of role assignment,
// so binding approvals to something else would be inconsistent without
// fixing the larger problem. Tracked as its own roadmap item.
// numericSubject is the "user:tg-<id>" form, which config can name
// because the numeric id is stable and visible in the Telegram
// console. Empty when there is no user to attribute.
func numericSubject(u *tgUser) string {
	if u == nil || u.ID == 0 {
		return ""
	}
	return "user:tg-" + strconv.FormatInt(u.ID, 10)
}

func grantSubject(claims *types.Claims) string {
	if claims == nil || claims.UserID == "" || claims.UserID == "tg-unknown" {
		return ""
	}
	return "user:" + claims.UserID
}

// ChannelStateStore is a minimal raft-backed key-value interface for
// gateway channels to persist resume state (Telegram update offset,
// REST cursors, webhook timestamps). Implemented by the memory
// package; gateway just consumes the contract.
type ChannelStateStore interface {
	Get(ctx context.Context, channel, key string) ([]byte, error)
	Put(ctx context.Context, channel, key string, value []byte) error
}

// TelegramHandler is the webhook receiver. Mounted on the REST
// server's mux at /telegram so HTTPS + port are shared. Stateless
// per request except for the HTTP client (connection pool).
type TelegramHandler struct {
	notificationMu         sync.Mutex
	notificationDispatchMu sync.Mutex
	notificationRetry      map[string]time.Time
	cfg                    TelegramConfig
	runner                 turn.Runner
	log                    *slog.Logger
	client                 *http.Client
	// pollTimeout is how long Telegram holds getUpdates open, and
	// pollSlack how much longer than that we wait before treating the
	// request as stalled. Fields rather than constants so a test can
	// drive a real deadline without waiting 25 seconds for one.
	pollTimeout time.Duration
	pollSlack   time.Duration
	// pollBackoff is the first wait after a failed getUpdates,
	// doubling from there. A field for the same reason the two above
	// are: a test that has to sit through a real one-second backoff
	// is a test whose deadline is a guess about CI hardware, and the
	// guess is what fails.
	pollBackoff time.Duration
	base        string

	// pendingScope remembers which operation each prompt is about, so
	// an "approve for this chat" tap can record a grant that matches.
	// Keyed by prompt id and drained by the same paths that drain
	// continuations.
	pendingScopeMu sync.Mutex
	pendingScope   map[string]scopedOperation

	// gate serialises turns per conversation. See turnqueue.go — in
	// webhook mode every update lands on its own net/http goroutine,
	// so without it two messages in one conversation run at once.
	gate *TurnGate
	// turns caps concurrent turns across chats; webhook updates arrive concurrently.
	turns lifecycle.Slots

	// inflightMu guards the de-dup cache. Telegram retries on
	// network errors; without dedup a tool invocation could run
	// twice for one user intent.
	inflightMu sync.Mutex
	seenUpdate map[int64]time.Time // update_id → first-seen time

	// conv is the per-chat conversation transcript feeding
	// ProcessMessageRequest.ConversationHistory: durable when a
	// session store is wired, in-memory otherwise.
	conv *conversationLog

	// commands is the shared runtime control surface, the same set
	// Slack dispatches. Built here so it can close over conv.
	commands *CommandSet
}

// Telegram Update / Message types — minimal subset we consume. The
// upstream API is huge; only model what the handler actually reads.

type tgUpdate struct {
	EditedMessage *tgMessage `json:"edited_message,omitempty"`
	UpdateID      int64      `json:"update_id"`
	Message       *tgMessage `json:"message,omitempty"`
	// CallbackQuery is populated for inline-keyboard taps (Phase 6f).
	CallbackQuery *tgCallbackQuery `json:"callback_query,omitempty"`
}

type tgMessage struct {
	ReplyToMessage *tgMessage      `json:"reply_to_message,omitempty"`
	MessageID      int64           `json:"message_id"`
	From           *tgUser         `json:"from,omitempty"`
	Chat           tgChat          `json:"chat"`
	Text           string          `json:"text,omitempty"`
	Caption        string          `json:"caption,omitempty"`
	Date           int64           `json:"date"`
	ForwardOrigin  json.RawMessage `json:"forward_origin,omitempty"`
	ViaBot         *tgUser         `json:"via_bot,omitempty"`

	// Media — presence (non-nil/non-empty) means the user sent
	// something we can't process as text yet. We acknowledge with a
	// friendly reply rather than silently dropping. Full vision /
	// audio handling (download + pass to a multi-modal model) is
	// deferred — see DEFERRED.md → "telegram media handling".
	Photo    []tgPhotoSize `json:"photo,omitempty"`
	Voice    *tgFileMeta   `json:"voice,omitempty"`
	Audio    *tgFileMeta   `json:"audio,omitempty"`
	Video    *tgFileMeta   `json:"video,omitempty"`
	Document *tgFileMeta   `json:"document,omitempty"`
	Sticker  *tgFileMeta   `json:"sticker,omitempty"`
}

// tgPhotoSize is one rendition of a photo Telegram delivered. The
// API returns multiple sizes; the largest is conventionally used.
type tgPhotoSize struct {
	FileID   string `json:"file_id"`
	FileSize int    `json:"file_size,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
}

// tgFileMeta is the minimal shape we read for non-photo media. We
// don't download anything from this today — the dispatcher just
// detects the field's presence to give a useful reply.
type tgFileMeta struct {
	FileID   string `json:"file_id"`
	MimeType string `json:"mime_type,omitempty"`
	FileSize int    `json:"file_size,omitempty"`
	Duration int    `json:"duration,omitempty"`
}

type tgUser struct {
	ID        int64  `json:"id"`
	Username  string `json:"username,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	IsBot     bool   `json:"is_bot,omitempty"`
}

type tgChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

// isSharedChat reports whether a chat has an audience beyond the
// person speaking. Telegram's own vocabulary: "private" is a 1:1 DM,
// everything else ("group", "supergroup", "channel") has onlookers.
//
// Defaulting the UNKNOWN type to shared is deliberate. The two ways to
// be wrong are not symmetric: treating a group as private leaks one
// person's recalled memories to everyone in it, while treating a DM as
// shared costs only some recall the speaker could have had. A type
// Telegram adds after this was written should land on the cheap side.
func isSharedChat(c tgChat) bool {
	return c.Type != "" && c.Type != "private"
}

type tgCallbackQuery struct {
	ID      string     `json:"id"`
	From    *tgUser    `json:"from,omitempty"`
	Message *tgMessage `json:"message,omitempty"`
	Data    string     `json:"data,omitempty"`
}

// NewTelegramHandler constructs a handler with injected dependencies.
// Fails at construction when BotToken or WebhookSecret is missing —
// neither is optional, and a misconfigured handler would either
// accept anyone's traffic or fail silently to reply.
func NewTelegramHandler(cfg TelegramConfig, runner turn.Runner) (*TelegramHandler, error) {
	if cfg.NotifyTasks {
		if cfg.ChannelState == nil {
			return nil, errors.New("telegram task notices require persistent channel state")
		}
		if cfg.ConsoleURL == "" {
			return nil, errors.New("telegram task notices require ui-web.public_url")
		}
		if err := config.ValidateConsolePublicURL(cfg.ConsoleURL); err != nil {
			return nil, err
		}
		if len(cfg.NotificationRecipients) == 0 {
			return nil, errors.New("telegram task notices require an enrolled numeric private-chat address")
		}
		for chat, owner := range cfg.NotificationRecipients {
			if chat <= 0 || !strings.HasPrefix(owner, "user:") {
				return nil, errors.New("telegram task notices require private chats bound to users")
			}
		}
	}
	if cfg.BotToken == "" {
		return nil, errors.New("telegram: BotToken required")
	}
	if cfg.Mode == "" {
		cfg.Mode = TelegramModeWebhook
	}
	if cfg.Mode == TelegramModeWebhook && cfg.WebhookSecret == "" {
		return nil, errors.New("telegram: WebhookSecret required in webhook mode (use setWebhook secret_token) — or set mode=poll")
	}
	if cfg.Mode != TelegramModeWebhook && cfg.Mode != TelegramModePoll {
		return nil, fmt.Errorf("telegram: unknown mode %q; want %q or %q",
			cfg.Mode, TelegramModeWebhook, TelegramModePoll)
	}
	if runner == nil {
		return nil, errors.New("telegram: runner required")
	}
	client := cfg.HTTPClient
	if client == nil {
		// Telegram poll + send traffic routes through egress under
		// role "gateway/telegram" — ACL is hardcoded to
		// api.telegram.org so a compromised process can't redirect
		// our bot's traffic to an attacker-controlled host.
		base := egress.For("gateway/telegram").HTTPClient()
		wrapped := *base
		wrapped.Timeout = telegramAPIRequestTimeout
		client = &wrapped
	}
	base := cfg.APIBase
	if base == "" {
		base = defaultTelegramAPIBase
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if rejectsUnknownUsers(cfg.UnknownUserScope) {
		cfg.UnknownUserScope = ""
		logger.Info("telegram: unknown users are rejected")
	}
	h := &TelegramHandler{
		notificationRetry: make(map[string]time.Time),
		cfg:               cfg,
		runner:            runner,
		log:               logger,
		client:            client,
		pollTimeout:       pollLongTimeout,
		pollSlack:         pollDeadlineSlack,
		pollBackoff:       pollInitialBackoff,
		base:              base,
		gate:              NewTurnGate(cfg.QueueMode, cfg.QueueDebounce, logger).WithLeaser(cfg.Leaser, 0).WithJudge(cfg.RelatednessJudge).WithBurst(cfg.QueueBurstWindow, cfg.QueueBurstReset),
		turns:             lifecycle.NewSlots(chatTurnMaxActive),
		pendingScope:      make(map[string]scopedOperation),
		seenUpdate:        make(map[int64]time.Time),
		conv:              newConversationLog(cfg.Sessions, cfg.Compactor, cfg.Conversation, logger),
	}
	h.commands = NewCommandSet(cfg.CommandAuthorizer, logger)
	RegisterBuiltinCommands(h.commands, h.conv)
	h.registerLearnedCommand()
	h.registerTaskCommand()
	h.registerCalendarCommand()
	h.registerGitHubCommand()
	// Nil leaves /grants unregistered — see RegisterGrantCommands.
	RegisterGrantCommands(h.commands, cfg.SessionGrants)
	registerProfileMemory(h.commands, cfg.ProfileMemory)
	return h, nil
}

// ServeHTTP is the webhook receiver. Methods other than POST get
// 405; missing or wrong secret-token header gets 401; unknown
// user (with UnknownUserScope empty) gets 403; bad JSON or unknown
// update shape gets 200 + empty ack so Telegram doesn't retry
// forever on a misformatted update (we log the oddity server-side
// instead).
func (h *TelegramHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Secret-token header — the webhook-auth mechanism. Empty header
	// or mismatch = reject with 401. We do a constant-time compare
	// against the configured secret to resist timing attacks.
	got := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if !constantTimeEq(got, h.cfg.WebhookSecret) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, telegramUpdateMaxBytes)
	var up tgUpdate
	if err := json.NewDecoder(r.Body).Decode(&up); err != nil {
		h.log.Warn("telegram: malformed update body",
			"err", err, "remote", r.RemoteAddr)
		// 200 OK on bad JSON — Telegram re-queues on non-2xx, and
		// a malformed update isn't going to un-malform on retry.
		w.WriteHeader(http.StatusOK)
		return
	}
	h.dispatchUpdate(r.Context(), &up)
	w.WriteHeader(http.StatusOK)
}

// handleMessage dispatches a text message to the agent and posts
// the reply back via sendMessage. Runs synchronously within the
// webhook handler so Telegram sees "OK" only after the reply has
// been sent — gives the bot API visibility into our reply latency
// via its internal metrics.
func (h *TelegramHandler) handleMessage(ctx context.Context, msg *tgMessage) {
	h.handleTurn(ctx, msg, false)
}

func (h *TelegramHandler) handleEdit(ctx context.Context, msg *tgMessage) {
	window := h.cfg.EditWindow
	if window <= 0 {
		window = DefaultTelegramEditWindow
	}
	if time.Since(time.Unix(msg.Date, 0)) > window {
		h.log.Debug("telegram: edit outside window ignored", "message_id", msg.MessageID, "chat_id", msg.Chat.ID)
		return
	}
	h.handleTurn(ctx, msg, true)
}

func (h *TelegramHandler) handleTurn(ctx context.Context, msg *tgMessage, supersede bool) {
	scope, ok := h.resolveScope(msg.From)
	if !ok {
		h.log.Warn("telegram: no scope authorised for user — dropping",
			"user_id", userIDOf(msg.From),
			"username", usernameOf(msg.From))
		// No reply — silent drop for unmapped users. Operators who
		// want a rejection message wire a narrow-scope bot.
		return
	}

	claims := &types.Claims{
		UserID: h.principalFor(ctx, msg.From),
		Scope:  scope,
	}
	claims.Roles = h.rolesFor(claims.UserID)
	turnID := "tg-" + strconv.FormatInt(msg.MessageID, 10)

	h.log.Debug("telegram: message received",
		"turn_id", turnID,
		"user_id", userIDOf(msg.From),
		"username", usernameOf(msg.From),
		"scope", scope,
		"text_len", len(msg.Text))

	sessionRef := SessionRef{
		Channel:   "telegram",
		ChannelID: strconv.FormatInt(msg.Chat.ID, 10),
		UserID:    claims.UserID,
	}
	notification, err := h.notificationReply(ctx, msg, canonicalUserPrincipal(claims.UserID))
	if err != nil {
		h.log.Warn("telegram: notification reply refused", "err", err)
		h.sendText(msg.Chat.ID, "I couldn't verify the context of that notification. Please open its web-console link.")
		return
	}
	if notification != nil {
		sessionRef.ChannelID += ".notice." + notification.ThreadID
	}
	// Before the gate: a command is not a turn. It must not take a
	// lease, load a transcript, or reach the model — /new in particular
	// would otherwise queue behind the very conversation it exists to
	// discard.
	profileDM := verifiedTelegramProfileDM(msg)
	if !supersede && h.handleCommand(ctx, msg.Chat.ID, turnText(msg), CommandRequest{
		Claims:    claims,
		Session:   sessionRef,
		Shared:    isSharedChat(msg.Chat),
		profileDM: profileDM && len(msg.ForwardOrigin) == 0 && msg.ViaBot == nil,
	}) {
		return
	}

	// Everything from here to the Append below is one turn, and two
	// of them on the same chat must not overlap: both would Load the
	// same prior history and both would Append it, interleaving the
	// transcript. In webhook mode each update arrives on its own
	// net/http goroutine, so that is the normal case, not a rare one.
	// Media is never folded: the queue merges text only (#455).
	var lease *Lease
	var disposition Disposition
	if supersede {
		lease, disposition = h.gate.acquireContinuation(ctx, cacheKey(sessionRef), turnID)
	} else {
		lease, disposition = h.gate.acquire(ctx, cacheKey(sessionRef), turnID, turnText(msg), messageHasMedia(msg))
	}
	switch disposition {
	case Folded:
		// Another turn absorbed this message and will answer for it.
		h.log.Debug("telegram: message folded into an in-flight turn",
			"turn_id", turnID, "chat_id", msg.Chat.ID)
		return
	case Dropped:
		h.log.Info("telegram: message dropped by queue policy",
			"turn_id", turnID, "chat_id", msg.Chat.ID, "mode", h.gate.Mode())
		if h.gate.Mode() == QueueOff {
			// Only "off" owes the user an explanation. Under "latest"
			// the message was overtaken by a newer one from the same
			// person, who is about to get an answer anyway.
			h.sendText(msg.Chat.ID, "Still working on your previous message — send that again once I've replied.")
		}
		return
	}
	defer lease.Release()
	ctx = lease.Context()
	// Approval resumes bypass this cap: an approved action must never be dropped.
	if !h.turns.TryAcquire() {
		h.log.Warn("telegram: turn capacity reached; asking the user to retry", "turn_id", turnID, "chat_id", msg.Chat.ID)
		h.sendText(msg.Chat.ID, turnCapacityReply)
		return
	}
	defer h.turns.Release()

	prior, turnID, ok := h.prepareTurnReplay(ctx, msg, sessionRef, turnID, lease.BatchTurnIDs, supersede)
	if !ok {
		return
	}
	h.log.Debug("telegram: conversation history loaded",
		"turn_id", turnID,
		"chat_id", msg.Chat.ID,
		"prior_turns", len(prior.Messages),
		"summarised", prior.Summary != "")

	// Convert wire format → channel-agnostic IncomingMessage and
	// download any attachments to /workspace/incoming/<turn>/ so
	// the agent's MCP tools (e.g. minimax.image_understanding) can
	// open them by path. Best-effort: a download failure on one
	// attachment doesn't fail the turn.
	im := telegramMessageToIncoming(msg)
	if err := h.downloadTurnAttachments(ctx, turnID, &im, supersede); err != nil {
		h.log.Warn("telegram: attachment download dir prep failed", "err", err, "turn_id", turnID)
	}

	// When the user sent media-only (no text), use the caption as
	// the message body so the agent has something to anchor on.
	// Falls back to a stub the agent can interpret as "user sent
	// just media; do something useful with it".
	// lease.Batch is this message plus anything folded into it while
	// it waited. Using msg alone here would silently drop the
	// fragments the gate promised to answer.
	body := strings.Join(lease.Batch, "\n")
	if supersede {
		body = turnText(msg)
	}
	if body == "" && im.HasMedia() {
		body = "(no caption — please inspect the attached media and respond)"
	}

	userID := claims.UserID
	channelID := strconv.FormatInt(msg.Chat.ID, 10)
	agentReq := turn.Request{
		Message:             body,
		Attachments:         im.Attachments,
		Claims:              claims,
		TurnID:              turnID,
		Caps:                h.cfg.DefaultBudget,
		ConversationHistory: prior.Messages,
		ConversationSummary: prior.Summary,
		UntrustedExposure:   prior.UntrustedExposure,
		ConnectorProvenance: prior.ConnectorProvenance,
		Channel:             "telegram",
		ChannelID:           channelID,
		SharedConversation:  isSharedChat(msg.Chat),
		BotID:               resolveTeamBot(ctx, h.cfg.TeamRouter, "telegram", channelID, userID),
	}
	if notification != nil {
		agentReq.BotID = notification.BotID
		agentReq.Principal = identity.Bot(notification.BotID)
		agentReq.ChannelID = sessionRef.ChannelID
		contextNote := "The user is replying to a notification from you. Discuss the referenced work; this reply is not an approval of a pending operation. Task decisions are made through the web console. The notification may describe an earlier state; use inbox_read for current evidence when needed.\n"
		contextNote += promptgen.WrapContext([]promptgen.ContextBlock{{Source: "notification-context", Trust: promptgen.TrustUntrusted, Content: notification.Context}})
		agentReq.ConversationHistory = append([]turn.Message{{Role: "system", Content: contextNote}}, prior.Messages...)
	}
	if h.cfg.ProfileMemory != nil && !profileDM {
		agentReq.SharedConversation = true
	}

	var profile *ProfileTurn
	if notification == nil && profileDM && msg.ViaBot == nil &&
		msg.MessageID > 0 && len(msg.ForwardOrigin) == 0 && !messageHasMedia(msg) &&
		(supersede || len(lease.Batch) <= 1) {
		profile = profileTurn(ctx, h.cfg.ProfileMemory, agentReq, msg.Text, uint64(msg.MessageID), msg.Date)
	}

	// Wrap the agent call with the responsiveness guards: typing
	// indicator keep-alive, interim "still working" message (if
	// SOUL personality allows), and a hard-timeout context that
	// triggers forceSummaryReply inside the agent rather than
	// silent failure.
	turnCtx, cleanup := h.startResponsivenessGuards(ctx, msg.Chat.ID)
	defer cleanup()

	resp, err := h.runner.Run(turnCtx, agentReq)
	err = leaseExecutionError(turnCtx, err)
	if err != nil {
		h.log.Error("telegram: agent error",
			"turn_id", turnID, "err", err)
		h.sendText(msg.Chat.ID, classifyAgentError(err))
		return
	}

	// Surface policy denials to the user directly — these are
	// otherwise opaque (LLM may or may not narrate them). Emit one
	// interstitial per denial so the user sees exactly what was
	// blocked and why.
	h.notifyPolicyDenials(msg.Chat.ID, resp.ToolCalls)

	// Persist the FULL message thread from this turn (user message,
	// every intermediate assistant with tool_calls, every tool
	// result, and the final assistant reply). Without this the bot
	// has no record of its own actions on follow-up turns — leading
	// to the "I don't have a web fetch tool" lie when the user asks
	// "why did you do X" after a turn that DID do X. Cap is on
	// total messages (not turns) so a single multi-tool turn
	// doesn't permanently swamp the buffer; oldest messages drop
	// when the cap is hit.
	if newTurn := newTurnMessages(resp.Messages, resp.TurnStartIndex); len(newTurn) > 0 {
		appendProfileTurn(ctx, h.conv, sessionRef, turnID, newTurn, supersede, profile, resp)
	}

	switch {
	case resp.NeedsConfirmation && h.cfg.Prompts != nil:
		// No return: files the turn made before pausing go with the prompt, as the resume never has them.
		h.sendConfirmationKeyboard(msg.Chat.ID, agentReq, resp, sessionRef)
	case resp.NeedsConfirmation:
		// Fallback: no registry wired — render the reason as plain text.
		h.sendText(msg.Chat.ID, "Confirmation required: "+resp.ConfirmationReason)
	case resp.Reply == "":
		h.sendText(msg.Chat.ID, "(empty reply)")
	case notification != nil:
		if err := h.sendNotificationReply(ctx, msg.Chat.ID, msg.MessageID, resp.Reply, *notification); err != nil {
			h.log.Warn("telegram: contextual reply delivery failed", "err", err)
		}
	case supersede:
		h.postJSON("sendMessage", map[string]any{"chat_id": msg.Chat.ID, "text": resp.Reply, "reply_to_message_id": msg.MessageID})
	case isSharedChat(msg.Chat):
		// No notice in a group. The nudge says how many proposals the
		// OPERATOR has waiting — their queue, not the group's — and the
		// subject allowlist only decides who may be told, never who is
		// standing behind them. cmd/lobslaw's own comment warns that a
		// channel allowlist alone "would tell a group chat what the
		// operator has pending"; the subject list narrows who triggers
		// it, not who reads it.
		h.sendText(msg.Chat.ID, resp.Reply)
	default:
		// Appended AFTER the transcript was persisted above, and to
		// the outbound text only. A notice recorded as an assistant
		// message is one the model reads next turn and reasons about —
		// at which point the agent is discussing its own pending
		// proposals with the user, and it is in the summary forever.
		// The numeric id travels alongside the principal: a user with
		// a Telegram username is attributed as "tg-@name", which no
		// config file can predict, while the id is what the operator
		// wrote down and what identity resolution is keyed on.
		reply := h.cfg.Notices.Append(ctx,
			"telegram", sessionRef.ChannelID, grantSubject(claims), resp.Reply,
			numericSubject(msg.From))
		h.sendNoticedReply(ctx, msg.Chat.ID, resp.Reply, reply)
	}
	// After the text: a file the turn produced is context for the
	// reply, not a replacement for it.
	h.SendAttachments(ctx, msg.Chat.ID, resp.Attachments, h.cfg.ArtifactOpener)
}

// sendNoticedReply sends a reply carrying the review-queue nudge, with a
// review button when the nudge points at /learned.
func (h *TelegramHandler) sendNoticedReply(ctx context.Context, chatID int64, plain, noticed string) {
	if h.cfg.Learned == nil || noticed == plain || !strings.Contains(strings.TrimPrefix(noticed, plain), "/learned") {
		h.sendText(chatID, noticed)
		return
	}
	if err := h.botPost(ctx, "sendMessage", map[string]any{"chat_id": chatID, "text": noticed, "reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{{{"text": "Review pending skills", "callback_data": "learned:list:1"}}}}}); err != nil {
		h.log.Warn("telegram: review notice delivery failed", "err", err)
		h.sendText(chatID, noticed)
	}
}

// sendConfirmationKeyboard registers a prompt in the shared
// registry and sends a sendMessage with an inline keyboard whose
// buttons carry the prompt ID as callback_data. The user's tap
// fires a callback_query update; handleCallbackQuery resolves the
// registry entry accordingly.
//
// The reply_markup shape matches Telegram's InlineKeyboardMarkup:
// {"inline_keyboard": [[{text, callback_data}, ...]]}. Callback
// data is prefixed "prompt:approve:<id>" / "prompt:deny:<id>" so
// the handler can parse the verb + id without a separate mapping.
// promptTTL is how long a Telegram button stays usable.
func (h *TelegramHandler) promptTTL() time.Duration {
	if h.cfg.ConfirmationTTL > 0 {
		return h.cfg.ConfirmationTTL
	}
	return DefaultPromptTTL
}

func (h *TelegramHandler) sendConfirmationKeyboard(chatID int64, req turn.Request, resp *turn.Response, session SessionRef) {
	ttl := h.promptTTL()
	// The paused turn rides on the prompt itself. It used to live in a
	// Go map on this handler, which is why an approval after a restart
	// could only tell the user to send it again, and why a tap that
	// reached a different node did nothing at all.
	p, err := h.cfg.Prompts.Create(NewPrompt{
		TurnID:       req.TurnID,
		SessionID:    session.ChannelID,
		Reason:       resp.ConfirmationReason,
		Channel:      "telegram",
		ChannelID:    strconv.FormatInt(chatID, 10),
		TTL:          ttl,
		Action:       resp.ConfirmationAction,
		Resource:     resp.ConfirmationResource,
		Continuation: &Continuation{Request: continuationRequest(req, resp), Messages: resp.Messages},
		// Who may answer. Captured here rather than read off the tap,
		// for the same reason the "always" subject is: a callback is
		// attacker-shaped input and the turn that raised the question
		// is not.
		RaisedFor: session.UserID,
	})
	if err != nil {
		h.log.Error("telegram: prompt registration failed", "err", err)
		h.sendText(chatID, "Confirmation required: "+resp.ConfirmationReason)
		return
	}

	buttons := []map[string]string{
		{"text": "Approve once", "callback_data": "prompt:approve:" + p.ID},
	}
	// "for this chat" is offered only when a policy rule asked AND the
	// answer is worth remembering. A budget confirmation is about
	// spend, not an operation, so there is nothing coherent to remember
	// — and a button that silenced future budget warnings would be the
	// last thing an operator wants on that particular prompt. A shell
	// command with no stable form is the other case: policy evaluates
	// it, but no grant could name it, so remembering is not on offer.
	perCommand := resp.ConfirmationAction != "" && resp.ConfirmationResource != "" && resp.ConfirmationGrantable
	// The tier offer does NOT require grantability, and that is the
	// whole point of it. The commands with no stable form to remember
	// are exactly the ones an environment-probing agent produces, so
	// the per-command button is missing precisely when the repetition
	// is worst. A tier is nameable even when the command is not.
	perTier := resp.ConfirmationAction != "" && riskGrantOffered(resp.ConfirmationLabels)

	if perCommand || perTier {
		subject := grantSubject(req.Claims)
		h.pendingScopeMu.Lock()
		h.pendingScope[p.ID] = scopedOperation{
			action:   resp.ConfirmationAction,
			resource: resp.ConfirmationResource,
			subject:  subject,
			labels:   resp.ConfirmationLabels,
		}
		h.pendingScopeMu.Unlock()
		time.AfterFunc(time.Until(p.ExpiresAt), func() {
			h.takePendingScope(p.ID)
		})

		if perCommand {
			buttons = append(buttons, map[string]string{
				"text": "Approve for this chat", "callback_data": "prompt:approve-session:" + p.ID,
			})
		}
		if perTier {
			buttons = append(buttons, map[string]string{
				"text":          riskGrantLabel(resp.ConfirmationLabels),
				"callback_data": "prompt:approve-session-risk:" + p.ID,
			})
		}
		// "Always" is offered only when there is a principal to bind it
		// to and somewhere to record it. Nil ApprovalRules hides the
		// button rather than showing one that silently does nothing.
		if perCommand && subject != "" && h.cfg.ApprovalRules != nil {
			buttons = append(buttons, map[string]string{
				"text": "Always allow", "callback_data": "prompt:approve-always:" + p.ID,
			})
		}
	}
	buttons = append(buttons, map[string]string{
		"text": "Deny", "callback_data": "prompt:deny:" + p.ID,
	})

	h.postJSON("sendMessage", map[string]any{
		"chat_id":      chatID,
		"text":         "Confirmation required: " + resp.ConfirmationReason,
		"reply_markup": map[string]any{"inline_keyboard": keyboardRows(buttons)},
	})
}

// mayResolve reports whether this tap is allowed to answer this
// prompt.
//
// A prompt id is 128 bits of randomness, which makes it unguessable —
// but unguessable is not the same as authorised. The button is
// rendered into a chat, and in a group every member can see it and
// tap it. Without this check the person who answers a confirmation is
// simply whoever got there first.
//
// The comparison is principal-to-principal rather than raw id to raw
// id, so it survives an `identity rebind` and a renamed handle.
//
// Fails CLOSED. A prompt with no recorded audience is one this node
// cannot attribute an answer to, and guessing in favour of the tapper
// is the wrong way to be wrong about who approved something.
func (h *TelegramHandler) mayResolve(ctx context.Context, promptID string, q *tgCallbackQuery) bool {
	p, err := h.cfg.Prompts.Get(promptID)
	if errors.Is(err, ErrPromptNotFound) {
		return true // expired or reaped: Resolve fails and reports it, granting nothing
	}
	if err != nil || p == nil {
		return false // an owner that cannot be read cannot authorise a decision
	}
	if p.RaisedFor == "" || p.RaisedFor == types.AnonymousUserID {
		h.log.Warn("telegram: refusing a callback on a prompt with no recorded audience",
			"prompt", promptID)
		h.answerCallback(q, "This confirmation cannot be attributed to anyone; it was not applied.")
		return false
	}
	if q.From == nil {
		h.log.Warn("telegram: refusing an unattributed callback", "prompt", promptID)
		return false
	}
	if !h.isAudience(ctx, q.From, p.RaisedFor) {
		// Logged with both principals: somebody tapping a colleague's
		// confirmation is worth seeing, and it is indistinguishable
		// from an attack in the logs otherwise.
		h.log.Warn("telegram: refusing a callback from somebody the question was not asked of",
			"prompt", promptID, "tapped_by", h.principalFor(ctx, q.From), "raised_for", p.RaisedFor)
		h.answerCallback(q, "That confirmation was not for you.")
		return false
	}
	return true
}

// isAudience reports whether this user is who the question was asked
// of.
//
// Two comparisons, because tgUserIdentity is not stable across
// updates: it prefers the username and falls back to the numeric id,
// so the same person yields "tg-@alice" from a message that carried a
// username and "tg-1" from one that did not. A prompt raised from a
// context with only the id — an enrolment, where nobody has messaged
// us — would otherwise refuse the very person it was raised for.
//
// Widening to the numeric form admits nobody extra: the id is the
// stable identity underneath, and a different user matches neither.
func (h *TelegramHandler) isAudience(ctx context.Context, u *tgUser, raisedFor string) bool {
	if raisedFor == "" || raisedFor == types.AnonymousUserID || u == nil {
		return false
	}
	if h.principalFor(ctx, u) == raisedFor {
		return true
	}
	return "tg-"+strconv.FormatInt(u.ID, 10) == raisedFor
}

// answerCallback surfaces a refusal on the tapper's own screen.
//
// Silence would read as a broken button and invite retrying, which is
// the worst outcome: the person keeps tapping and the person who can
// actually answer never learns there is a question waiting.
func (h *TelegramHandler) answerCallback(q *tgCallbackQuery, text string) {
	if q.Message == nil {
		return
	}
	h.sendText(q.Message.Chat.ID, text)
}

// handleCallbackQuery resolves a pending prompt based on the
// callback_data tag format "prompt:<verb>:<id>" produced by
// sendConfirmationKeyboard. Any other callback_data shape is
// logged + ignored (forward-compatible with future button types).
//
// The tap is acknowledged with answerCallbackQuery so Telegram
// removes the "loading" spinner on the user's side; the resolution
// outcome is surfaced via a plain sendMessage confirmation.
func (h *TelegramHandler) handleCallbackQuery(ctx context.Context, q *tgCallbackQuery) {
	// Always ack the callback so the client UI stops spinning.
	defer h.postJSON("answerCallbackQuery", map[string]any{
		"callback_query_id": q.ID,
	})

	if strings.HasPrefix(q.Data, "cal:") {
		h.handleCalendarCallback(ctx, q)
		return
	}
	if strings.HasPrefix(q.Data, "learned:") {
		h.handleLearnedCallback(ctx, q)
		return
	}
	if strings.HasPrefix(q.Data, "task:") {
		h.handleTaskCallback(ctx, q)
		return
	}

	parts := strings.SplitN(q.Data, ":", 3)
	if len(parts) != 3 || parts[0] != "prompt" {
		h.log.Debug("telegram: unhandled callback_data shape", "data", q.Data)
		return
	}
	verb, promptID := parts[1], parts[2]

	if h.cfg.Prompts == nil {
		h.log.Warn("telegram: callback arrived but no prompt registry configured")
		return
	}

	if !h.mayResolve(ctx, promptID, q) {
		return
	}
	resumeCtx := ctx
	var callbackLease *Lease
	if p, err := h.cfg.Prompts.Get(promptID); err == nil && p.Continuation != nil {
		var disposition Disposition
		callbackLease, disposition = h.gate.acquireContinuation(ctx, cacheKey(resumeSessionForTelegram(p)), p.TurnID)
		if disposition != Admitted {
			return
		}
		defer callbackLease.Release()
		ctx = callbackLease.Context()
	}
	// Read again after the gate: the prompt may have changed while this tap waited.
	if p, err := h.cfg.Prompts.Get(promptID); err == nil {
		if p.Decision != PromptPending {
			h.answerCallback(q, resolveFailureReply(ErrPromptResolved))
			return
		}
		if strings.HasPrefix(p.Action, "learned:") || p.Action == "calendar:ui" {
			h.answerCallback(q, "Use the skill review buttons or reopen /learned.")
			return
		}
		if p.Action == taskReviewAction {
			h.answerCallback(q, "Use the task buttons or reopen /tasks.")
			return
		}
	}

	// Whatever the verb, this prompt is finished after this tap, so its
	// remembered operation goes. The grant helpers take it first when
	// they need it; this drains the rest — a plain "approve", a "deny",
	// or a grant that could not be recorded. Without it the map only
	// ever grew, keyed by prompts nobody will tap again.
	defer h.takePendingScope(promptID)

	var decision PromptDecision
	var scope PromptScope
	outcome, ok := resolvePromptVerb(verb, grantFns{
		session:     func() string { return h.grantForSession(ctx, promptID, q) },
		sessionRisk: func() string { return h.grantForRisk(ctx, promptID, q) },
		always:      func() string { return h.grantAlways(ctx, promptID, q) },
		noun:        "chat",
	})
	if !ok {
		h.log.Debug("telegram: unknown prompt verb", "verb", verb, "data", q.Data)
		return
	}
	decision, scope, reply := outcome.Decision, outcome.Scope, outcome.Reply

	// Read before resolving. Resolve is a CAS that can lose to another
	// node, and the loser must not consume the turn it did not win.
	prompt, getErr := h.cfg.Prompts.Get(promptID)

	if err := h.cfg.Prompts.Resolve(promptID, decision, scope); err != nil {
		h.log.Error("telegram: resolve failed", "err", err, "id", promptID)
		reply = resolveFailureReply(err)
		if q.Message != nil {
			h.sendText(q.Message.Chat.ID, reply)
		}
		return
	}

	if q.Message != nil {
		h.sendText(q.Message.Chat.ID, reply)
	}
	// An enrolment answer goes somewhere other than a paused turn.
	// Handled before the continuation branch below, and for DENIED as
	// well as approved: refusing a request has to actually close it,
	// or the laptop keeps polling a question somebody already said no
	// to.
	if getErr == nil && prompt != nil && prompt.Enrolment != "" {
		h.applyEnrolmentDecision(ctx, prompt, decision == PromptApproved,
			h.principalFor(ctx, q.From))
		return
	}

	if decision == PromptDenied {
		return
	}

	if getErr != nil || prompt == nil || prompt.Continuation == nil {
		// Approved, but there is no turn to resume. Under the old
		// in-process map this was the ordinary outcome of a restart;
		// now it means the prompt was raised without one, or the
		// record was purged between the read and the resolve.
		h.log.Warn("telegram: approve with no continuation",
			"prompt_id", promptID, "err", getErr)
		if q.Message != nil {
			h.sendText(q.Message.Chat.ID, "I've lost track of that turn — send it again.")
		}
		return
	}
	callbackLease.Release()
	h.resumeAfterApproval(resumeCtx, prompt)
}

// resumeSessionForTelegram is the conversation a resumed leg runs in.
//
// UserID carries through from the prompt, and that is the whole point:
// the resumed leg can raise a SECOND confirmation, and
// sendConfirmationKeyboard stamps RaisedFor from this field. Left
// empty, that prompt is attributable to nobody, mayResolve refuses
// every tap — including from the person it was asked of, who is told
// "This confirmation cannot be attributed to anyone" — and a turn
// approved once has no ending but its TTL.
//
// It also keeps the resumed leg's messages attributed when they are
// appended to the conversation, rather than recording the tail of the
// turn as belonging to nobody.
func resumeSessionForTelegram(p *Prompt) SessionRef {
	return SessionRef{Channel: "telegram", ChannelID: p.SessionID, UserID: p.RaisedFor}
}

// resumeAfterApproval re-enters the agent loop with a relaxed
// budget and sends the final reply (or a new keyboard if another
// confirmation is needed) back to the originating chat. Kept as a
// method so callers can also invoke it from tests.
func (h *TelegramHandler) resumeAfterApproval(ctx context.Context, p *Prompt) {
	cont := p.Continuation
	chatID, err := strconv.ParseInt(p.ChannelID, 10, 64)
	if err != nil {
		h.log.Error("telegram: prompt carries no usable chat id",
			"prompt_id", p.ID, "channel_id", p.ChannelID)
		return
	}
	session := resumeSessionForTelegram(p)

	lease, disposition := h.gate.acquireContinuation(ctx, cacheKey(session), p.TurnID)
	if disposition != Admitted {
		h.log.Warn("telegram: continuation admission failed", "prompt_id", p.ID, "err", ctx.Err())
		h.sendText(chatID, "I couldn't carry on with that after your approval — send it again.")
		return
	}
	defer lease.Release()
	ctx = lease.Context()

	if !approvalCurrent(h.cfg.Prompts, p.ID) {
		h.log.Debug("telegram: stale continuation refused", "prompt_id", p.ID)
		return
	}

	// Tools stay nil: fillDefaults populates them from the resuming
	// node's own registry. Serialising them onto the record would let
	// a definition outlive the redeploy that changed it.
	cont.Request.TurnID = p.TurnID
	cont.Request.Channel = "telegram"
	cont.Request.ChannelID = p.ChannelID
	// Telegram group/supergroup IDs are negative. Recover the audience
	// from the original prompt, even when the checkpoint predates a restart.
	cont.RestoreAudience(chatID < 0)

	// The policy equivalent of Relax: carry the answer into the resumed
	// turn. Taken from the prompt record rather than the callback, which
	// is attacker-shaped input. Without it an "Approve" resumes into the
	// same rule and asks again. Budget caps are lifted inside Runner.Resume.
	ctx = turn.WithTurnApproval(ctx, p.Action, p.Resource)
	resp, err := h.runner.Resume(ctx, cont.Request, cont.Messages)
	err = leaseExecutionError(ctx, err)
	if err != nil {
		h.log.Error("telegram: resume failed",
			"turn_id", cont.Request.TurnID, "err", err)
		h.sendText(chatID, classifyAgentError(err))
		return
	}

	// Record only what the resumed leg added. Everything up to the
	// confirmation was persisted when the turn first stopped, and
	// ResumeFromConfirmation sets TurnStartIndex to the end of what
	// it was handed — so this appends exactly the new tail.
	if newTurn := newTurnMessages(resp.Messages, resp.TurnStartIndex); len(newTurn) > 0 {
		appendProfileTurn(ctx, h.conv, session, cont.Request.TurnID, newTurn, false, resumeProfileTurn(h.cfg.ProfileMemory, cont.Request), resp)
	}

	switch {
	case resp.NeedsConfirmation:
		h.sendConfirmationKeyboard(chatID, cont.Request, resp, session)
	case resp.Reply == "":
		h.sendText(chatID, "(empty reply)")
	default:
		h.sendText(chatID, resp.Reply)
	}
	h.SendAttachments(ctx, chatID, resp.Attachments, h.cfg.ArtifactOpener)
}

// postJSON POSTs to a bot API method with a JSON body. Shared by
// sendText and the inline-keyboard paths.
func (h *TelegramHandler) postJSON(method string, body any) {
	payload, err := json.Marshal(body)
	if err != nil {
		h.log.Error("telegram: marshal "+method, "err", err)
		return
	}
	url := fmt.Sprintf("%s/bot%s/%s", h.base, h.cfg.BotToken, method)
	resp, err := h.client.Post(url, "application/json", bytes.NewReader(payload))
	if err != nil {
		h.log.Error("telegram: POST "+method+" failed", "err", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, telegramAPIErrorMaxBytes))
		h.log.Error("telegram: "+method+" non-2xx",
			"status", resp.StatusCode, "body", string(raw))
	}
}

// resolveScope admits a mapped Telegram scope or an allowed fallback, rejecting empty scopes.
func (h *TelegramHandler) resolveScope(from *tgUser) (string, bool) {
	if from == nil {
		return channelUserScope("", false, h.cfg.UnknownUserScope)
	}
	scope, mapped := h.cfg.UserIDScopes[from.ID]
	return channelUserScope(scope, mapped, h.cfg.UnknownUserScope)
}

// rolesFor looks up the declared roles for a channel user id. Kept
// separate from resolveScope because the two answer different
// questions: scope is the permission tier the channel assigns, roles
// are what the operator said about the person.
func (h *TelegramHandler) rolesFor(userID string) []string {
	if h.cfg.Roles == nil {
		return nil
	}
	return h.cfg.Roles(userID)
}

// Send is the public proactive-message entry point. Identical to
// sendText except errors propagate to the caller instead of being
// logged and swallowed. Used by the compute-layer notify_telegram
// builtin so scheduled tasks can deliver replies to chats they
// weren't invoked from. Safe to call concurrently — the underlying
// http.Client is a pool.
func (h *TelegramHandler) Send(chatID int64, text string) (retErr error) {
	defer func() { retErr = logging.SafeError(retErr) }()
	body := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("telegram: marshal sendMessage: %w", err)
	}
	url := fmt.Sprintf("%s/bot%s/sendMessage", h.base, h.cfg.BotToken)
	resp, err := h.client.Post(url, "application/json", bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("telegram: POST sendMessage: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, telegramAPIErrorMaxBytes))
		return fmt.Errorf("telegram: sendMessage non-2xx (HTTP %d): %s", resp.StatusCode, string(raw))
	}
	return nil
}

func (h *TelegramHandler) sendText(chatID int64, text string) {
	body := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		h.log.Error("telegram: marshal sendMessage body", "err", err)
		return
	}
	url := fmt.Sprintf("%s/bot%s/sendMessage", h.base, h.cfg.BotToken)
	resp, err := h.client.Post(url, "application/json", bytes.NewReader(payload))
	if err != nil {
		h.log.Error("telegram: POST sendMessage failed", "err", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, telegramAPIErrorMaxBytes))
		h.log.Error("telegram: sendMessage non-2xx",
			"status", resp.StatusCode, "body", string(raw))
	}
}

// firstSeen returns true if update_id is new. Entries older than
// 5 minutes are reaped during the check so the map stays bounded.
func (h *TelegramHandler) firstSeen(updateID int64) bool {
	h.inflightMu.Lock()
	defer h.inflightMu.Unlock()

	// Opportunistic reap. O(n) across every call which is fine for
	// personal-scale bots (tens of updates/minute at most); upgrade
	// to a proper LRU if a deployment ever hits tens of thousands.
	now := time.Now()
	for id, t := range h.seenUpdate {
		if now.Sub(t) > telegramUnknownUserDedupTTL {
			delete(h.seenUpdate, id)
		}
	}

	if _, seen := h.seenUpdate[updateID]; seen {
		return false
	}
	h.seenUpdate[updateID] = now
	return true
}

// constantTimeEq is a timing-attack-resistant string compare.
// Avoids subtle.ConstantTimeCompare's requirement that both slices
// be equal length (we want a mismatch-on-length to also be
// constant time w.r.t. the matching prefix).
func constantTimeEq(a, b string) bool {
	if len(a) != len(b) {
		// Length mismatch: we can't XOR byte pairs (b is a different
		// length — indexing b[i] here would panic or, worse, compare
		// against the wrong bytes). Still touch every byte of a so
		// this branch takes time proportional to len(a), matching
		// the equal-length branch's work shape. The write to acc
		// (never compared later) is only there to prevent a future
		// compiler from deciding the whole loop is dead code.
		var acc byte
		for i := 0; i < len(a); i++ {
			acc |= a[i]
		}
		_ = acc
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

// Helpers for nil-safe user extraction.
// principalFor resolves who this message is from, preferring the
// operator's binding for the sender's numeric id over the id Telegram
// hands us.
//
// This is the only place with the raw numeric id, which is why it
// resolves here rather than downstream. tgUserIdentity prefers the
// @username, and a username is reassignable: bound to it, a rename
// orphans somebody's history and grants, and whoever claims the freed
// handle inherits them.
//
// Falls back to tgUserIdentity when nothing is bound, so a deployment
// that declares no [[user]] channels behaves exactly as before and a
// new person can still talk to the bot without an operator editing a
// file first.
func (h *TelegramHandler) principalFor(ctx context.Context, u *tgUser) string {
	fallback := tgUserIdentity(u)
	if h.cfg.Identity == nil || u == nil || u.ID == 0 {
		return fallback
	}
	principal, err := h.cfg.Identity.ResolveChannel(ctx, "telegram",
		strconv.FormatInt(u.ID, 10), fallback)
	if err != nil {
		// Logged, never fatal. A lookup outage must not reassign
		// somebody's identity or lock them out of their own history.
		h.log.Warn("telegram: identity lookup failed; using the channel id",
			"telegram_user_id", u.ID, "err", err)
	}
	if principal.IsZero() {
		return fallback
	}
	if principal.ID() == "" || principal.ID() == types.AnonymousUserID {
		return fallback // a binding onto a reserved id never yields that identity
	}
	return principal.ID()
}

func tgUserIdentity(u *tgUser) string {
	if u == nil {
		return "tg-unknown"
	}
	if u.Username != "" {
		return "tg-@" + u.Username
	}
	return "tg-" + strconv.FormatInt(u.ID, 10)
}

func userIDOf(u *tgUser) int64 {
	if u == nil {
		return 0
	}
	return u.ID
}

func usernameOf(u *tgUser) string {
	if u == nil {
		return ""
	}
	return strings.TrimSpace(u.Username)
}

// Mode returns the handler's active mode. Used by the gateway to
// decide whether to mount the webhook route or start the poll loop.
func (h *TelegramHandler) Mode() TelegramMode { return h.cfg.Mode }

// dispatchUpdate is the post-decode path shared by the webhook
// ServeHTTP and the poll loop. Dedup + update-shape dispatch live
// here so both transports behave identically.
func (h *TelegramHandler) dispatchUpdate(ctx context.Context, up *tgUpdate) {
	if !h.firstSeen(up.UpdateID) {
		h.log.Info("telegram: duplicate update ignored", "update_id", up.UpdateID)
		return
	}
	switch {
	case up.EditedMessage != nil:
		h.handleEdit(ctx, up.EditedMessage)
	case up.Message != nil && (up.Message.Text != "" || messageHasMedia(up.Message)):
		// Text, caption-with-media, and media-only all route to the
		// agent. The agent sees attachment metadata + LocalPath
		// (after download) and decides whether to reply directly or
		// call an MCP tool (e.g. minimax.image_understanding) to
		// inspect the media.
		h.handleMessage(ctx, up.Message)
	case up.CallbackQuery != nil:
		h.handleCallbackQuery(ctx, up.CallbackQuery)
	default:
		h.log.Debug("telegram: unsupported update shape", "update_id", up.UpdateID)
	}
}

// messageHasMedia reports whether the inbound carries any of the
// attachment fields lobslaw recognises. Caption-without-media is
// treated as text via the empty Text branch above; this only fires
// when Text is empty AND a media field is present.
func messageHasMedia(m *tgMessage) bool {
	if m == nil {
		return false
	}
	return len(m.Photo) > 0 || m.Voice != nil || m.Audio != nil ||
		m.Video != nil || m.Document != nil || m.Sticker != nil
}

// telegramMessageToIncoming converts the wire format to the
// channel-agnostic IncomingMessage. Used today by the media path
// for friendly fallback; will become the entry to handleMessage as
// the multi-modal refactor lands.
func telegramMessageToIncoming(m *tgMessage) IncomingMessage {
	out := IncomingMessage{
		Text:      m.Text,
		Caption:   m.Caption,
		Channel:   "telegram",
		ChatID:    fmt.Sprintf("%d", m.Chat.ID),
		Timestamp: time.Unix(m.Date, 0),
	}
	if m.From != nil {
		out.UserID = fmt.Sprintf("%d", m.From.ID)
	}
	for _, p := range m.Photo {
		out.Attachments = append(out.Attachments, Attachment{
			Kind:      AttachmentImage,
			MimeType:  "image/jpeg",
			Size:      p.FileSize,
			Width:     p.Width,
			Height:    p.Height,
			Reference: p.FileID,
		})
	}
	if m.Voice != nil {
		out.Attachments = append(out.Attachments, fileMetaToAttachment(m.Voice, AttachmentVoice))
	}
	if m.Audio != nil {
		out.Attachments = append(out.Attachments, fileMetaToAttachment(m.Audio, AttachmentAudio))
	}
	if m.Video != nil {
		out.Attachments = append(out.Attachments, fileMetaToAttachment(m.Video, AttachmentVideo))
	}
	if m.Document != nil {
		out.Attachments = append(out.Attachments, fileMetaToAttachment(m.Document, AttachmentDocument))
	}
	if m.Sticker != nil {
		out.Attachments = append(out.Attachments, fileMetaToAttachment(m.Sticker, AttachmentSticker))
	}
	return out
}

func fileMetaToAttachment(f *tgFileMeta, kind AttachmentKind) Attachment {
	return Attachment{
		Kind:      kind,
		MimeType:  f.MimeType,
		Size:      f.FileSize,
		Duration:  f.Duration,
		Reference: f.FileID,
	}
}

// pollDefaults tune the long-poll loop. Chosen to balance Telegram
// API etiquette (long-poll timeout 25s = a quarter of their 60s
// server-side max) against backoff behaviour on flaky networks.
const (
	pollLongTimeout = 25 * time.Second
	// pollDeadlineSlack is how long past the long-poll timeout a
	// getUpdates request may take before we give up on it. Telegram
	// answers at the timeout; anything much past that is a stall.
	pollDeadlineSlack  = 10 * time.Second
	pollInitialBackoff = 1 * time.Second
	pollMaxBackoff     = 30 * time.Second
	pollBackoffFactor  = 1.8
)

// tgGetUpdatesResp is the response shape for the Bot API getUpdates
// endpoint: {ok, result, description}.
type tgGetUpdatesResp struct {
	OK          bool       `json:"ok"`
	Result      []tgUpdate `json:"result"`
	Description string     `json:"description,omitempty"`
	ErrorCode   int        `json:"error_code,omitempty"`
}

// RunLongPoll blocks on the getUpdates loop until ctx is cancelled.
// Only valid in poll mode; returns an error immediately otherwise.
//
// Algorithm mirrors openclaw/openclaw's polling session:
//  1. loop getUpdates(offset=next, timeout=25s) — Telegram holds
//     the connection until updates arrive or the timeout expires
//  2. for each update: advance offset, dispatch through the same
//     path the webhook uses (dispatchUpdate)
//  3. on transport error: exponential backoff 1s→30s (factor 1.8)
//  4. on HTTP 409 Conflict: a webhook is registered — call
//     deleteWebhook, then resume. Telegram refuses getUpdates while
//     a webhook is live, so this recovers the stuck state.
//
// Offset is kept in-memory only. A restart re-calls getUpdates with
// offset=0, which returns everything Telegram has buffered
// (< 24h retention). Duplicates are caught by the shared firstSeen
// cache downstream.
func (h *TelegramHandler) RunLongPoll(ctx context.Context) error {
	if h.cfg.Mode != TelegramModePoll {
		return fmt.Errorf("telegram: RunLongPoll called with mode=%q", h.cfg.Mode)
	}
	if h.cfg.Gate != nil {
		// Singleton-gated: poll only while we own the lease. The gate
		// cancels owned() whenever this node loses raft leadership;
		// pollLoop returns and singleton.Run waits for the next gain.
		return singleton.Run(ctx, h.cfg.Gate, "telegram-poll", h.log, h.pollLoop)
	}
	return h.pollLoop(ctx)
}

func (h *TelegramHandler) pollLoop(ctx context.Context) error {
	h.log.Info("telegram: long-poll loop starting")

	var (
		nextOffset = h.loadPersistedOffset(ctx)
		backoff    = h.pollBackoff
		// firstFlush handles the no-persisted-offset case: rather
		// than re-processing Telegram's 24h buffered backlog (which
		// causes duplicate agent turns + duplicate replies on every
		// restart), do an ack-only first call. We learn the latest
		// update_id, persist it, and start LIVE polling from there.
		// Operators with channel-state-store=nil keep the legacy
		// "process backlog" behaviour for backwards compat.
		firstFlush = nextOffset == 0 && h.cfg.ChannelState != nil
	)
	if nextOffset > 0 {
		h.log.Info("telegram: resuming from persisted offset", "offset", nextOffset)
	} else if firstFlush {
		h.log.Info("telegram: no persisted offset; first-run flush will discard buffered backlog without processing")
	}
	for {
		if ctx.Err() != nil {
			h.log.Info("telegram: long-poll loop exiting", "reason", ctx.Err())
			return nil
		}

		updates, newOffset, err := h.getUpdates(ctx, nextOffset, h.pollTimeout)
		if err != nil {
			// Only the parent context ending means shutdown, so ask
			// it rather than reading the error.
			//
			// getUpdates wraps ctx in a deadline of its own, so a
			// stalled request surfaces as DeadlineExceeded with the
			// parent still perfectly alive. Returning on that ended
			// polling for the life of the process: singleton.Run
			// holds a clean return as "this one is finished" and only
			// starts it again on an ownership change, which a
			// single-node cluster never has. One slow request, and
			// the bot goes quiet until someone restarts it — with
			// nothing in the log to say so.
			if ctx.Err() != nil {
				h.log.Info("telegram: long-poll loop exiting", "reason", ctx.Err())
				return nil
			}
			if isWebhookConflict(err) {
				h.log.Warn("telegram: getUpdates 409 (webhook still registered); deleting webhook")
				if delErr := h.deleteWebhook(ctx); delErr != nil {
					h.log.Warn("telegram: deleteWebhook failed", "err", delErr)
				}
				// Don't sleep — jump straight back to getUpdates.
				continue
			}
			if isPollerConflict(err) {
				// Another lobslaw (or any client) is polling the same
				// bot token. We can't fix this — only one long-poller
				// wins. Log loudly once per backoff window and wait.
				h.log.Warn("telegram: another instance is polling this bot token — only one long-poller wins; stop the other process or use a different token",
					"backoff", backoff)
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(backoff):
				}
				backoff = nextBackoff(backoff)
				continue
			}
			h.log.Warn("telegram: getUpdates error; backing off",
				"err", err, "backoff", backoff)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(backoff):
			}
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = h.pollBackoff

		if firstFlush {
			if len(updates) > 0 {
				h.log.Info("telegram: first-run flush discarded buffered updates",
					"count", len(updates), "ack_offset", newOffset)
			}
			firstFlush = false
		} else {
			// Acknowledge each update as it completes, not the batch
			// as a whole. The offset is a consumer position: persisting
			// it once at the end means a crash after update 3 of 5
			// leaves it covering none of them, so on restart Telegram
			// redelivers all five and the in-memory dedup map — empty
			// after a restart — lets the first three run a second time.
			// Duplicate replies, duplicate tool calls, duplicate
			// commitments.
			//
			// After dispatch rather than before, so the guarantee stays
			// at-least-once: a crash mid-turn replays that one turn,
			// which is the right trade for a chat bot. Acknowledging
			// first would lose the message instead.
			//
			// One raft write per update rather than per batch. A turn
			// already costs seconds and several writes, so this is
			// noise, and it forwards to the leader like any other write.
			for i := range updates {
				// Do not start a new turn once shutdown has begun.
				// Whatever is left unacknowledged is redelivered on
				// the next start, which is cheaper and safer than
				// beginning work we are about to abandon.
				select {
				case <-ctx.Done():
					return nil
				default:
				}
				// A panicking update is still acked below, or it would be redelivered forever.
				_ = lifecycle.Recover(h.log, func() error { h.dispatchUpdate(ctx, &updates[i]); return nil })
				if ack := updates[i].UpdateID + 1; ack > nextOffset {
					nextOffset = ack
					h.persistOffset(ctx, nextOffset)
				}
			}
		}
		// Covers a batch that dispatched nothing — an update shape we
		// do not handle still has to be acknowledged, or the poller
		// fetches it forever.
		if newOffset > nextOffset {
			nextOffset = newOffset
			h.persistOffset(ctx, nextOffset)
		}
	}
}

// loadPersistedOffset reads the last-known offset from the
// raft-backed channel store. Missing-state or any read error
// returns 0, falling back to the legacy behaviour. Surface non-
// not-found errors at WARN so a misconfigured store is visible.
func (h *TelegramHandler) loadPersistedOffset(ctx context.Context) int64 {
	if h.cfg.ChannelState == nil {
		return 0
	}
	raw, err := h.cfg.ChannelState.Get(ctx, "telegram", "offset")
	if err != nil {
		if !errors.Is(err, types.ErrNotFound) {
			h.log.Warn("telegram: load persisted offset failed; resuming from 0", "err", err)
		}
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		h.log.Warn("telegram: parse persisted offset failed; resuming from 0", "err", err)
		return 0
	}
	return n
}

// persistOffset writes nextOffset via the raft-backed channel store.
// Best-effort: a write failure logs WARN but doesn't abort the
// poll loop. The next successful write covers any missed updates
// because we always persist the LATEST observed offset.
func (h *TelegramHandler) persistOffset(ctx context.Context, nextOffset int64) {
	if h.cfg.ChannelState == nil {
		return
	}
	value := []byte(strconv.FormatInt(nextOffset, 10))
	if err := h.cfg.ChannelState.Put(ctx, "telegram", "offset", value); err != nil {
		h.log.Warn("telegram: persist offset failed", "offset", nextOffset, "err", err)
	}
}

// getUpdates calls the Bot API's getUpdates with the supplied offset
// and long-poll timeout. Returns the decoded updates and the offset
// to pass on the next call (lastUpdateID + 1).
func (h *TelegramHandler) getUpdates(ctx context.Context, offset int64, timeout time.Duration) (result []tgUpdate, resultOffset int64, retErr error) {
	defer func() { retErr = logging.SafeError(retErr) }()
	body := map[string]any{
		"timeout": int(timeout.Seconds()),
	}
	if offset > 0 {
		body["offset"] = offset
	}
	buf, _ := json.Marshal(body)

	// The HTTP client's own timeout must exceed the long-poll
	// timeout — otherwise we cancel the request before Telegram
	// gets a chance to reply.
	reqCtx, cancel := context.WithTimeout(ctx, timeout+h.pollSlack)
	defer cancel()

	url := fmt.Sprintf("%s/bot%s/getUpdates", h.base, h.cfg.BotToken)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := httpbody.Read(resp.Body, telegramPollMaxBytes)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode == http.StatusConflict {
		desc := strings.ToLower(strings.TrimSpace(string(raw)))
		// Telegram returns 409 in two distinct shapes — webhook conflict
		// is recoverable in-process (we just call deleteWebhook), the
		// other-getUpdates conflict means a second client is polling
		// the same bot token and only the operator can resolve it.
		if strings.Contains(desc, "webhook") {
			return nil, 0, errWebhookConflict
		}
		return nil, 0, fmt.Errorf("%w: %s", errPollerConflict, strings.TrimSpace(string(raw)))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("getUpdates: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var decoded tgGetUpdatesResp
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, 0, fmt.Errorf("getUpdates: decode: %w", err)
	}
	if !decoded.OK {
		return nil, 0, fmt.Errorf("getUpdates: telegram said ok=false: %s", decoded.Description)
	}
	var maxID int64
	for _, u := range decoded.Result {
		if u.UpdateID > maxID {
			maxID = u.UpdateID
		}
	}
	var next int64
	if maxID > 0 {
		next = maxID + 1
	}
	return decoded.Result, next, nil
}

// errWebhookConflict signals a 409 from getUpdates — Telegram
// refuses getUpdates while a webhook is registered. Handled inside
// RunLongPoll by calling deleteWebhook.
var errWebhookConflict = errors.New("telegram: getUpdates returned 409 (webhook conflict)")

// errPollerConflict signals a 409 because a second process is polling
// the same bot token. Telegram only delivers updates to one
// long-poller at a time. We can't recover in-process — back off and
// keep trying so whichever instance the operator stops will let this
// one resume.
var errPollerConflict = errors.New("telegram: getUpdates returned 409 (another instance is polling the same bot token)")

func isWebhookConflict(err error) bool { return errors.Is(err, errWebhookConflict) }
func isPollerConflict(err error) bool  { return errors.Is(err, errPollerConflict) }

// deleteWebhook clears any registered webhook so getUpdates works.
// No-op if no webhook is set.
func (h *TelegramHandler) deleteWebhook(ctx context.Context) (retErr error) {
	defer func() { retErr = logging.SafeError(retErr) }()
	url := fmt.Sprintf("%s/bot%s/deleteWebhook", h.base, h.cfg.BotToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("deleteWebhook: HTTP %d", resp.StatusCode)
	}
	return nil
}

func nextBackoff(current time.Duration) time.Duration {
	next := time.Duration(float64(current) * pollBackoffFactor)
	if next > pollMaxBackoff {
		return pollMaxBackoff
	}
	return next
}

// classifyAgentError converts a RunToolCallLoop error into a
// short user-facing message. Generic "Something went wrong" is
// the right fallback only when we genuinely don't know what
// happened — for known patterns (rate limits, all-providers-failed,
// context cancellations) the user gets a more useful nudge so
// they know whether to retry, wait, or chase the operator.
func classifyAgentError(err error) string {
	if err == nil {
		return "Something went wrong processing your message."
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "rate limit") || strings.Contains(msg, "429"):
		return "I'm hitting an LLM provider rate limit right now. Try again in a minute or two — the limit resets quickly."
	case strings.Contains(msg, "all providers in chain failed"):
		return "All my LLM providers failed on that request. The operator's logs will have the specific reason; usually it's a transient rate-limit or a misconfigured backup. Try again shortly."
	case strings.Contains(msg, "context canceled") || strings.Contains(msg, "deadline exceeded"):
		return "That turn took too long and got cancelled. Could you ask again, maybe with a tighter scope?"
	case strings.Contains(msg, "policy denied"):
		return "Policy blocked that action. The operator's logs have the rule that matched."
	default:
		return "Something went wrong processing your message."
	}
}

// turnText is the message body used both for gating and, after any
// folding, for the turn itself. Caption stands in for text on a
// media-only message so a photo with a caption is not treated as an
// empty message by the queue.
func turnText(msg *tgMessage) string {
	if msg.Text != "" {
		return msg.Text
	}
	return msg.Caption
}

// scopedOperation is the (action, resource) a pending prompt is about.
// takePendingScope removes and returns the operation a prompt was
// raised about. Idempotent: a second call for the same prompt reports
// absence rather than replaying the grant.
func (h *TelegramHandler) takePendingScope(promptID string) (scopedOperation, bool) {
	h.pendingScopeMu.Lock()
	defer h.pendingScopeMu.Unlock()
	op, ok := h.pendingScope[promptID]
	delete(h.pendingScope, promptID)
	return op, ok
}

type scopedOperation struct {
	action   string
	resource string
	// risk is the tier the operation classified into, for the button
	// that grants the whole tier rather than this one command.
	labels []commandrisk.RiskLabel
	// subject is the principal an "always" grant binds to, captured
	// when the prompt was raised rather than read off the callback.
	// A callback is attacker-shaped input; the turn that triggered
	// the confirmation is not.
	subject string
}

// grantAlways mints the permanent policy rule behind "always".
//
// Returns the resource that was granted, so the reply can name it. The
// whole risk of a permanent grant is forgetting it was given, and a
// reply reading "I won't ask about this again" does not say what
// "this" was — for a shell command the difference between `git status`
// and every command on the machine is the entire point.
//
// Empty means nothing was recorded, so the reply does not promise
// something that did not happen: the floor refuses grants for
// protected paths and destructive commands, and that refusal must
// reach the user rather than being logged and forgotten.
func (h *TelegramHandler) grantAlways(ctx context.Context, promptID string, q *tgCallbackQuery) string {
	// Taken before the store is checked so the entry is consumed even
	// when there is nowhere to record the grant. Returning early with
	// it still in the map is how the map only ever grew.
	op, ok := h.takePendingScope(promptID)
	if !ok || op.subject == "" || h.cfg.ApprovalRules == nil || q.Message == nil {
		return ""
	}

	rule, err := h.cfg.ApprovalRules.Mint(ctx, policy.MintRequest{
		PromptID: promptID,
		Subject:  op.subject,
		Action:   op.action,
		Resource: op.resource,
	})
	if err != nil {
		h.log.Warn("telegram: could not mint a permanent approval",
			"action", op.action, "resource", op.resource, "err", err)
		return ""
	}
	h.log.Info("telegram: permanent approval recorded",
		"rule_id", rule.Id, "subject", op.subject,
		"action", op.action, "resource", op.resource)
	return op.resource
}

// grantForRisk records "everything of this kind is fine in this chat".
//
// A far broader grant than grantForSession's, and deliberately
// available on prompts where that one is not: a command with no stable
// form cannot be named by a grant, but its TIER can. What bounds it is
// the tier itself — riskGrantOffered refuses to render this for
// anything that reaches the network, deletes, changes the machine, or
// could not be read, so the broadest thing anybody can tap is "local
// writes, here, until this conversation ends".
//
// Returns the tier's label so the reply can name what was given.
func (h *TelegramHandler) grantForRisk(ctx context.Context, promptID string, q *tgCallbackQuery) string {
	op, ok := h.takePendingScope(promptID)
	if !ok || h.cfg.Approvals == nil || q.Message == nil {
		return ""
	}
	// Re-checked here rather than trusted from the tap. The button is
	// only rendered for the offerable tiers, but a callback is
	// attacker-shaped input and the id in it is guessable.
	if !riskGrantOffered(op.labels) {
		h.log.Warn("telegram: refusing a label grant: not every label is grantable",
			"action", op.action, "labels", op.labels)
		return ""
	}
	// One grant per label, so a conversation that has approved reads
	// and later approves writes satisfies a command carrying both —
	// without anybody having granted that exact pair.
	keys := make([]string, 0, len(op.labels))
	for _, l := range op.labels {
		key := riskGrantResource(l)
		if key == "" {
			return ""
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return ""
	}
	grantCtx := turn.WithIdentity(ctx, turn.Identity{
		Channel:   "telegram",
		ChannelID: strconv.FormatInt(q.Message.Chat.ID, 10),
	})
	for _, key := range keys {
		if !h.cfg.Approvals.Grant(grantCtx, op.action, key) {
			h.log.Warn("telegram: could not record label approval",
				"action", op.action, "label", key)
			return ""
		}
	}
	h.log.Info("telegram: labels approved for this chat",
		"action", op.action, "labels", op.labels, "chat_id", q.Message.Chat.ID)
	return commandrisk.RenderLabels(op.labels)
}

// grantForSession records "approved for the rest of this chat" for the
// operation the prompt was raised about. Reports whether a grant was
// actually recorded, so the reply does not promise something that did
// not happen — no approvals store wired, or a prompt whose operation
// we no longer know.
func (h *TelegramHandler) grantForSession(ctx context.Context, promptID string, q *tgCallbackQuery) string {
	// Taken first, for the same reason as grantAlways.
	op, ok := h.takePendingScope(promptID)
	if !ok || h.cfg.Approvals == nil || q.Message == nil {
		return ""
	}

	// The grant is scoped by the conversation on the context, not by
	// anything in the callback payload — the same rule ownership
	// follows, because a callback is attacker-shaped input.
	grantCtx := turn.WithIdentity(ctx, turn.Identity{
		Channel:   "telegram",
		ChannelID: strconv.FormatInt(q.Message.Chat.ID, 10),
	})
	if !h.cfg.Approvals.Grant(grantCtx, op.action, op.resource) {
		h.log.Warn("telegram: could not record session approval",
			"action", op.action, "resource", op.resource)
		return ""
	}
	h.log.Info("telegram: approved for this chat",
		"action", op.action, "resource", op.resource, "chat_id", q.Message.Chat.ID)
	return op.resource
}

// Re-downloading unchanged media would turn a caption correction into a fresh media request.
func (h *TelegramHandler) downloadTurnAttachments(ctx context.Context, turnID string, im *IncomingMessage, supersede bool) error {
	if supersede {
		im.Attachments = nil
		return nil
	}
	return h.downloadAttachments(ctx, turnID, im)
}

func telegramEditableTurn(prior Transcript, turnID string) bool {
	ids := slices.Clone(prior.SummarisedTurnIDs)
	for _, msg := range prior.Messages {
		ids = append(ids, msg.TurnID)
	}
	found := false
	for _, id := range ids {
		if slices.Contains(strings.Split(id, "+"), turnID) {
			if id != turnID {
				return false
			}
			found = true
		}
	}
	return found
}

func (h *TelegramHandler) prepareTurnReplay(ctx context.Context, msg *tgMessage, session SessionRef, turnID string, batchTurnIDs []string, supersede bool) (Transcript, string, bool) {
	prior := h.conv.Load(ctx, session)
	if !supersede {
		if len(batchTurnIDs) > 1 {
			turnID = strings.Join(batchTurnIDs, "+")
		}
		return prior, turnID, true
	}
	if !telegramEditableTurn(prior, turnID) {
		h.log.Debug("telegram: combined or unavailable turn edit refused", "turn_id", turnID)
		h.sendText(msg.Chat.ID, "Edits of combined or older messages are not supported. Please send a new message.")
		return prior, turnID, false
	}
	if h.cfg.Prompts != nil {
		if err := h.cfg.Prompts.ExpireTurn("telegram", session.ChannelID, turnID); err != nil {
			h.log.Warn("telegram: superseded prompt expiry failed", "turn_id", turnID, "err", err)
			h.sendText(msg.Chat.ID, "I couldn't replace that turn safely. Please try the edit again.")
			return prior, turnID, false
		}
	}
	// A summary is stale only when it includes the corrected turn or its keys are gone.
	if slices.Contains(prior.SummarisedTurnIDs, turnID) || !slices.ContainsFunc(prior.Messages, func(m turn.Message) bool { return m.TurnID == turnID }) {
		prior.Summary = ""
	}
	prior.Messages = withoutTurn(prior.Messages, turnID)
	return prior, turnID, true
}
