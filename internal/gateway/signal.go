package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/signalcli"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// ChannelSignal is this channel's kind, as it appears in a SessionRef,
// an [identity.aliases] key prefix, a [[user.channels]] binding and a
// policy resource.
const ChannelSignal = "signal"

const (
	// signalSeenPerSender is how many of a sender's latest message
	// timestamps are kept to recognise a redelivery. signal-cli
	// redelivers only what it pushed before it acknowledged the message
	// to Signal's server, so the window is a handful of messages wide.
	signalSeenPerSender = 64

	// signalMaxReplyBytes caps one outgoing message. signal-cli sends
	// anything over Signal's 2,000-byte body as a text attachment, as
	// the apps do; this bounds what one reply can make it send.
	signalMaxReplyBytes = 64 << 10

	// signalTypingInterval refreshes the typing indicator, which
	// Signal's apps clear after fifteen seconds. Each refresh is a
	// message to the sender's devices, so it is not sent at Telegram's
	// pace.
	signalTypingInterval = 10 * time.Second

	// signalCallTimeout bounds one call to signal-cli on the reply path.
	signalCallTimeout = 30 * time.Second

	// signalLeaseWait is how long a message waits for a conversation
	// another node still holds, as one does through an ownership
	// handoff: long enough for that node's turn to reach its hard
	// timeout and finish.
	signalLeaseWait = DefaultHardTimeout + time.Minute
)

// signalTruncated ends a reply cut at signalMaxReplyBytes.
const signalTruncated = "\n\n[reply truncated]"

// SignalConfig wires the Signal channel. Fields shared with Telegram and
// Slack carry the same meaning as theirs.
type SignalConfig struct {
	// UserScopes maps a sender's ACI to a lobslaw scope. The phone number
	// is not an identity: numbers change and can be hidden, the ACI does
	// not. It is the only way in: a sender with no entry, or an empty
	// one, is dropped, and the gateway's unknown_user_scope does not
	// apply, so nobody unlisted reaches the bot until pairing does.
	UserScopes map[string]string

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
	TypingInterval   time.Duration
	InterimTimeout   time.Duration
	HardTimeout      time.Duration
	Soul             func() *types.SoulConfig

	SessionGrants     SessionGrants
	CommandAuthorizer CommandAuthorizer

	// Prompts, ConfirmationTTL, Approvals and ApprovalRules carry the
	// same meaning as Telegram's and Slack's. Nil Prompts leaves a turn
	// that needs confirmation paused, saying why.
	Prompts         Prompts
	ConfirmationTTL time.Duration
	Approvals       SessionApprover
	ApprovalRules   *policy.ApprovalRules

	// ChannelState keeps the timestamps of messages already handled, so
	// one signal-cli redelivers after a restart never runs a second
	// turn, and the prompts each sender may answer. Nil keeps both in
	// memory only, which a restart forgets.
	ChannelState ChannelStateStore

	Logger *slog.Logger
}

// SignalHandler answers Signal direct messages. signal-cli is supervised
// elsewhere; Serve is handed each running child's client and receives
// from it.
type SignalHandler struct {
	cfg    SignalConfig
	runner turn.Runner
	log    *slog.Logger

	gate     *TurnGate
	turns    lifecycle.Slots
	conv     *conversationLog
	commands *CommandSet

	clientMu sync.Mutex
	client   *signalcli.Client

	// leases, when a leaser is wired, waits for a conversation another
	// node holds, and tells that from a message the queue let go: the
	// gate reports both as Dropped. leaseRetry and leaseWait pace and
	// bound the wait.
	leases     *retryLeaser
	leaseRetry time.Duration
	leaseWait  time.Duration

	// seenMu serialises reading and rewriting a sender's record of
	// handled timestamps. seen is that record when ChannelState is nil.
	seenMu sync.Mutex
	seen   map[string][]int64

	// promptsMu serialises a sender's record of the confirmation they
	// may answer. pendingPrompts is that record when ChannelState is nil,
	// and otherwise the copy this node last wrote, which names the
	// confirmation in a stored record that can no longer be read.
	promptsMu      sync.Mutex
	pendingPrompts map[string]signalPending

	// pendingScope is the operation behind each prompt that offered a
	// scoped approval, for the grant its answer records.
	pendingScopeMu sync.Mutex
	pendingScope   map[string]scopedOperation
}

// NewSignalHandler builds the handler. A user_scopes key that is not an
// ACI is refused: it could never match a sender, so the person it was
// written for would be locked out without a word.
func NewSignalHandler(cfg SignalConfig, runner turn.Runner) (*SignalHandler, error) {
	if runner == nil {
		return nil, errors.New("signal: runner required")
	}
	scopes := make(map[string]string, len(cfg.UserScopes))
	keyFor := make(map[string]string, len(cfg.UserScopes))
	// Sorted, so a conflict is reported the same way every time.
	for _, k := range slices.Sorted(maps.Keys(cfg.UserScopes)) {
		aci := strings.ToLower(strings.TrimSpace(k))
		if !signalcli.IsACI(aci) {
			return nil, fmt.Errorf("signal: user_scopes key %q is not an ACI; Signal senders are keyed by their account UUID, not their number", k)
		}
		// Keeping either would let map order decide this sender's access.
		if prev, dup := keyFor[aci]; dup {
			return nil, fmt.Errorf("signal: user_scopes keys %q and %q are the same ACI; keep one", prev, k)
		}
		keyFor[aci] = k
		scopes[aci] = cfg.UserScopes[k]
	}
	cfg.UserScopes = scopes
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.ChannelState == nil {
		logger.Warn("signal: no channel state store; a message redelivered after a restart may be answered twice")
	}
	// No folding: a message folded into another's turn is marked read
	// before that turn is admitted, and would be lost with it if the
	// conversation's lease were refused.
	if cfg.QueueMode == QueueDebounce || cfg.QueueMode == QueueSmart {
		logger.Info("signal: queue_mode applies as serial on this channel; each message is its own turn", "queue_mode", cfg.QueueMode)
		cfg.QueueMode = QueueSerial
	}
	h := &SignalHandler{
		cfg:            cfg,
		runner:         runner,
		log:            logger,
		turns:          lifecycle.NewSlots(chatTurnMaxActive),
		conv:           newConversationLog(cfg.Sessions, cfg.Compactor, cfg.Conversation, logger),
		leaseRetry:     continuationLeaseRetryInterval,
		leaseWait:      signalLeaseWait,
		seen:           make(map[string][]int64),
		pendingPrompts: make(map[string]signalPending),
		pendingScope:   make(map[string]scopedOperation),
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

// signalMessage is one direct message the handler accepted.
type signalMessage struct {
	sender    string // the ACI
	timestamp int64
	text      string
	claims    *types.Claims
	// received is when the client read it from signal-cli: time spent
	// in the client's buffer, being recorded and resolving its sender
	// all count against its wait for the conversation's lease.
	received time.Time
	// quoted is the timestamp of the message it replies to, or zero.
	quoted int64
}

// Serve receives from c until signal-cli's output ends or ctx does. It
// is the supervisor's Serve: ctx is the channel's, so a turn outlives a
// restart of signal-cli and replies through whichever child is running.
func (h *SignalHandler) Serve(ctx context.Context, c *signalcli.Client) error {
	h.setClient(c)
	defer h.clearClient(c)
	if err := c.Subscribe(ctx); err != nil {
		return fmt.Errorf("signal: subscribe: %w", err)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case env, ok := <-c.Events():
			if !ok {
				return nil
			}
			msg, ok := h.accept(ctx, env)
			if !ok {
				continue
			}
			go func() {
				// Recover has logged it; the turn's defers released its conversation.
				_ = lifecycle.Recover(h.log, func() error { h.handleTurn(ctx, msg); return nil })
			}()
		}
	}
}

func (h *SignalHandler) setClient(c *signalcli.Client) {
	h.clientMu.Lock()
	h.client = c
	h.clientMu.Unlock()
}

func (h *SignalHandler) clearClient(c *signalcli.Client) {
	h.clientMu.Lock()
	if h.client == c {
		h.client = nil
	}
	h.clientMu.Unlock()
}

func (h *SignalHandler) currentClient() *signalcli.Client {
	h.clientMu.Lock()
	defer h.clientMu.Unlock()
	return h.client
}

// accept decides, in arrival order, whether env becomes a turn: a direct
// text message, from a sender with a scope, not seen before. Runs on
// Serve's loop, so the record of what was seen needs no lock.
func (h *SignalHandler) accept(ctx context.Context, env signalcli.Envelope) (signalMessage, bool) {
	dm := env.DataMessage
	switch {
	case dm == nil:
		// A receipt, a typing indicator, a sync from the bot's own
		// devices: nothing anyone said to the bot.
		return signalMessage{}, false
	case dm.GroupInfo != nil:
		h.log.Debug("signal: group message ignored; only direct messages are answered")
		return signalMessage{}, false
	case strings.TrimSpace(dm.Message) == "":
		// A reaction, a deletion, or an attachment with no text.
		h.log.Debug("signal: message without text ignored", "sender", env.SourceUUID)
		return signalMessage{}, false
	}
	// Before identity resolution, which fails open to a derived id: an
	// unmapped sender must be refused here or not at all.
	scope, ok := h.resolveScope(env.SourceUUID)
	if !ok {
		h.log.Debug("signal: sender not in user_scopes; dropping", "sender", env.SourceUUID)
		return signalMessage{}, false
	}
	first, err := h.firstDelivery(ctx, env.SourceUUID, env.Timestamp)
	if err != nil {
		// Not run: a turn whose record could not be kept is one a
		// restart could run again.
		h.log.Error("signal: could not record the message; not acting on it", "sender", env.SourceUUID, "err", err)
		h.reply(ctx, env.SourceUUID, "I couldn't record that message, so I haven't acted on it. Please send it again.")
		h.receipt(ctx, env.SourceUUID, env.Timestamp)
		return signalMessage{}, false
	}
	if !first {
		h.log.Debug("signal: redelivered message ignored", "sender", env.SourceUUID, "timestamp", env.Timestamp)
		return signalMessage{}, false
	}
	claims := &types.Claims{UserID: h.principalFor(ctx, env.SourceUUID), Scope: scope}
	claims.Roles = h.rolesFor(claims.UserID)
	msg := signalMessage{sender: env.SourceUUID, timestamp: env.Timestamp, text: dm.Message, claims: claims, received: env.Received}
	if dm.Quote != nil {
		msg.quoted = dm.Quote.ID
	}
	return msg, true
}

func (h *SignalHandler) resolveScope(aci string) (string, bool) {
	scope := strings.TrimSpace(h.cfg.UserScopes[aci])
	return scope, scope != ""
}

// signalUserIdentity is the channel's own name for a sender with no
// operator binding.
func signalUserIdentity(aci string) string { return "signal-" + aci }

func (h *SignalHandler) principalFor(ctx context.Context, aci string) string {
	fallback := signalUserIdentity(aci)
	if h.cfg.Identity == nil {
		return fallback
	}
	principal, err := h.cfg.Identity.ResolveChannel(ctx, ChannelSignal, aci, fallback)
	if err != nil {
		h.log.Warn("signal: identity lookup failed; using the channel id", "sender", aci, "err", err)
	}
	if principal.IsZero() || principal.ID() == "" || principal.ID() == types.AnonymousUserID {
		return fallback
	}
	return principal.ID()
}

func (h *SignalHandler) rolesFor(userID string) []string {
	if h.cfg.Roles == nil {
		return nil
	}
	return h.cfg.Roles(userID)
}

// firstDelivery reports whether sender's message at timestamp is new,
// and records it before anything acts on it. A sender's timestamps are
// the message ids Signal itself uses, so the pair names one message.
func (h *SignalHandler) firstDelivery(ctx context.Context, sender string, timestamp int64) (bool, error) {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	seen, err := h.loadSeen(ctx, sender)
	if err != nil {
		return false, err
	}
	if slices.Contains(seen, timestamp) {
		return false, nil
	}
	seen = append(seen, timestamp)
	if over := len(seen) - signalSeenPerSender; over > 0 {
		seen = seen[over:]
	}
	if err := h.storeSeen(ctx, sender, seen); err != nil {
		return false, err
	}
	return true, nil
}

// forget takes a message the handler gave up on out of the record, so a
// redelivery of it is acted on rather than taken for a duplicate.
func (h *SignalHandler) forget(ctx context.Context, sender string, timestamp int64) {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signalCallTimeout)
	defer cancel()
	seen, err := h.loadSeen(ctx, sender)
	if err == nil {
		err = h.storeSeen(ctx, sender, slices.DeleteFunc(seen, func(ts int64) bool { return ts == timestamp }))
	}
	if err != nil {
		h.log.Warn("signal: could not clear a message from the record; a redelivery of it will be ignored", "sender", sender, "err", err)
	}
}

func (h *SignalHandler) loadSeen(ctx context.Context, sender string) ([]int64, error) {
	if h.cfg.ChannelState == nil {
		return h.seen[sender], nil
	}
	raw, err := h.cfg.ChannelState.Get(ctx, ChannelSignal, "seen-"+sender)
	switch {
	case errors.Is(err, types.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	var seen []int64
	if err := json.Unmarshal(raw, &seen); err != nil {
		return nil, fmt.Errorf("signal: seen record for %s: %w", sender, err)
	}
	return seen, nil
}

func (h *SignalHandler) storeSeen(ctx context.Context, sender string, seen []int64) error {
	if h.cfg.ChannelState == nil {
		h.seen[sender] = seen
		return nil
	}
	raw, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	return h.cfg.ChannelState.Put(ctx, ChannelSignal, "seen-"+sender, raw)
}

// handleTurn runs one accepted message, in the same order as Telegram's
// and Slack's handlers: commands, the conversation's gate, the transcript,
// the run under the responsiveness guards, the reply. Once through the
// gate, a message is checked against the confirmation waiting for its
// sender, if there is one: it answers it, or cancels it and runs as a
// turn.
func (h *SignalHandler) handleTurn(ctx context.Context, msg signalMessage) {
	turnID := "signal-" + msg.sender + "-" + strconv.FormatInt(msg.timestamp, 10)
	// The ACI is the conversation: a DM has one other party, and the
	// client has checked it is a canonical UUID, which session keys
	// accept as it is.
	session := SessionRef{Channel: ChannelSignal, ChannelID: msg.sender, UserID: msg.claims.UserID}

	if name, args, ok := telegramCommand(msg.text); ok && h.commands.Has(name) {
		h.receipt(ctx, msg.sender, msg.timestamp)
		// Starting afresh drops the paused turn too, rather than leave it
		// to resume into what the sender asked to drop.
		var note string
		if signalCommandDropsConfirmation(name, args) {
			note = h.cancelWaiting(ctx, msg)
		}
		out := h.commands.Dispatch(ctx, CommandRequest{
			Name: name, Args: args, Claims: msg.claims, Session: session,
		})
		if note != "" {
			out += "\n\n" + note
		}
		h.reply(ctx, msg.sender, out)
		return
	}

	lease, disposition, held := h.admit(ctx, cacheKey(session), turnID, msg.text, msg.received)
	if held {
		// Not marked read and not kept as seen: nothing has acted on it.
		h.log.Warn("signal: conversation still held by another node; asking the sender to resend", "turn_id", turnID)
		h.forget(ctx, msg.sender, msg.timestamp)
		h.reply(ctx, msg.sender, "I couldn't pick that message up just now. Please send it again.")
		return
	}
	// Read only now: the message is part of a turn, or was let go on
	// purpose. One that never got this far was never acted on.
	h.receipt(ctx, msg.sender, msg.timestamp)
	switch disposition {
	case Folded:
		return
	case Dropped:
		h.log.Info("signal: message dropped by queue policy", "turn_id", turnID, "mode", h.gate.Mode())
		if h.gate.Mode() == QueueOff {
			h.reply(ctx, msg.sender, "Still working on your previous message. Send that again once I've replied.")
		}
		return
	}
	defer lease.Release()
	outer := ctx
	ctx = lease.Context()
	// In the conversation's order, so no turn's reply can come between a
	// confirmation and the message that answers it.
	if h.settlePending(outer, lease, msg) {
		return
	}
	if !h.turns.TryAcquire() {
		h.log.Warn("signal: turn capacity reached; asking the sender to retry", "turn_id", turnID)
		h.reply(ctx, msg.sender, turnCapacityReply)
		return
	}
	defer h.turns.Release()

	prior := h.conv.Load(ctx, session)
	body := strings.Join(lease.Batch, "\n")
	if body == "" {
		body = msg.text
	}
	req := turn.Request{
		Message:             body,
		Claims:              msg.claims,
		TurnID:              turnID,
		Caps:                h.cfg.DefaultBudget.Caps(),
		ConversationHistory: prior.Messages,
		ConversationSummary: prior.Summary,
		WorkRestrictions:    turn.CombineRestrictions(turn.RestrictionsFrom(ctx), &pb.WorkRestrictions{LocalOnly: prior.LocalOnly}),
		UntrustedExposure:   prior.UntrustedExposure,
		ConnectorProvenance: prior.ConnectorProvenance,
		Channel:             ChannelSignal,
		ChannelID:           msg.sender,
		BotID:               resolveTeamBot(ctx, h.cfg.TeamRouter, ChannelSignal, msg.sender, msg.claims.UserID),
	}

	responder := &signalResponder{h: h, recipient: msg.sender}
	turnCtx, cleanup := startResponsiveness(ctx, responder, ResponsivenessConfig{
		TypingInterval: orSignalTyping(h.cfg.TypingInterval),
		InterimTimeout: h.cfg.InterimTimeout,
		HardTimeout:    h.cfg.HardTimeout,
		Soul:           h.cfg.Soul,
	})
	defer cleanup()

	resp, err := h.runner.Run(turnCtx, req)
	err = leaseExecutionError(turnCtx, err)
	if err != nil {
		h.log.Error("signal: agent error", "turn_id", turnID, "err", err)
		h.reply(ctx, msg.sender, classifyAgentError(err))
		return
	}
	newTurn := newTurnMessages(resp.Messages, resp.TurnStartIndex)
	h.conv.Append(responseContext(ctx, resp), session, turnID, newTurn)

	if resp.NeedsConfirmation {
		h.raiseConfirmation(ctx, req, resp, session, msg.sender)
		return
	}
	text := resp.Reply
	if text != "" {
		text = h.cfg.Notices.Append(ctx, ChannelSignal, msg.sender, grantSubject(msg.claims), resp.Reply,
			"user:"+signalUserIdentity(msg.sender))
	}
	h.reply(ctx, msg.sender, signalReplyText(text, resp.Attachments))
}

// admit takes the conversation for a turn through the gate. held is
// true if the conversation's lease was refused throughout: the gate
// reports that as Dropped too, and only the leaser knows which it was.
// The wait for the lease counts from arrived, so a message queued behind
// another that is waiting gets no longer to wait than that one.
func (h *SignalHandler) admit(ctx context.Context, key, turnID, text string, arrived time.Time) (lease *Lease, d Disposition, held bool) {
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

// retryLeaser waits out a conversation another node holds, as one does
// through an ownership handoff. The gate takes the lease while it holds
// the message's place in the local queue, so waiting here, rather than
// after the gate gives up, keeps later messages behind this one, as a
// continuation's retry in TurnGate.mint does. Each message waits until
// its own deadline, set from when it arrived, and is asked for the lease
// at least once. It records the turns it gave up on, for admit.
type retryLeaser struct {
	inner SessionLeaser
	// pace gives the retry interval and the wait for a message with no deadline.
	pace leasePacer

	mu        sync.Mutex
	deadlines map[string]time.Time
	refused   map[string]bool
}

// start sets turnID's deadline, before the gate asks for its lease.
func (l *retryLeaser) start(turnID string, deadline time.Time) {
	l.mu.Lock()
	l.deadlines[turnID] = deadline
	l.mu.Unlock()
}

// settle reports whether turnID's lease was refused, and forgets it.
func (l *retryLeaser) settle(turnID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	refused := l.refused[turnID]
	delete(l.refused, turnID)
	delete(l.deadlines, turnID)
	return refused
}

func (l *retryLeaser) deadline(turnID string) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if d, ok := l.deadlines[turnID]; ok {
		return d
	}
	_, wait := l.pace.leasePace()
	return time.Now().Add(wait)
}

// leasePacer is the channel a retryLeaser waits for.
type leasePacer interface {
	leasePace() (retry, wait time.Duration)
}

func (h *SignalHandler) leasePace() (time.Duration, time.Duration) { return h.leaseRetry, h.leaseWait }

func (l *retryLeaser) AcquireLease(ctx context.Context, key, turnID string) (LeaseHandle, error) {
	deadline := l.deadline(turnID)
	retry, _ := l.pace.leasePace()
	handle, err := l.inner.AcquireLease(ctx, key, turnID)
	for errors.Is(err, ErrLeaseUnavailable) && time.Now().Before(deadline) && ctx.Err() == nil {
		timer := time.NewTimer(min(retry, time.Until(deadline)))
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		if ctx.Err() != nil {
			break
		}
		handle, err = l.inner.AcquireLease(ctx, key, turnID)
	}
	if err != nil {
		l.mu.Lock()
		l.refused[turnID] = true
		l.mu.Unlock()
	}
	return handle, err
}

// reply sends text to recipient through the running signal-cli. Errors
// are logged: the turn has happened, and there is nowhere left to report
// a failed delivery.
func (h *SignalHandler) reply(ctx context.Context, recipient, text string) {
	if err := h.send(ctx, recipient, text); err != nil {
		h.log.Error("signal: reply not delivered", "recipient", recipient, "err", err)
	}
}

func (h *SignalHandler) send(ctx context.Context, recipient, text string) error {
	_, err := h.sendStamped(ctx, recipient, text)
	return err
}

// sendStamped sends text and returns the sent message's timestamp, which
// a reply quoting it carries.
func (h *SignalHandler) sendStamped(ctx context.Context, recipient, text string) (int64, error) {
	if strings.TrimSpace(text) == "" {
		return 0, nil
	}
	c := h.currentClient()
	if c == nil {
		return 0, errors.New("signal-cli is not running")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signalCallTimeout)
	defer cancel()
	return c.Send(ctx, recipient, capReply(text))
}

// receipt marks a message read. Best effort: a missing receipt costs the
// sender a tick, not the turn.
func (h *SignalHandler) receipt(ctx context.Context, sender string, timestamp int64) {
	c := h.currentClient()
	if c == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signalCallTimeout)
	defer cancel()
	if err := c.SendReceipt(ctx, sender, timestamp); err != nil {
		h.log.Debug("signal: read receipt not sent", "sender", sender, "err", err)
	}
}

// capReply cuts text to signalMaxReplyBytes on a rune boundary.
func capReply(text string) string {
	if len(text) <= signalMaxReplyBytes {
		return text
	}
	cut := signalMaxReplyBytes - len(signalTruncated)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + signalTruncated
}

func orSignalTyping(d time.Duration) time.Duration {
	if d == 0 {
		return signalTypingInterval
	}
	return d
}

// signalResponder is the Signal side of the Responder contract, one per
// turn.
type signalResponder struct {
	h         *SignalHandler
	recipient string
}

func (r *signalResponder) Typing(ctx context.Context) error {
	c := r.h.currentClient()
	if c == nil {
		return errors.New("signal-cli is not running")
	}
	ctx, cancel := context.WithTimeout(ctx, signalCallTimeout)
	defer cancel()
	return c.SendTyping(ctx, r.recipient)
}

func (r *signalResponder) Interim(ctx context.Context, text string) error {
	return r.h.send(ctx, r.recipient, text)
}

func (r *signalResponder) Final(ctx context.Context, text string) error {
	return r.h.send(ctx, r.recipient, text)
}

// Prompt sends the question with its answers numbered, since Signal has
// no buttons. The reply is one of the numbers, or yes for the first
// (approve once) or no for the last (deny).
func (r *signalResponder) Prompt(ctx context.Context, c Confirmation) error {
	return r.h.send(ctx, r.recipient, signalPromptText(c))
}

func signalPromptText(c Confirmation) string {
	var b strings.Builder
	reason, cut := signalReason(c.Reason)
	b.WriteString(reason)
	if cut {
		b.WriteString("\n\nThis is too long to show in full here, so over Signal it can only be denied.")
	}
	b.WriteString("\n\nReply with a number:")
	for i, o := range c.Options {
		fmt.Fprintf(&b, "\n%d. %s", i+1, o.Label)
	}
	yes, no := signalWordAnswers(c.Options)
	switch {
	case yes && no:
		fmt.Fprintf(&b, "\n\nOr reply yes for 1, or no for %d.", len(c.Options))
	case yes:
		b.WriteString("\n\nOr reply yes for 1.")
	case no:
		fmt.Fprintf(&b, "\n\nOr reply no for %d.", len(c.Options))
	}
	return b.String()
}

// signalWordAnswers reports whether yes and no answer options: yes
// stands for the first when it is approve once, no for the last when it
// is deny.
func signalWordAnswers(options []ConfirmationOption) (yes, no bool) {
	if len(options) == 0 {
		return false, false
	}
	return options[0].Verb == "approve", options[len(options)-1].Verb == "deny"
}

// signalAnswerChoices names the replies options accept, as in "reply
// with one of the numbers 1 to 5, or yes, or no".
func signalAnswerChoices(options []ConfirmationOption) string {
	choices := "1"
	if len(options) > 1 {
		choices = fmt.Sprintf("one of the numbers 1 to %d", len(options))
	}
	yes, no := signalWordAnswers(options)
	if yes {
		choices += ", or yes"
	}
	if no {
		choices += ", or no"
	}
	return choices
}

// signalReasonMax bounds the reason as sent, so a long one cannot push
// the answers below it past the cap on a message. A reason cut to fit
// is not one the sender has seen, so it can only be denied.
const signalReasonMax = 4 << 10

// signalReasonWidth is the longest line of a reason as sent, in runes.
// A longer line would be wrapped by the phone, and the wrapped part
// would start without its marker.
const signalReasonWidth = 40

// signalReasonCut reports whether reason is too long to send in full.
func signalReasonCut(reason string) bool {
	_, cut := signalReason(reason)
	return cut
}

// signalReasonText is a confirmation's reason as sent. The reason can be
// a command the model chose, so it is set apart as a block with "> " at
// the start of every line, and nothing in it can stand where an answer
// would. Every character that starts a new line in a Signal app does so
// here; invisible format characters, which can reorder a line or hide
// its marker, are dropped; runs of blank characters become one space;
// and lines are wrapped here, short enough that a phone will not wrap
// them again and start a line without the marker.
func signalReasonText(reason string) string {
	text, _ := signalReason(reason)
	return text
}

// signalReason renders reason as signalReasonText does, and reports
// whether it had to be cut short.
func signalReason(reason string) (string, bool) {
	var b strings.Builder
	b.WriteString("Confirmation required:")
	for _, line := range signalReasonLines(reason) {
		for _, part := range wrapRunes(line, signalReasonWidth) {
			if b.Len()+len("\n> ")+len(part) > signalReasonMax {
				b.WriteString("\n> (cut short)")
				return b.String(), true
			}
			b.WriteString("\n> ")
			b.WriteString(part)
		}
	}
	return b.String(), false
}

// signalReasonLines splits reason at every hard line break, drops
// control and invisible format characters, and folds each run of blank
// characters into one space.
func signalReasonLines(reason string) []string {
	var (
		lines []string
		b     strings.Builder
		blank bool
	)
	end := func() {
		lines = append(lines, strings.TrimSpace(b.String()))
		b.Reset()
		blank = false
	}
	for _, r := range reason {
		switch {
		case r == '\n' || r == '\r' || r == '\v' || r == '\f' || r == '\u0085' || r == '\u2028' || r == '\u2029':
			end()
		case signalBlank(r):
			blank = true
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
		default:
			if blank && b.Len() > 0 {
				b.WriteByte(' ')
			}
			blank = false
			b.WriteRune(r)
		}
	}
	end()
	return lines
}

// signalBlank reports whether r shows as empty space: Unicode's spaces,
// and the letters and symbols that render as nothing visible.
func signalBlank(r rune) bool {
	switch r {
	case '\u2800', '\u3164', '\u115f', '\u1160', '\uffa0', '\u17b4', '\u17b5', '\u034f':
		return true
	}
	return unicode.IsSpace(r)
}

// wrapRunes splits line into parts of at most width runes, at the last
// space that fits where there is one.
func wrapRunes(line string, width int) []string {
	var parts []string
	for utf8.RuneCountInString(line) > width {
		cut, n := 0, 0
		for i := range line {
			if n == width {
				cut = i
				break
			}
			n++
		}
		part := line[:cut]
		if sp := strings.LastIndexByte(part, ' '); sp > 0 {
			part = line[:sp]
			line = line[sp+1:]
		} else {
			line = line[cut:]
		}
		parts = append(parts, part)
	}
	return append(parts, line)
}
