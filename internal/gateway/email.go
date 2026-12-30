package gateway

import (
	"bytes"
	"cmp"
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
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/mailbox"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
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
	// emailFreshShare is how many of a poll's places are kept for mail not looked at yet, so messages deferred for retry cannot crowd it out.
	emailFreshShare = emailMaxPerPoll / 2
	// emailMaxSendAttempts is how many polls a reply the server never accepted is offered again before it is dropped.
	emailMaxSendAttempts = 60
	// emailMaxOutbox is how many outbox slots there are; a reply with none free is sent once and not kept.
	emailMaxOutbox = 64
	// emailLegacyOutboxSlots is how many channel-state outbox slots the previous release kept.
	emailLegacyOutboxSlots = 256
	// emailKeepTries bounds the free slots a reply tries, so an unreachable store does not hold the turn for every slot.
	emailKeepTries = 3
	// emailMaxReplyBytes caps one outgoing message, so a kept reply fits one outbox record.
	emailMaxReplyBytes = 48 << 10
	// emailMaxRecordBytes bounds one encoded outbox record, under the replicated store's 128 KiB.
	emailMaxRecordBytes = 120 << 10
	// emailKeyBytes is the length, in bytes, of the hashes that name senders, messages and conversations.
	emailKeyBytes = 16
	// emailLeaseWait is how long a message waits for a conversation another node still holds.
	emailLeaseWait = DefaultHardTimeout + time.Minute
)

// emailOutboxPrefix names the outbox slots; each holds one reply, so no write grows with the queue.
const emailOutboxPrefix = "outbox-"

// EmailOutboxStore keeps reply slots, writing one only if it is still at the revision it was read at, so a node working from a stale read cannot send a reply again.
type EmailOutboxStore interface {
	// Load returns a slot's value and revision; a slot never written has neither.
	Load(ctx context.Context, slot string) ([]byte, uint64, error)
	// Swap writes value, empty to free the slot, only if the slot is still at revision.
	Swap(ctx context.Context, slot string, revision uint64, value []byte) error
}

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
	// TrustedSenderDomains are domains that bind each account to its own address, so a domain pass names the mailbox.
	TrustedSenderDomains []string
	// UserScopes maps a sender address to a lobslaw scope; anyone unlisted is left unread and never answered.
	UserScopes map[string]string

	// Open connects to the mailbox; Send delivers a reply and returns its Message-ID.
	Open func(ctx context.Context) (EmailSource, error)
	Send func(ctx context.Context, r mailbox.Reply) (string, error)
	// PollInterval is how often the mailbox is checked; zero takes DefaultEmailPollInterval.
	PollInterval time.Duration

	Roles    func(userID string) []string
	Identity *identity.Resolver

	DefaultBudget turn.BudgetSource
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
	// Outbox keeps replies until the server takes them. Nil keeps them in memory.
	Outbox EmailOutboxStore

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

	// mu guards what the poller and turns share: messages in flight, the scan cursor and messages to look at again.
	mu       sync.Mutex
	inflight map[string]bool
	// cursor is the highest UID looked at under uidValidity; deferred are lower UIDs to look at again, taken in turn from after retryFrom.
	cursor      uint32
	deferred    map[uint32]bool
	retryFrom   uint32
	uidValidity uint32

	// durableOutbox is whether Outbox survives a restart; legacyChecked is whether a node without one has looked for old-outbox replies.
	durableOutbox bool
	legacyChecked bool

	// outboxMu guards sending, the replies being tried now; keepMu stops this node's own turns racing for one free slot.
	outboxMu sync.Mutex
	sending  map[string]bool
	keepMu   sync.Mutex

	// seenMu serialises reading and rewriting a sender's seen record; seen is that record when ChannelState is nil.
	seenMu sync.Mutex
	seen   map[string][]emailSeen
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
	durable := cfg.Outbox != nil
	if !durable {
		cfg.Outbox = &memEmailOutbox{slots: make(map[string]memEmailSlot)}
	}
	// No folding: a message folded into another's turn is marked read before that turn is admitted.
	if cfg.QueueMode == QueueDebounce || cfg.QueueMode == QueueSmart {
		logger.Info("email: queue_mode applies as serial on this channel; each message is its own turn", "queue_mode", cfg.QueueMode)
		cfg.QueueMode = QueueSerial
	}
	h := &EmailHandler{
		cfg:           cfg,
		runner:        runner,
		log:           logger,
		turns:         lifecycle.NewSlots(chatTurnMaxActive),
		conv:          newConversationLog(cfg.Sessions, cfg.Compactor, cfg.Conversation, logger),
		leaseRetry:    continuationLeaseRetryInterval,
		leaseWait:     emailLeaseWait,
		retryMin:      emailRetryMin,
		inflight:      make(map[string]bool),
		durableOutbox: durable,
		deferred:      make(map[uint32]bool),
		sending:       make(map[string]bool),
		seen:          make(map[string][]emailSeen),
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
	if err := h.moveLegacyOutbox(ctx); err != nil {
		h.log.Warn("email: could not move replies from the old outbox; trying again next poll", "err", err)
	}
	h.flushOutbox(ctx)
	callCtx, cancel := context.WithTimeout(ctx, emailCallTimeout)
	defer cancel()
	uids, err := src.Unseen(callCtx)
	if err != nil {
		return fmt.Errorf("email: search: %w", err)
	}
	candidates := h.candidates(src.UIDValidity(), uids)
	if len(candidates) == 0 {
		return nil
	}
	envs, err := src.Headers(callCtx, candidates)
	if err != nil {
		return fmt.Errorf("email: fetch headers: %w", err)
	}
	slices.SortFunc(envs, func(a, b mailbox.Envelope) int { return cmp.Compare(a.UID, b.UID) })
	for _, env := range envs {
		h.undefer(env.UID)
		if err := h.consider(ctx, src, env); err != nil {
			return err
		}
		// Only once considered, so a dropped connection looks at the message again.
		h.advance(env.UID)
	}
	return nil
}

// candidates picks the unread mail to look at, at most emailMaxPerPoll: deferred messages in turn, and those past the cursor, which keep at least emailFreshShare places. A new UIDVALIDITY starts the scan again.
func (h *EmailHandler) candidates(uidValidity uint32, unseen []uint32) []uint32 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if uidValidity != h.uidValidity {
		h.uidValidity, h.cursor, h.retryFrom = uidValidity, 0, 0
		clear(h.deferred)
	}
	unseen = slices.Sorted(slices.Values(unseen))
	unread := make(map[uint32]bool, len(unseen))
	var fresh, retry []uint32
	for _, uid := range unseen {
		unread[uid] = true
		switch {
		case h.deferred[uid]:
			retry = append(retry, uid)
		case uid > h.cursor && len(fresh) < emailMaxPerPoll:
			fresh = append(fresh, uid)
		}
	}
	// A deferred message read elsewhere needs nothing more.
	maps.DeleteFunc(h.deferred, func(uid uint32, _ bool) bool { return !unread[uid] })
	next, _ := slices.BinarySearch(retry, h.retryFrom+1)
	retry = slices.Concat(retry[next:], retry[:next])
	retry = retry[:min(len(retry), emailMaxPerPoll-min(len(fresh), emailFreshShare))]
	if len(retry) > 0 {
		h.retryFrom = retry[len(retry)-1]
	}
	return append(retry, fresh[:min(len(fresh), emailMaxPerPoll-len(retry))]...)
}

// advance moves the scan cursor past a considered message.
func (h *EmailHandler) advance(uid uint32) {
	h.mu.Lock()
	h.cursor = max(h.cursor, uid)
	h.mu.Unlock()
}

// deferUID marks a message to be looked at again on later polls.
func (h *EmailHandler) deferUID(uid uint32) {
	h.mu.Lock()
	h.deferred[uid] = true
	h.mu.Unlock()
}

func (h *EmailHandler) undefer(uid uint32) {
	h.mu.Lock()
	delete(h.deferred, uid)
	h.mu.Unlock()
}

// ignore leaves a message unread; the scan cursor moves past it, so it is not fetched again until a restart.
func (h *EmailHandler) ignore(uid uint32, msg string, args ...any) {
	h.log.Info("email: "+msg+"; left unread", append([]any{"uid", uid}, args...)...)
}

// consider decides whether one message becomes a turn: from a bound sender the receiving server authenticated, not automatic, not seen before.
func (h *EmailHandler) consider(ctx context.Context, src EmailSource, env mailbox.Envelope) error {
	hdr, err := mailbox.ParseHeader(env.Header)
	if err != nil {
		h.ignore(env.UID, "unreadable message", "err", err)
		return nil
	}
	if hdr.MessageID == "" {
		hdr.MessageID = fmt.Sprintf("uid-%d-%d@%s", src.UIDValidity(), env.UID, ChannelEmail)
	}
	switch {
	case hdr.From == h.cfg.Address:
		h.ignore(env.UID, "mail from the bot's own address")
		return nil
	case hdr.Automatic:
		h.ignore(env.UID, "automatic mail ignored")
		return nil
	}
	// Before identity resolution, which fails open to a derived id.
	scope, ok := h.resolveScope(hdr.From)
	if !ok {
		h.ignore(env.UID, "sender not in user_scopes", "sender", emailHash(hdr.From))
		return nil
	}
	if err := mailbox.Authenticate(hdr, h.cfg.TrustedAuthservIDs, h.cfg.TrustedSenderDomains, h.cfg.Address, time.Now()); err != nil {
		h.ignore(env.UID, "sender not authenticated", "sender", emailHash(hdr.From), "err", err)
		return nil
	}
	msg := emailMessage{uid: env.UID, uidValidity: src.UIDValidity(), sender: hdr.From, header: hdr, key: emailHash(hdr.MessageID), received: time.Now()}
	if !h.claim(msg.key) {
		return nil
	}
	prior, err := h.recordPending(ctx, msg.sender, msg.key)
	if err != nil {
		h.release(msg.key)
		h.deferUID(env.UID)
		h.log.Error("email: could not record the message; leaving it unread to retry", "uid", env.UID, "err", err)
		return nil
	}
	switch prior {
	case emailDone:
		// Handled before, and its read flag was lost: set it now.
		h.markSeen(ctx, msg)
		h.release(msg.key)
		return nil
	case emailParsing:
		// A poller stopped inside the parser; parsing it again would stall this one the same way.
		h.log.Warn("email: a poller stopped while reading this message; finishing it as unreadable", "uid", env.UID)
		h.finish(ctx, msg)
		return nil
	case emailPending:
		// Recorded by a poller that stopped before its turn was taken; nothing acted on it, so it runs now.
		h.log.Info("email: picking up a message recorded but never started", "uid", env.UID)
	}
	callCtx, cancel := context.WithTimeout(ctx, emailCallTimeout)
	raw, err := src.Body(callCtx, env.UID, env.Size)
	cancel()
	switch {
	case errors.Is(err, mailbox.ErrTooLarge):
		h.reply(ctx, msg, "That email is too large for me to read, so I haven't acted on it.")
		h.finish(ctx, msg)
		return nil
	case err != nil:
		h.forget(ctx, msg.sender, msg.key)
		h.release(msg.key)
		return fmt.Errorf("email: fetch message: %w", err)
	}
	if err := h.setParsing(ctx, msg.sender, msg.key, true); err != nil {
		h.release(msg.key)
		h.deferUID(env.UID)
		h.log.Error("email: could not record that the message is being read; leaving it unread to retry", "uid", env.UID, "err", err)
		return nil
	}
	parsed, err := mailbox.ParseMessage(raw)
	if clearErr := h.setParsing(ctx, msg.sender, msg.key, false); clearErr != nil {
		// Left marked, a restart finishes the message as unreadable rather than running it.
		h.log.Warn("email: could not clear the reading mark; a restart would treat the message as unreadable", "uid", env.UID, "err", clearErr)
	}
	if err != nil || (strings.TrimSpace(parsed.Text) == "" && parsed.Attachments == 0) {
		h.log.Info("email: message without readable text; marked read", "uid", env.UID, "err", err)
		h.finish(ctx, msg)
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

// emailSeenState is how far a recorded message got.
type emailSeenState int

const (
	emailUnseen emailSeenState = iota
	// emailPending is recorded before anything acts on a message; a poller that stops leaves it to be picked up.
	emailPending
	// emailParsing is a message whose parse began and never finished; the parser is not run on it again.
	emailParsing
	// emailDone is a message whose turn was taken, or that was let go on purpose.
	emailDone
)

// emailSeen is one message in a sender's record.
type emailSeen struct {
	Key  string `json:"k"`
	Done bool   `json:"d,omitempty"`
	// Parsing is set while the message is inside the parser, so a stalled parse is not repeated after a restart.
	Parsing bool `json:"p,omitempty"`
}

// recordPending records a message before anything acts on it, and reports how far an earlier record of it got.
func (h *EmailHandler) recordPending(ctx context.Context, sender, key string) (emailSeenState, error) {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	seen, err := h.loadSeen(ctx, sender)
	if err != nil {
		return emailUnseen, err
	}
	if i := slices.IndexFunc(seen, func(e emailSeen) bool { return e.Key == key }); i >= 0 {
		if seen[i].Done {
			return emailDone, nil
		}
		if seen[i].Parsing {
			return emailParsing, nil
		}
		return emailPending, nil
	}
	seen = append(seen, emailSeen{Key: key})
	if over := len(seen) - emailSeenPerSender; over > 0 {
		seen = seen[over:]
	}
	return emailUnseen, h.storeSeen(ctx, sender, seen)
}

// recordDone marks a recorded message as handled.
func (h *EmailHandler) recordDone(ctx context.Context, sender, key string) error {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCallTimeout)
	defer cancel()
	seen, err := h.loadSeen(ctx, sender)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(seen, func(e emailSeen) bool { return e.Key == key })
	if i < 0 {
		seen = append(seen, emailSeen{Key: key, Done: true})
	} else {
		seen[i].Done, seen[i].Parsing = true, false
	}
	return h.storeSeen(ctx, sender, seen)
}

// setParsing sets or clears the mark that a message is inside the parser.
func (h *EmailHandler) setParsing(ctx context.Context, sender, key string, on bool) error {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCallTimeout)
	defer cancel()
	seen, err := h.loadSeen(ctx, sender)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(seen, func(e emailSeen) bool { return e.Key == key })
	if i < 0 {
		return fmt.Errorf("email: message not recorded: %w", types.ErrNotFound)
	}
	seen[i].Parsing = on
	return h.storeSeen(ctx, sender, seen)
}

// forget takes a message the handler gave up on out of the record, so it is acted on when it is read again.
func (h *EmailHandler) forget(ctx context.Context, sender, key string) {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCallTimeout)
	defer cancel()
	seen, err := h.loadSeen(ctx, sender)
	if err == nil {
		err = h.storeSeen(ctx, sender, slices.DeleteFunc(seen, func(e emailSeen) bool { return e.Key == key }))
	}
	if err != nil {
		// Still pending, so the next poller to see it unread picks it up.
		h.log.Warn("email: could not clear a message from the record; it stays pending and will be picked up", "sender", emailHash(sender), "err", err)
	}
}

func (h *EmailHandler) loadSeen(ctx context.Context, sender string) ([]emailSeen, error) {
	if h.cfg.ChannelState == nil {
		return slices.Clone(h.seen[sender]), nil
	}
	raw, err := h.cfg.ChannelState.Get(ctx, ChannelEmail, "seen-"+emailHash(sender))
	switch {
	case errors.Is(err, types.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	var seen []emailSeen
	if err := json.Unmarshal(raw, &seen); err != nil {
		return nil, fmt.Errorf("email: seen record: %w", err)
	}
	return seen, nil
}

func (h *EmailHandler) storeSeen(ctx context.Context, sender string, seen []emailSeen) error {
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
		h.markHandled(ctx, msg)
		h.reply(ctx, msg, h.commands.Dispatch(ctx, CommandRequest{Name: name, Args: args, Claims: msg.claims, Session: session}))
		return
	}

	lease, disposition, held := h.admit(ctx, cacheKey(session), turnID, msg.text, msg.received)
	if held {
		// Not marked read and not kept as seen: nothing has acted on it, so a later poll tries again.
		h.log.Warn("email: conversation still held by another node; leaving the message unread", "turn_id", turnID)
		h.forget(ctx, msg.sender, msg.key)
		h.deferUID(msg.uid)
		return
	}
	// Done and read only now: the message is part of a turn, or was let go on purpose.
	h.markHandled(ctx, msg)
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
		Caps:                h.cfg.DefaultBudget.Caps(),
		ConversationHistory: prior.Messages,
		ConversationSummary: prior.Summary,
		WorkRestrictions:    turn.CombineRestrictions(turn.RestrictionsFrom(ctx), &pb.WorkRestrictions{LocalOnly: prior.LocalOnly}),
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
	newTurn := newTurnMessages(resp.Messages, resp.TurnStartIndex)
	h.conv.Append(responseContext(ctx, resp), session, turnID, newTurn)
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
		h.deferUID(msg.uid)
	}
}

// markHandled records the message as done, then marks it read, so a poller that takes over never runs it again.
func (h *EmailHandler) markHandled(ctx context.Context, msg emailMessage) {
	if err := h.recordDone(ctx, msg.sender, msg.key); err != nil {
		h.log.Warn("email: could not record a message as handled; it is marked read, so it will not run again unless it is marked unread", "uid", msg.uid, "err", err)
	}
	h.markSeen(ctx, msg)
}

// finish ends a message handled without a turn.
func (h *EmailHandler) finish(ctx context.Context, msg emailMessage) {
	h.markHandled(ctx, msg)
	h.release(msg.key)
}

// reply answers msg in its thread. The reply is kept in the outbox until the server accepts it, so a mail server that is down delays it rather than losing it.
func (h *EmailHandler) reply(ctx context.Context, msg emailMessage, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	refs := slices.Clone(msg.header.References)
	if !slices.Contains(refs, msg.header.MessageID) {
		refs = append(refs, msg.header.MessageID)
	}
	key := mailbox.ThreadKey(msg.header)
	id, err := mailbox.NewMessageID(key, h.cfg.Address)
	if err != nil {
		h.log.Error("email: reply not sent", "uid", msg.uid, "err", err)
		return
	}
	r := mailbox.Reply{
		MessageID:  id,
		To:         msg.sender,
		Subject:    msg.header.Subject,
		InReplyTo:  msg.header.MessageID,
		References: refs,
		ThreadKey:  key,
		Text:       capEmailReply(text),
	}
	ctx = context.WithoutCancel(ctx)
	out, kept := h.keep(ctx, r)
	h.send(ctx, out, kept)
	h.done(r.MessageID)
}

func (h *EmailHandler) done(id string) {
	h.outboxMu.Lock()
	delete(h.sending, id)
	h.outboxMu.Unlock()
}

// emailOutgoing is a reply kept in an outbox slot, with the slot and revision it was read at.
type emailOutgoing struct {
	Reply    mailbox.Reply
	Attempts int
	// InFlight is recorded before each attempt and cleared only when the server certainly did not take the reply.
	InFlight bool
	// MovedFrom names the old-outbox slot a moved reply came from; the reply is held until that slot is freed.
	MovedFrom string
	slot      string
	revision  uint64
}

// emailRecord is an outbox slot as stored; the text is bytes, so JSON grows it by a third whatever it holds.
type emailRecord struct {
	Reply     mailbox.Reply `json:"reply"`
	Body      []byte        `json:"body"`
	Attempts  int           `json:"attempts,omitempty"`
	InFlight  bool          `json:"in_flight,omitempty"`
	MovedFrom string        `json:"moved_from,omitempty"`
}

var errEmailRecordTooLarge = errors.New("email: reply headers too large for the outbox")

// encodeOutgoing encodes out within emailMaxRecordBytes, dropping References after the first until it fits, so the thread root survives; the reply to send is the one it returns.
func encodeOutgoing(out emailOutgoing) (mailbox.Reply, []byte, error) {
	r := out.Reply
	rec := emailRecord{Reply: r, Body: []byte(r.Text), Attempts: out.Attempts, InFlight: out.InFlight, MovedFrom: out.MovedFrom}
	rec.Reply.Text = ""
	for {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(rec); err != nil {
			return r, nil, err
		}
		if buf.Len() <= emailMaxRecordBytes {
			r.References = rec.Reply.References
			return r, buf.Bytes(), nil
		}
		refs := rec.Reply.References
		switch {
		case len(refs) > 2:
			// Drop roughly the excess from the oldest after the root, at least one, keeping the newest.
			over, cut := buf.Len()-emailMaxRecordBytes, 1
			for {
				over -= len(refs[cut]) + len(`"",`)
				if cut++; cut == len(refs)-1 || over <= 0 {
					break
				}
			}
			rec.Reply.References = slices.Concat(refs[:1], refs[cut:])
		case len(refs) == 2:
			rec.Reply.References = refs[:1]
		default:
			return r, nil, errEmailRecordTooLarge
		}
	}
}

func decodeOutgoing(raw []byte, out *emailOutgoing) error {
	var rec emailRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return err
	}
	out.Reply, out.Attempts, out.InFlight, out.MovedFrom = rec.Reply, rec.Attempts, rec.InFlight, rec.MovedFrom
	out.Reply.Text = string(rec.Body)
	return nil
}

// send makes one attempt at a reply. A kept reply the server certainly did not take goes back in its slot for the next poll; any other outcome frees the slot.
func (h *EmailHandler) send(ctx context.Context, out emailOutgoing, kept bool) {
	callCtx, cancel := context.WithTimeout(ctx, emailCallTimeout)
	_, err := h.cfg.Send(callCtx, out.Reply)
	cancel()
	retry := errors.Is(err, mailbox.ErrNotSent) && out.Attempts+1 < emailMaxSendAttempts
	switch {
	case err == nil:
	case retry:
		h.log.Warn("email: reply not accepted yet; it will be sent again on the next poll", "attempt", out.Attempts+1, "err", err)
	case errors.Is(err, mailbox.ErrNotSent), errors.Is(err, mailbox.ErrRefused):
		h.log.Error("email: reply not delivered; giving up", "attempts", out.Attempts+1, "err", err)
	default:
		// Sending again could deliver it twice.
		h.log.Error("email: reply may not have been delivered; not sending it again", "err", err)
	}
	if !kept {
		return
	}
	if retry {
		out.Attempts++
		out.InFlight = false
		err = h.storeSlot(ctx, &out, false)
	} else {
		err = h.storeSlot(ctx, &out, true)
	}
	if err != nil {
		h.log.Warn("email: could not update the outbox; the reply stays marked in flight and will not be sent again", "slot", out.slot, "err", err)
	}
}

// keep puts a reply in a free outbox slot, marked in flight, before its first attempt; false means it could not be kept and gets one attempt only.
func (h *EmailHandler) keep(ctx context.Context, r mailbox.Reply) (emailOutgoing, bool) {
	// In flight from here, so a flush in the meantime does not send it twice.
	h.outboxMu.Lock()
	h.sending[r.MessageID] = true
	h.outboxMu.Unlock()
	out, err := h.place(ctx, emailOutgoing{Reply: r, InFlight: true})
	if err != nil {
		h.log.Warn("email: could not keep the reply for a retry; sending it once", "err", err)
		return emailOutgoing{Reply: r}, false
	}
	return out, true
}

// place writes out to a free outbox slot.
func (h *EmailHandler) place(ctx context.Context, out emailOutgoing) (emailOutgoing, error) {
	h.keepMu.Lock()
	defer h.keepMu.Unlock()
	err := errors.New("outbox full")
	tries := 0
	for n := range emailMaxOutbox {
		free, used, lerr := h.loadSlot(ctx, emailOutboxSlot(n))
		if lerr != nil {
			err = lerr
			continue
		}
		if used {
			continue
		}
		out.slot, out.revision = free.slot, free.revision
		if err = h.storeSlot(ctx, &out, false); err == nil || errors.Is(err, errEmailRecordTooLarge) {
			return out, err
		}
		if tries++; tries == emailKeepTries {
			break
		}
	}
	return out, err
}

// flushOutbox offers each kept reply again; the poller calls it, so one node sends them.
func (h *EmailHandler) flushOutbox(ctx context.Context) {
	var unreadable error
	for n := range emailMaxOutbox {
		if ctx.Err() != nil {
			return
		}
		out, used, err := h.loadSlot(ctx, emailOutboxSlot(n))
		if err != nil {
			unreadable = err
			continue
		}
		if !used || !h.claimSend(out.Reply.MessageID) {
			continue
		}
		h.resend(ctx, out)
		h.done(out.Reply.MessageID)
	}
	if unreadable != nil {
		h.log.Warn("email: could not read part of the outbox; those replies wait for a later poll", "err", unreadable)
	}
}

// claimSend marks a reply as being tried here, refusing one already in flight.
func (h *EmailHandler) claimSend(id string) bool {
	h.outboxMu.Lock()
	defer h.outboxMu.Unlock()
	if h.sending[id] {
		return false
	}
	h.sending[id] = true
	return true
}

// resend tries a kept reply again once its slot is marked in flight at the revision read; a reply already in flight may have reached the server, so it is let go.
func (h *EmailHandler) resend(ctx context.Context, out emailOutgoing) {
	if out.MovedFrom != "" && !h.releaseMoved(ctx, &out) {
		return
	}
	if out.InFlight {
		h.log.Error("email: reply may have been delivered; not sending it again", "attempts", out.Attempts)
		if err := h.storeSlot(ctx, &out, true); err != nil {
			h.log.Warn("email: could not free an outbox slot; it is tried again on a later poll", "slot", out.slot, "err", err)
		}
		return
	}
	out.InFlight = true
	if err := h.storeSlot(ctx, &out, false); err != nil {
		// The slot moved since it was read, or the store is unreachable: either way this node does not hold the reply.
		h.log.Warn("email: outbox slot not claimed; not sending from it this poll", "slot", out.slot, "err", err)
		return
	}
	h.send(ctx, out, true)
}

func emailOutboxSlot(n int) string { return emailOutboxPrefix + strconv.Itoa(n) }

// loadSlot reads a slot; false means it is free.
func (h *EmailHandler) loadSlot(ctx context.Context, slot string) (emailOutgoing, bool, error) {
	raw, revision, err := h.cfg.Outbox.Load(ctx, slot)
	out := emailOutgoing{slot: slot, revision: revision}
	if err != nil || len(raw) == 0 {
		return out, false, err
	}
	if err := decodeOutgoing(raw, &out); err != nil {
		return out, false, fmt.Errorf("email: outbox %s: %w", slot, err)
	}
	return out, true, nil
}

// storeSlot writes out, or frees its slot, at the revision it was read at, and moves out to the new revision.
func (h *EmailHandler) storeSlot(ctx context.Context, out *emailOutgoing, free bool) error {
	var raw []byte
	if !free {
		r, encoded, err := encodeOutgoing(*out)
		if err != nil {
			return err
		}
		out.Reply, raw = r, encoded
	}
	if err := h.cfg.Outbox.Swap(ctx, out.slot, out.revision, raw); err != nil {
		return err
	}
	out.revision++
	return nil
}

// memEmailOutbox is the outbox for one process with no replicated store.
type memEmailOutbox struct {
	mu    sync.Mutex
	slots map[string]memEmailSlot
}

type memEmailSlot struct {
	value    []byte
	revision uint64
}

var errEmailOutboxConflict = errors.New("email: outbox slot changed since it was read")

func (m *memEmailOutbox) Load(_ context.Context, slot string) ([]byte, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.slots[slot]
	return slices.Clone(s.value), s.revision, nil
}

func (m *memEmailOutbox) Swap(_ context.Context, slot string, revision uint64, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.slots[slot].revision != revision {
		return errEmailOutboxConflict
	}
	m.slots[slot] = memEmailSlot{value: slices.Clone(value), revision: revision + 1}
	return nil
}

// emailLegacyOutgoing is a reply as the previous release kept it in channel state; Moving is unknown to that release, which drops any reply marked in flight.
type emailLegacyOutgoing struct {
	Reply    mailbox.Reply `json:"reply"`
	Attempts int           `json:"attempts,omitempty"`
	InFlight bool          `json:"in_flight,omitempty"`
	Moving   bool          `json:"moving,omitempty"`
}

// moveLegacyOutbox moves replies the previous release kept in channel state into the outbox, only when the outbox is durable. Each is marked in flight in the old slot first, so a node on that release taking the lease mid-move drops it, and is held in the outbox until its old slot is freed, so it is never sent while a copy remains.
func (h *EmailHandler) moveLegacyOutbox(ctx context.Context) error {
	if h.cfg.ChannelState == nil {
		return nil
	}
	if !h.durableOutbox {
		h.warnLegacyKept(ctx)
		return nil
	}
	for n := range emailLegacyOutboxSlots {
		slot := emailOutboxSlot(n)
		raw, err := h.legacySlot(ctx, slot)
		if err != nil {
			return err
		}
		if len(raw) == 0 {
			continue
		}
		held, err := h.moveLegacyReply(ctx, slot, raw)
		if err != nil {
			return err
		}
		if err := h.cfg.ChannelState.Put(ctx, ChannelEmail, slot, nil); err != nil {
			return err
		}
		if held.MovedFrom != "" {
			h.releaseMoved(ctx, &held)
		}
	}
	return nil
}

// warnLegacyKept says once that replies wait in the old outbox, which a node without a durable outbox leaves alone rather than move them where a restart would lose them.
func (h *EmailHandler) warnLegacyKept(ctx context.Context) {
	if h.legacyChecked {
		return
	}
	h.legacyChecked = true
	for n := range emailLegacyOutboxSlots {
		if raw, err := h.legacySlot(ctx, emailOutboxSlot(n)); err == nil && len(raw) > 0 {
			h.log.Warn("email: replies wait in the old outbox; they are moved and sent once a memory key is configured")
			return
		}
	}
}

func (h *EmailHandler) legacySlot(ctx context.Context, slot string) ([]byte, error) {
	raw, err := h.cfg.ChannelState.Get(ctx, ChannelEmail, slot)
	if errors.Is(err, types.ErrNotFound) {
		return nil, nil
	}
	return raw, err
}

// moveLegacyReply places one old-outbox reply in the outbox, held, unless its outcome is unknown; a reply already placed is returned as it is.
func (h *EmailHandler) moveLegacyReply(ctx context.Context, slot string, raw []byte) (emailOutgoing, error) {
	var old emailLegacyOutgoing
	if err := json.Unmarshal(raw, &old); err != nil {
		h.log.Error("email: unreadable reply in the old outbox; dropping it", "slot", slot, "err", err)
		return emailOutgoing{}, nil
	}
	if old.InFlight && !old.Moving {
		h.log.Error("email: reply may have been delivered; not sending it again", "attempts", old.Attempts)
		return emailOutgoing{}, nil
	}
	if !old.Moving {
		old.InFlight, old.Moving = true, true
		marked, err := json.Marshal(old)
		if err != nil {
			return emailOutgoing{}, err
		}
		if err := h.cfg.ChannelState.Put(ctx, ChannelEmail, slot, marked); err != nil {
			return emailOutgoing{}, err
		}
	}
	if placed, found, err := h.holds(ctx, old.Reply.MessageID); err != nil || found {
		return placed, err
	}
	old.Reply.Text = capEmailReply(old.Reply.Text)
	placed, err := h.place(ctx, emailOutgoing{Reply: old.Reply, Attempts: old.Attempts, MovedFrom: slot})
	if errors.Is(err, errEmailRecordTooLarge) {
		h.log.Error("email: reply in the old outbox is too large to keep; dropping it", "err", err)
		return emailOutgoing{}, nil
	}
	return placed, err
}

// releaseMoved lifts a moved reply's hold once its old slot no longer holds it, freeing that slot first if it does; false means it stays held.
func (h *EmailHandler) releaseMoved(ctx context.Context, out *emailOutgoing) bool {
	raw, err := h.legacySlot(ctx, out.MovedFrom)
	if err != nil {
		return false
	}
	var old emailLegacyOutgoing
	if len(raw) > 0 && json.Unmarshal(raw, &old) == nil && old.Reply.MessageID == out.Reply.MessageID {
		if !old.Moving || h.cfg.ChannelState.Put(ctx, ChannelEmail, out.MovedFrom, nil) != nil {
			return false
		}
	}
	held := out.MovedFrom
	out.MovedFrom = ""
	if err := h.storeSlot(ctx, out, false); err != nil {
		out.MovedFrom = held
		h.log.Warn("email: could not release a moved reply; it is tried again on a later poll", "slot", out.slot, "err", err)
		return false
	}
	return true
}

// holds finds the reply with this Message-ID in the outbox.
func (h *EmailHandler) holds(ctx context.Context, id string) (emailOutgoing, bool, error) {
	for n := range emailMaxOutbox {
		out, used, err := h.loadSlot(ctx, emailOutboxSlot(n))
		if err != nil {
			return out, false, err
		}
		if used && out.Reply.MessageID == id {
			return out, true, nil
		}
	}
	return emailOutgoing{}, false, nil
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
