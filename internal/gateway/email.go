package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/mailbox"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// ChannelEmail is this channel's kind, as it appears in a SessionRef, a [[user.channels]] binding and a policy resource.
const ChannelEmail = "email"

const (
	// emailSeenPerSender is how many of a sender's handled Message-IDs are kept to recognise one seen again.
	emailSeenPerSender = 256
	// DefaultEmailPollInterval is how often the mailbox is checked when the channel sets no interval.
	DefaultEmailPollInterval = time.Minute
	// emailRetryMin and emailRetryMax bound the wait before reconnecting to an unreachable mailbox.
	emailRetryMin = 5 * time.Second
	emailRetryMax = 5 * time.Minute
	// emailCallTimeout bounds one IMAP or SMTP exchange.
	emailCallTimeout = time.Minute
	// emailMaxPerPoll caps the messages looked at in one poll, so a full inbox is worked through over several.
	emailMaxPerPoll = 50
	// emailMaxIgnored bounds the set of messages already refused, which keeps them from being fetched every poll.
	emailMaxIgnored = 4096
	// emailMaxReplyBytes caps one outgoing message.
	emailMaxReplyBytes = 256 << 10
	// emailKeyBytes is the length, in bytes, of the hashes that name senders, messages and conversations.
	emailKeyBytes = 16
	// emailLeaseWait is how long a message waits for a conversation another node still holds.
	emailLeaseWait = DefaultHardTimeout + time.Minute
)

// emailTruncated ends a reply cut at emailMaxReplyBytes.
const emailTruncated = "\n\n[reply truncated]"

// EmailSource is one logged-in connection to the polled mailbox.
type EmailSource interface {
	UIDValidity() uint32
	Unseen(ctx context.Context) ([]uint32, error)
	Headers(ctx context.Context, uids []uint32) ([]mailbox.Envelope, error)
	Body(ctx context.Context, uid uint32, size int64) ([]byte, error)
	MarkSeen(ctx context.Context, uid uint32) error
	Close() error
}

// EmailConfig wires the email channel. Fields shared with Signal carry the same meaning as theirs.
type EmailConfig struct {
	// Address is the bot's own address; mail from it never starts a turn.
	Address string
	// TrustedAuthservIDs name the receiving server whose Authentication-Results are believed.
	TrustedAuthservIDs []string
	// UserScopes maps a sender address to a lobslaw scope; anyone unlisted is left unread and never answered.
	UserScopes map[string]string

	// Open connects to the mailbox; Send delivers a reply and returns its Message-ID.
	Open func(ctx context.Context) (EmailSource, error)
	Send func(ctx context.Context, r mailbox.Reply) (string, error)
	// PollInterval is how often the mailbox is checked; zero takes DefaultEmailPollInterval.
	PollInterval time.Duration

	Roles    func(userID string) []string
	Identity *identity.Resolver

	DefaultBudget turn.BudgetCaps
	TeamRouter    TeamRouter
	Notices       *Notices

	Leaser           SessionLeaser
	Sessions         SessionStore
	Compactor        SessionCompactor
	Conversation     ConversationConfig
	QueueMode        QueueMode
	QueueDebounce    time.Duration
	RelatednessJudge RelatednessJudge
	QueueBurstWindow time.Duration
	QueueBurstReset  time.Duration
	HardTimeout      time.Duration
	Soul             func() *types.SoulConfig

	SessionGrants     SessionGrants
	CommandAuthorizer CommandAuthorizer

	// ChannelState keeps the Message-IDs already handled, so mail seen again after a restart never runs a second turn. Nil keeps them in memory.
	ChannelState ChannelStateStore

	Logger *slog.Logger
}

// EmailHandler answers mail from bound senders in the thread it arrived in.
type EmailHandler struct {
	cfg    EmailConfig
	runner turn.Runner
	log    *slog.Logger

	gate     *TurnGate
	turns    lifecycle.Slots
	conv     *conversationLog
	commands *CommandSet

	leases     *retryLeaser
	leaseRetry time.Duration
	leaseWait  time.Duration
	retryMin   time.Duration

	srcMu sync.Mutex
	src   EmailSource

	// mu guards what the poller and turns share: messages in flight and refused UIDs.
	mu          sync.Mutex
	inflight    map[string]bool
	ignored     map[uint32]bool
	uidValidity uint32

	// seenMu serialises reading and rewriting a sender's seen record; seen is that record when ChannelState is nil.
	seenMu sync.Mutex
	seen   map[string][]string
}

// NewEmailHandler builds the handler. A user_scopes key that is not an address, or two keys for one address, is refused.
func NewEmailHandler(cfg EmailConfig, runner turn.Runner) (*EmailHandler, error) {
	if runner == nil {
		return nil, errors.New("email: runner required")
	}
	if cfg.Open == nil || cfg.Send == nil {
		return nil, errors.New("email: mailbox and sender required")
	}
	own, err := mail.ParseAddress(cfg.Address)
	if err != nil {
		return nil, fmt.Errorf("email: address %q: %w", cfg.Address, err)
	}
	cfg.Address = strings.ToLower(own.Address)
	if len(cfg.TrustedAuthservIDs) == 0 {
		return nil, errors.New("email: trusted_authserv_ids required; without them no sender can be authenticated")
	}
	scopes := make(map[string]string, len(cfg.UserScopes))
	keyFor := make(map[string]string, len(cfg.UserScopes))
	for _, k := range slices.Sorted(maps.Keys(cfg.UserScopes)) {
		addr, err := mail.ParseAddress(k)
		if err != nil {
			return nil, fmt.Errorf("email: user_scopes key %q is not an email address", k)
		}
		a := strings.ToLower(addr.Address)
		if prev, dup := keyFor[a]; dup {
			return nil, fmt.Errorf("email: user_scopes keys %q and %q are the same address; keep one", prev, k)
		}
		keyFor[a] = k
		scopes[a] = cfg.UserScopes[k]
	}
	cfg.UserScopes = scopes
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.ChannelState == nil {
		logger.Warn("email: no channel state store; mail seen again after a restart may be answered twice")
	}
	// No folding: a message folded into another's turn is marked read before that turn is admitted.
	if cfg.QueueMode == QueueDebounce || cfg.QueueMode == QueueSmart {
		logger.Info("email: queue_mode applies as serial on this channel; each message is its own turn", "queue_mode", cfg.QueueMode)
		cfg.QueueMode = QueueSerial
	}
	h := &EmailHandler{
		cfg:        cfg,
		runner:     runner,
		log:        logger,
		turns:      lifecycle.NewSlots(chatTurnMaxActive),
		conv:       newConversationLog(cfg.Sessions, cfg.Compactor, cfg.Conversation, logger),
		leaseRetry: continuationLeaseRetryInterval,
		leaseWait:  emailLeaseWait,
		retryMin:   emailRetryMin,
		inflight:   make(map[string]bool),
		ignored:    make(map[uint32]bool),
		seen:       make(map[string][]string),
	}
	var leaser SessionLeaser
	if cfg.Leaser != nil {
		h.leases = &retryLeaser{inner: cfg.Leaser, pace: h, deadlines: make(map[string]time.Time), refused: make(map[string]bool)}
		leaser = h.leases
	}
	h.gate = NewTurnGate(cfg.QueueMode, cfg.QueueDebounce, logger).
		WithLeaser(leaser, 0).
		WithJudge(cfg.RelatednessJudge).
		WithBurst(cfg.QueueBurstWindow, cfg.QueueBurstReset)
	h.commands = NewCommandSet(cfg.CommandAuthorizer, logger)
	RegisterBuiltinCommands(h.commands, h.conv)
	RegisterGrantCommands(h.commands, cfg.SessionGrants)
	return h, nil
}

func (h *EmailHandler) leasePace() (time.Duration, time.Duration) { return h.leaseRetry, h.leaseWait }

// emailMessage is one message the handler accepted.
type emailMessage struct {
	uid         uint32
	uidValidity uint32
	sender      string
	header      mailbox.Header
	// key names the message in the seen record and the in-flight set.
	key      string
	text     string
	claims   *types.Claims
	received time.Time
}

// Serve polls the mailbox until ctx ends, reconnecting with capped backoff while it is unreachable.
func (h *EmailHandler) Serve(ctx context.Context) error {
	backoff := h.retryMin
	for ctx.Err() == nil {
		src, err := h.cfg.Open(ctx)
		if err == nil {
			backoff = h.retryMin
			h.setSource(src)
			err = h.pollUntilError(ctx, src)
			h.clearSource(src)
			_ = src.Close()
		}
		if ctx.Err() != nil {
			break
		}
		h.log.Warn("email: mailbox unavailable; retrying", "err", err, "retry_in", backoff)
		if !sleepCtx(ctx, backoff) {
			break
		}
		backoff = min(2*backoff, emailRetryMax)
	}
	return ctx.Err()
}

func (h *EmailHandler) pollUntilError(ctx context.Context, src EmailSource) error {
	interval := h.cfg.PollInterval
	if interval <= 0 {
		interval = DefaultEmailPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := h.Poll(ctx, src); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (h *EmailHandler) setSource(src EmailSource) {
	h.srcMu.Lock()
	h.src = src
	h.srcMu.Unlock()
}

func (h *EmailHandler) clearSource(src EmailSource) {
	h.srcMu.Lock()
	if h.src == src {
		h.src = nil
	}
	h.srcMu.Unlock()
}

func (h *EmailHandler) currentSource() EmailSource {
	h.srcMu.Lock()
	defer h.srcMu.Unlock()
	return h.src
}

// Poll looks at unread mail once, starting a turn for each message from a bound, authenticated sender. Its error means the connection should be replaced.
func (h *EmailHandler) Poll(ctx context.Context, src EmailSource) error {
	callCtx, cancel := context.WithTimeout(ctx, emailCallTimeout)
	defer cancel()
	uids, err := src.Unseen(callCtx)
	if err != nil {
		return fmt.Errorf("email: search: %w", err)
	}
	fresh := h.unconsidered(src.UIDValidity(), uids)
	if len(fresh) == 0 {
		return nil
	}
	envs, err := src.Headers(callCtx, fresh)
	if err != nil {
		return fmt.Errorf("email: fetch headers: %w", err)
	}
	for _, env := range envs {
		if err := h.consider(ctx, src, env); err != nil {
			return err
		}
	}
	return nil
}

// unconsidered drops UIDs already refused, keeping at most emailMaxPerPoll; a new UIDVALIDITY forgets every refusal.
func (h *EmailHandler) unconsidered(uidValidity uint32, uids []uint32) []uint32 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if uidValidity != h.uidValidity || len(h.ignored) > emailMaxIgnored {
		h.uidValidity = uidValidity
		clear(h.ignored)
	}
	var out []uint32
	for _, uid := range uids {
		if !h.ignored[uid] {
			out = append(out, uid)
		}
		if len(out) == emailMaxPerPoll {
			break
		}
	}
	return out
}

// ignore leaves a message unread and stops it being fetched again while this UIDVALIDITY lasts.
func (h *EmailHandler) ignore(uid uint32, msg string, args ...any) {
	h.mu.Lock()
	h.ignored[uid] = true
	h.mu.Unlock()
	h.log.Info("email: "+msg+"; left unread", args...)
}

// consider decides whether one message becomes a turn: from a bound sender the receiving server authenticated, not automatic, not seen before.
func (h *EmailHandler) consider(ctx context.Context, src EmailSource, env mailbox.Envelope) error {
	hdr, err := mailbox.ParseHeader(env.Header)
	if err != nil {
		h.ignore(env.UID, "unreadable message", "uid", env.UID, "err", err)
		return nil
	}
	if hdr.MessageID == "" {
		hdr.MessageID = fmt.Sprintf("uid-%d-%d@%s", src.UIDValidity(), env.UID, ChannelEmail)
	}
	switch {
	case hdr.From == h.cfg.Address:
		h.ignore(env.UID, "mail from the bot's own address", "uid", env.UID)
		return nil
	case hdr.Automatic:
		h.ignore(env.UID, "automatic mail ignored", "uid", env.UID)
		return nil
	}
	// Before identity resolution, which fails open to a derived id.
	scope, ok := h.resolveScope(hdr.From)
	if !ok {
		h.ignore(env.UID, "sender not in user_scopes", "uid", env.UID, "sender", emailHash(hdr.From))
		return nil
	}
	if err := mailbox.Authenticate(hdr, h.cfg.TrustedAuthservIDs); err != nil {
		h.ignore(env.UID, "sender not authenticated", "uid", env.UID, "sender", emailHash(hdr.From), "err", err)
		return nil
	}
	msg := emailMessage{uid: env.UID, uidValidity: src.UIDValidity(), sender: hdr.From, header: hdr, key: emailHash(hdr.MessageID), received: time.Now()}
	if !h.claim(msg.key) {
		return nil
	}
	first, err := h.firstDelivery(ctx, msg.sender, msg.key)
	if err != nil {
		h.release(msg.key)
		h.log.Error("email: could not record the message; leaving it unread to retry", "uid", env.UID, "err", err)
		return nil
	}
	if !first {
		// Handled before, and its read flag was lost: set it now.
		h.markSeen(ctx, msg)
		h.release(msg.key)
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, emailCallTimeout)
	raw, err := src.Body(callCtx, env.UID, env.Size)
	cancel()
	switch {
	case errors.Is(err, mailbox.ErrTooLarge):
		h.reply(ctx, msg, "That email is too large for me to read, so I haven't acted on it.")
		h.markSeen(ctx, msg)
		h.release(msg.key)
		return nil
	case err != nil:
		h.forget(ctx, msg.sender, msg.key)
		h.release(msg.key)
		return fmt.Errorf("email: fetch message: %w", err)
	}
	parsed, err := mailbox.ParseMessage(raw)
	if err != nil || (strings.TrimSpace(parsed.Text) == "" && parsed.Attachments == 0) {
		h.log.Info("email: message without readable text; marked read", "uid", env.UID, "err", err)
		h.markSeen(ctx, msg)
		h.release(msg.key)
		return nil
	}
	msg.text = emailTurnText(parsed)
	msg.claims = &types.Claims{UserID: h.principalFor(ctx, msg.sender), Scope: scope}
	msg.claims.Roles = h.rolesFor(msg.claims.UserID)
	go func() {
		// Recover has logged it; the turn's defers released its conversation.
		_ = lifecycle.Recover(h.log, func() error { h.handleTurn(ctx, msg); return nil })
	}()
	return nil
}

// emailTurnText is the sender's new text, with a note of any attachments this channel cannot read yet.
func emailTurnText(m mailbox.Message) string {
	text := m.Text
	if m.Attachments > 0 {
		note := fmt.Sprintf("[The email had %d attachment(s), which I can't open over email yet.]", m.Attachments)
		if strings.TrimSpace(text) == "" {
			return note
		}
		text += "\n\n" + note
	}
	return text
}

// claim marks a message in flight, refusing one already being handled.
func (h *EmailHandler) claim(key string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.inflight[key] {
		return false
	}
	h.inflight[key] = true
	return true
}

func (h *EmailHandler) release(key string) {
	h.mu.Lock()
	delete(h.inflight, key)
	h.mu.Unlock()
}

func (h *EmailHandler) resolveScope(sender string) (string, bool) {
	scope := strings.TrimSpace(h.cfg.UserScopes[sender])
	return scope, scope != ""
}

// emailUserIdentity is the channel's own name for a sender with no operator binding.
func emailUserIdentity(sender string) string { return "email-" + sender }

func (h *EmailHandler) principalFor(ctx context.Context, sender string) string {
	fallback := emailUserIdentity(sender)
	if h.cfg.Identity == nil {
		return fallback
	}
	principal, err := h.cfg.Identity.ResolveChannel(ctx, ChannelEmail, sender, fallback)
	if err != nil {
		h.log.Warn("email: identity lookup failed; using the channel id", "sender", emailHash(sender), "err", err)
	}
	if principal.IsZero() || principal.ID() == "" || principal.ID() == types.AnonymousUserID {
		return fallback
	}
	return principal.ID()
}

func (h *EmailHandler) rolesFor(userID string) []string {
	if h.cfg.Roles == nil {
		return nil
	}
	return h.cfg.Roles(userID)
}

// emailHash names an address or Message-ID in keys and logs without spelling it out.
func emailHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:emailKeyBytes])
}

// emailSessionID is a conversation: one sender in one thread, so nobody joins another's by quoting its IDs.
func emailSessionID(sender, threadKey string) string {
	return emailHash(sender + "\x00" + threadKey)
}

// firstDelivery reports whether a message is new, and records it before anything acts on it.
func (h *EmailHandler) firstDelivery(ctx context.Context, sender, key string) (bool, error) {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	seen, err := h.loadSeen(ctx, sender)
	if err != nil {
		return false, err
	}
	if slices.Contains(seen, key) {
		return false, nil
	}
	seen = append(seen, key)
	if over := len(seen) - emailSeenPerSender; over > 0 {
		seen = seen[over:]
	}
	return true, h.storeSeen(ctx, sender, seen)
}

// forget takes a message the handler gave up on out of the record, so it is acted on when it is read again.
func (h *EmailHandler) forget(ctx context.Context, sender, key string) {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCallTimeout)
	defer cancel()
	seen, err := h.loadSeen(ctx, sender)
	if err == nil {
		err = h.storeSeen(ctx, sender, slices.DeleteFunc(seen, func(k string) bool { return k == key }))
	}
	if err != nil {
		h.log.Warn("email: could not clear a message from the record; it will not be acted on again", "sender", emailHash(sender), "err", err)
	}
}

func (h *EmailHandler) loadSeen(ctx context.Context, sender string) ([]string, error) {
	if h.cfg.ChannelState == nil {
		return h.seen[sender], nil
	}
	raw, err := h.cfg.ChannelState.Get(ctx, ChannelEmail, "seen-"+emailHash(sender))
	switch {
	case errors.Is(err, types.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	var seen []string
	if err := json.Unmarshal(raw, &seen); err != nil {
		return nil, fmt.Errorf("email: seen record: %w", err)
	}
	return seen, nil
}

func (h *EmailHandler) storeSeen(ctx context.Context, sender string, seen []string) error {
	if h.cfg.ChannelState == nil {
		h.seen[sender] = seen
		return nil
	}
	raw, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	return h.cfg.ChannelState.Put(ctx, ChannelEmail, "seen-"+emailHash(sender), raw)
}

// handleTurn runs one accepted message in Signal's order: commands, the conversation's gate, the transcript, the run, the reply.
func (h *EmailHandler) handleTurn(ctx context.Context, msg emailMessage) {
	defer h.release(msg.key)
	turnID := "email-" + msg.key
	session := SessionRef{Channel: ChannelEmail, ChannelID: emailSessionID(msg.sender, mailbox.ThreadKey(msg.header)), UserID: msg.claims.UserID}

	if name, args, ok := telegramCommand(msg.text); ok && h.commands.Has(name) {
		h.markSeen(ctx, msg)
		h.reply(ctx, msg, h.commands.Dispatch(ctx, CommandRequest{Name: name, Args: args, Claims: msg.claims, Session: session}))
		return
	}

	lease, disposition, held := h.admit(ctx, cacheKey(session), turnID, msg.text, msg.received)
	if held {
		// Not marked read and not kept as seen: nothing has acted on it, so the next poll tries again.
		h.log.Warn("email: conversation still held by another node; leaving the message unread", "turn_id", turnID)
		h.forget(ctx, msg.sender, msg.key)
		return
	}
	// Read only now: the message is part of a turn, or was let go on purpose.
	h.markSeen(ctx, msg)
	if disposition != Admitted {
		h.log.Info("email: message dropped by queue policy", "turn_id", turnID, "mode", h.gate.Mode())
		if disposition == Dropped && h.gate.Mode() == QueueOff {
			h.reply(ctx, msg, "Still working on your previous message. Send that again once I've replied.")
		}
		return
	}
	defer lease.Release()
	ctx = lease.Context()
	if !h.turns.TryAcquire() {
		h.log.Warn("email: turn capacity reached; asking the sender to retry", "turn_id", turnID)
		h.reply(ctx, msg, turnCapacityReply)
		return
	}
	defer h.turns.Release()

	prior := h.conv.Load(ctx, session)
	req := turn.Request{
		Message:             msg.text,
		Claims:              msg.claims,
		TurnID:              turnID,
		Caps:                h.cfg.DefaultBudget,
		ConversationHistory: prior.Messages,
		ConversationSummary: prior.Summary,
		// An email's body and anything forwarded in it are untrusted, as a fetched page is.
		UntrustedExposure:   true,
		ConnectorProvenance: prior.ConnectorProvenance,
		Channel:             ChannelEmail,
		ChannelID:           session.ChannelID,
		BotID:               resolveTeamBot(ctx, h.cfg.TeamRouter, ChannelEmail, msg.sender, msg.claims.UserID),
	}
	turnCtx, cleanup := startResponsiveness(ctx, emailResponder{}, ResponsivenessConfig{HardTimeout: h.cfg.HardTimeout, Soul: h.cfg.Soul})
	defer cleanup()

	resp, err := h.runner.Run(turnCtx, req)
	err = leaseExecutionError(turnCtx, err)
	if err != nil {
		h.log.Error("email: agent error", "turn_id", turnID, "err", err)
		h.reply(ctx, msg, classifyAgentError(err))
		return
	}
	if newTurn := newTurnMessages(resp.Messages, resp.TurnStartIndex); len(newTurn) > 0 {
		h.conv.Append(ctx, session, turnID, newTurn)
	}
	if resp.NeedsConfirmation {
		h.reply(ctx, msg, emailConfirmationText(resp.ConfirmationReason))
		return
	}
	text := resp.Reply
	if text != "" {
		text = h.cfg.Notices.Append(ctx, ChannelEmail, session.ChannelID, grantSubject(msg.claims), resp.Reply, "user:"+emailUserIdentity(msg.sender))
	}
	h.reply(ctx, msg, text)
}

// emailConfirmationText says a turn stopped for a confirmation, which this channel cannot take yet.
func emailConfirmationText(reason string) string {
	var b strings.Builder
	b.WriteString("I stopped before going further, because the next step needs your confirmation and I can't take confirmations by email yet. Nothing after this point was done.")
	if reason = strings.TrimSpace(reason); reason != "" {
		b.WriteString("\n\nWhat needed confirming:")
		for line := range strings.SplitSeq(reason, "\n") {
			b.WriteString("\n> ")
			b.WriteString(strings.TrimSpace(line))
		}
	}
	return b.String()
}

// admit takes the conversation through the gate; held is true if another node kept its lease throughout.
func (h *EmailHandler) admit(ctx context.Context, key, turnID, text string, arrived time.Time) (lease *Lease, d Disposition, held bool) {
	if h.leases == nil {
		lease, d = h.gate.acquire(ctx, key, turnID, text, false)
		return lease, d, false
	}
	h.leases.start(turnID, arrived.Add(h.leaseWait))
	lease, d = h.gate.acquire(ctx, key, turnID, text, false)
	refused := h.leases.settle(turnID)
	if d == Dropped && refused {
		return nil, Dropped, true
	}
	return lease, d, false
}

// markSeen sets \Seen on the message, if the connection that found it, or one to the same mailbox, is open. Best effort: unread mail already recorded as seen is marked on the next poll.
func (h *EmailHandler) markSeen(ctx context.Context, msg emailMessage) {
	src := h.currentSource()
	if src == nil || src.UIDValidity() != msg.uidValidity {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCallTimeout)
	defer cancel()
	if err := src.MarkSeen(ctx, msg.uid); err != nil {
		h.log.Warn("email: could not mark a message read; the next poll will", "uid", msg.uid, "err", err)
	}
}

// reply answers msg in its thread. Errors are logged: the turn has happened, and there is nowhere left to report a failed delivery.
func (h *EmailHandler) reply(ctx context.Context, msg emailMessage, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCallTimeout)
	defer cancel()
	refs := slices.Clone(msg.header.References)
	if !slices.Contains(refs, msg.header.MessageID) {
		refs = append(refs, msg.header.MessageID)
	}
	_, err := h.cfg.Send(ctx, mailbox.Reply{
		To:         msg.sender,
		Subject:    msg.header.Subject,
		InReplyTo:  msg.header.MessageID,
		References: refs,
		ThreadKey:  mailbox.ThreadKey(msg.header),
		Text:       capEmailReply(text),
	})
	if err != nil {
		h.log.Error("email: reply not delivered", "uid", msg.uid, "err", err)
	}
}

// capEmailReply cuts text to emailMaxReplyBytes on a rune boundary.
func capEmailReply(text string) string {
	if len(text) <= emailMaxReplyBytes {
		return text
	}
	cut := emailMaxReplyBytes - len(emailTruncated)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + emailTruncated
}

// emailResponder has nothing to show mid-turn: email has no typing indicator, and a progress mail would be noise.
type emailResponder struct{}

func (emailResponder) Typing(context.Context) error               { return nil }
func (emailResponder) Interim(context.Context, string) error      { return nil }
func (emailResponder) Final(context.Context, string) error        { return nil }
func (emailResponder) Prompt(context.Context, Confirmation) error { return nil }
