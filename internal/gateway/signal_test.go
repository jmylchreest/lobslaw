package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/signalcli"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// The Signal handler is driven through signalcli's real client, over
// pipes to a fake signal-cli that answers each call and delivers
// received messages, so what reaches the fake's stdin is exactly what
// would reach signal-cli's.

const (
	signalTestAccount = "+447700900123"
	signalTestACI     = "6d3c1a2b-0f4e-4c5d-9a8b-7c6d5e4f3a2b"
	signalOtherACI    = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
)

type signalCall struct {
	Method string
	Params map[string]any
	At     time.Time
	// Stamp is the timestamp a send was answered with, as the sent
	// message's id that a quote of it carries.
	Stamp int64
}

// signalFake is a signal-cli on in-process pipes.
type signalFake struct {
	stdinR, stdoutR *io.PipeReader
	stdinW, stdoutW *io.PipeWriter

	mu    sync.Mutex
	calls []signalCall
	sends int64
	// unstamped answers sends with no timestamp.
	unstamped bool
}

func newSignalFake(t *testing.T) (*signalFake, *signalcli.Client) {
	t.Helper()
	f := &signalFake{}
	f.stdinR, f.stdinW = io.Pipe()
	f.stdoutR, f.stdoutW = io.Pipe()
	go f.serve()
	c := signalcli.NewClient(f.stdoutR, f.stdinW, signalTestAccount, discardLogger())
	t.Cleanup(func() {
		c.Abandon()
		_ = f.stdinW.Close()
		<-c.Done()
	})
	return f, c
}

func (f *signalFake) serve() {
	defer func() { _ = f.stdoutW.Close() }()
	sc := bufio.NewScanner(f.stdinR)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		f.mu.Lock()
		call := signalCall{Method: req.Method, Params: req.Params, At: time.Now()}
		if req.Method == "send" && !f.unstamped {
			f.sends++
			call.Stamp = 1765300000000 + f.sends
		}
		f.calls = append(f.calls, call)
		f.mu.Unlock()
		result := `{}`
		switch req.Method {
		case "subscribeReceive":
			result = `0`
		case "send":
			result = `{"timestamp":` + strconv.FormatInt(call.Stamp, 10) + `,"results":[{"type":"SUCCESS"}]}`
			if call.Stamp == 0 {
				result = `{"results":[{"type":"SUCCESS"}]}`
			}
		}
		f.write(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":` + result + `}`)
	}
}

func (f *signalFake) write(line string) { _, _ = io.WriteString(f.stdoutW, line+"\n") }

// deliver sends a received message, as signal-cli does once subscribed.
func (f *signalFake) deliver(env string) {
	f.write(`{"jsonrpc":"2.0","method":"receive","params":{"subscription":0,"result":{"account":"` +
		signalTestAccount + `","envelope":` + env + `}}}`)
}

func (f *signalFake) callsTo(method string) []signalCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []signalCall
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

// sent is the text of every message sent.
func (f *signalFake) sent() []string {
	var out []string
	for _, c := range f.callsTo("send") {
		out = append(out, c.Params["message"].(string))
	}
	return out
}

// sentStamp is the timestamp of the first message sent that contains text.
func (f *signalFake) sentStamp(text string) int64 {
	for _, c := range f.callsTo("send") {
		if strings.Contains(c.Params["message"].(string), text) {
			return c.Stamp
		}
	}
	return 0
}

// receipts is the timestamps of every message marked read.
func (f *signalFake) receipts() []int64 {
	var out []int64
	for _, c := range f.callsTo("sendReceipt") {
		for _, ts := range c.Params["targetTimestamp"].([]any) {
			out = append(out, int64(ts.(float64)))
		}
	}
	return out
}

func signalText(sender string, ts int64, body string) string {
	return `{"sourceUuid":"` + sender + `","sourceNumber":"+447700900999","sourceName":"Owner","sourceDevice":1,` +
		`"timestamp":` + strconv.FormatInt(ts, 10) + `,"dataMessage":{"timestamp":` + strconv.FormatInt(ts, 10) +
		`,"message":` + strconv.Quote(body) + `}}`
}

// scriptedRunner answers each turn with the next reply, recording the
// requests, and holds a turn while hold has nothing to receive.
type scriptedRunner struct {
	mu      sync.Mutex
	replies []string
	reqs    []turn.Request
	hold    chan struct{}
}

func (r *scriptedRunner) Run(ctx context.Context, req turn.Request) (*turn.Response, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	reply := "(none left)"
	if len(r.replies) > 0 {
		reply, r.replies = r.replies[0], r.replies[1:]
	}
	hold := r.hold
	r.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &turn.Response{Reply: reply}, nil
}

func (r *scriptedRunner) Resume(context.Context, turn.Request, []turn.Message) (*turn.Response, error) {
	return nil, errors.New("not used")
}

func (r *scriptedRunner) runs() []turn.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.reqs)
}

// memChannelState is a ChannelStateStore in memory, shared across
// handlers to stand for raft across a restart.
type memChannelState struct {
	mu     sync.Mutex
	values map[string][]byte
	putErr error
	// firstPutDelay slows the first write, as a raft round trip can.
	firstPutDelay time.Duration
	puts          int
}

func (s *memChannelState) Get(_ context.Context, channel, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[channel+":"+key]
	if !ok {
		return nil, types.ErrNotFound
	}
	return v, nil
}

func (s *memChannelState) Put(_ context.Context, channel, key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.puts++; s.puts == 1 {
		time.Sleep(s.firstPutDelay)
	}
	if s.putErr != nil {
		return s.putErr
	}
	if s.values == nil {
		s.values = map[string][]byte{}
	}
	s.values[channel+":"+key] = slices.Clone(value)
	return nil
}

// serveSignal runs h against a fresh fake until the test ends.
func serveSignal(t *testing.T, h *SignalHandler) *signalFake {
	t.Helper()
	f, c := newSignalFake(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.Serve(ctx, c) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	signalEventually(t, func() bool { return len(f.callsTo("subscribeReceive")) == 1 })
	return f
}

func signalEventually(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// settle waits long enough for a message that will be acted on to have
// been, before a test asserts it was not.
func settle() { time.Sleep(100 * time.Millisecond) }

func newTestSignalHandler(t *testing.T, cfg SignalConfig, runner turn.Runner) *SignalHandler {
	t.Helper()
	cfg.Logger = discardLogger()
	h, err := NewSignalHandler(cfg, runner)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSignalDirectMessageRunsATurnAndReplies(t *testing.T) {
	t.Parallel()
	runner := &scriptedRunner{replies: []string{"pong"}}
	h := newTestSignalHandler(t, SignalConfig{
		UserScopes:   map[string]string{signalTestACI: "owner"},
		ChannelState: &memChannelState{},
	}, runner)
	f := serveSignal(t, h)

	f.deliver(signalText(signalTestACI, 1765200000000, "ping"))
	signalEventually(t, func() bool { return slices.Contains(f.sent(), "pong") })

	reqs := runner.runs()
	if len(reqs) != 1 {
		t.Fatalf("%d turns, want 1", len(reqs))
	}
	req := reqs[0]
	if req.Message != "ping" || req.Channel != ChannelSignal || req.ChannelID != signalTestACI ||
		req.Claims.Scope != "owner" || req.Claims.UserID != "signal-"+signalTestACI || req.SharedConversation {
		t.Fatalf("turn request %+v", req)
	}
	send := f.callsTo("send")[0]
	if r := send.Params["recipient"].([]any); len(r) != 1 || r[0] != signalTestACI {
		t.Fatalf("reply sent to %v, want the sender's ACI", r)
	}
	if got := f.receipts(); !slices.Equal(got, []int64{1765200000000}) {
		t.Fatalf("receipts %v", got)
	}
}

// ResolveChannel fails open to a derived id, so the scope is decided
// first: a sender with an identity binding but no scope is still
// dropped, without a reply or a read receipt.
func TestSignalUnmappedSenderIsDroppedBeforeIdentity(t *testing.T) {
	t.Parallel()
	runner := &scriptedRunner{replies: []string{"should not run"}}
	h := newTestSignalHandler(t, SignalConfig{
		UserScopes: map[string]string{signalTestACI: "owner"},
		Identity:   identity.NewResolver(map[string]string{"signal-" + signalOtherACI: "alice"}),
	}, runner)
	f := serveSignal(t, h)

	f.deliver(signalText(signalOtherACI, 1765200000000, "ping"))
	settle()
	if n := len(runner.runs()); n != 0 {
		t.Fatalf("%d turns for an unmapped sender", n)
	}
	if len(f.callsTo("send")) != 0 || len(f.callsTo("sendReceipt")) != 0 || len(f.callsTo("sendTyping")) != 0 {
		t.Fatalf("an unmapped sender got a response: sends %q, receipts %v", f.sent(), f.receipts())
	}
}

// Decision D4: direct messages only.
func TestSignalGroupMessagesAreIgnored(t *testing.T) {
	t.Parallel()
	runner := &scriptedRunner{replies: []string{"should not run"}}
	h := newTestSignalHandler(t, SignalConfig{UserScopes: map[string]string{signalTestACI: "owner"}}, runner)
	f := serveSignal(t, h)

	f.deliver(`{"sourceUuid":"` + signalTestACI + `","timestamp":1765200000000,` +
		`"dataMessage":{"timestamp":1765200000000,"message":"hi all","groupInfo":{"groupId":"dGVzdGdyb3VwaWQ=","type":"DELIVER"}}}`)
	f.deliver(`{"sourceUuid":"` + signalTestACI + `","timestamp":1765200000001,"typingMessage":{"action":"STARTED"}}`)
	settle()
	if n := len(runner.runs()); n != 0 {
		t.Fatalf("%d turns", n)
	}
	if len(f.callsTo("send")) != 0 || len(f.callsTo("sendReceipt")) != 0 {
		t.Fatalf("answered a group or a non-message: sends %q, receipts %v", f.sent(), f.receipts())
	}
}

// signal-cli can deliver a message again after a restart, when it
// pushed the message but stopped before acknowledging it to Signal. The
// record is in channel state, so the new handler does not run it again.
func TestSignalRedeliveryAfterARestartRunsOnce(t *testing.T) {
	t.Parallel()
	state := &memChannelState{}
	runner := &scriptedRunner{replies: []string{"first", "second"}}
	cfg := SignalConfig{UserScopes: map[string]string{signalTestACI: "owner"}, ChannelState: state}
	msg := signalText(signalTestACI, 1765200000000, "ping")

	before := serveSignal(t, newTestSignalHandler(t, cfg, runner))
	before.deliver(msg)
	signalEventually(t, func() bool { return slices.Contains(before.sent(), "first") })

	after := serveSignal(t, newTestSignalHandler(t, cfg, runner))
	after.deliver(msg)
	after.deliver(signalText(signalTestACI, 1765200000001, "again"))
	signalEventually(t, func() bool { return len(after.sent()) == 1 })
	settle()
	if n := len(runner.runs()); n != 2 || runner.runs()[1].Message != "again" {
		t.Fatalf("turns %+v; the redelivered message ran again", runner.runs())
	}
}

// A message whose record cannot be kept is not run: a restart could run
// it a second time. The sender is told, and it is marked read.
func TestSignalUnrecordableMessageIsNotRun(t *testing.T) {
	t.Parallel()
	runner := &scriptedRunner{replies: []string{"should not run"}}
	h := newTestSignalHandler(t, SignalConfig{
		UserScopes:   map[string]string{signalTestACI: "owner"},
		ChannelState: &memChannelState{putErr: errors.New("raft unavailable")},
	}, runner)
	f := serveSignal(t, h)

	f.deliver(signalText(signalTestACI, 1765200000000, "ping"))
	signalEventually(t, func() bool { return len(f.sent()) == 1 })
	if n := len(runner.runs()); n != 0 {
		t.Fatalf("%d turns run without a record", n)
	}
	if !strings.Contains(f.sent()[0], "send it again") {
		t.Fatalf("sender told %q", f.sent()[0])
	}
}

// A message is marked read only once a turn has taken it: one still
// waiting behind the conversation's running turn has not been acted on.
func TestSignalReceiptOnlyOnceTheTurnIsAdmitted(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	runner := &scriptedRunner{replies: []string{"one", "two"}, hold: hold}
	h := newTestSignalHandler(t, SignalConfig{UserScopes: map[string]string{signalTestACI: "owner"}}, runner)
	f := serveSignal(t, h)

	f.deliver(signalText(signalTestACI, 1765200000000, "first"))
	signalEventually(t, func() bool { return len(runner.runs()) == 1 })
	f.deliver(signalText(signalTestACI, 1765200000001, "second"))
	settle()
	if got := f.receipts(); !slices.Equal(got, []int64{1765200000000}) {
		t.Fatalf("receipts %v while the second message waits behind the first turn", got)
	}
	close(hold)
	signalEventually(t, func() bool { return len(f.receipts()) == 2 && len(f.sent()) == 2 })
}

func TestSignalTypingIsShownWhileATurnRuns(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	runner := &scriptedRunner{replies: []string{"done"}, hold: hold}
	h := newTestSignalHandler(t, SignalConfig{UserScopes: map[string]string{signalTestACI: "owner"}}, runner)
	f := serveSignal(t, h)

	f.deliver(signalText(signalTestACI, 1765200000000, "ping"))
	signalEventually(t, func() bool { return len(f.callsTo("sendTyping")) > 0 })
	close(hold)
	signalEventually(t, func() bool { return slices.Contains(f.sent(), "done") })
}

// A command is answered without a turn: it takes no lease and never
// reaches the model.
func TestSignalCommandIsNotATurn(t *testing.T) {
	t.Parallel()
	runner := &scriptedRunner{replies: []string{"should not run"}}
	h := newTestSignalHandler(t, SignalConfig{UserScopes: map[string]string{signalTestACI: "owner"}}, runner)
	f := serveSignal(t, h)

	f.deliver(signalText(signalTestACI, 1765200000000, "/new"))
	signalEventually(t, func() bool { return len(f.sent()) == 1 })
	if n := len(runner.runs()); n != 0 {
		t.Fatalf("a command ran %d turns", n)
	}
}

// Decision D3: senders are keyed by ACI. A number, or anything else
// that could never match a sender, is refused at boot rather than
// locking its person out without a word.
func TestSignalUserScopesMustBeACIs(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"+447700900999", "447700900999", "owner", ""} {
		if _, err := NewSignalHandler(SignalConfig{UserScopes: map[string]string{k: "owner"}}, &scriptedRunner{}); err == nil {
			t.Errorf("user_scopes key %q accepted", k)
		}
	}
	h, err := NewSignalHandler(SignalConfig{UserScopes: map[string]string{strings.ToUpper(signalTestACI): "owner"}, Logger: discardLogger()}, &scriptedRunner{})
	if err != nil {
		t.Fatal(err)
	}
	if scope, ok := h.resolveScope(signalTestACI); !ok || scope != "owner" {
		t.Fatalf("an upper-case ACI key did not match its sender: %q %v", scope, ok)
	}
}

func TestSignalReplyIsCapped(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", signalMaxReplyBytes)
	got := capReply(long)
	if len(got) > signalMaxReplyBytes || !utf8.ValidString(got) || !strings.HasSuffix(got, signalTruncated) {
		t.Fatalf("capped to %d bytes, valid=%v", len(got), utf8.ValidString(got))
	}
	if short := "hello"; capReply(short) != short {
		t.Fatal("a short reply was changed")
	}
}

// Two keys for one ACI, in different case, are a conflict the operator
// must settle: taking whichever the map yields last would make access
// depend on iteration order.
func TestSignalUserScopesRefuseTwoKeysForOneACI(t *testing.T) {
	t.Parallel()
	scopes := map[string]string{signalTestACI: "owner", strings.ToUpper(signalTestACI): ""}
	if _, err := NewSignalHandler(SignalConfig{
		UserScopes: map[string]string{signalTestACI: "owner", " " + signalTestACI + " ": "public"},
	}, &scriptedRunner{}); err == nil {
		t.Fatal("a key differing only in whitespace was accepted beside its ACI")
	}
	for range 50 {
		_, err := NewSignalHandler(SignalConfig{UserScopes: scopes, Logger: discardLogger()}, &scriptedRunner{})
		if err == nil {
			t.Fatal("two user_scopes keys for one ACI were accepted")
		}
		if !strings.Contains(err.Error(), strconv.Quote(signalTestACI)) || !strings.Contains(err.Error(), strconv.Quote(strings.ToUpper(signalTestACI))) {
			t.Fatalf("error does not name both keys: %v", err)
		}
	}
}

// refusingThenLeaser refuses the conversation lease, as a node does
// while another still holds it, until refusals run out.
type refusingThenLeaser struct {
	mu       sync.Mutex
	refusals int
	attempts int
}

func (l *refusingThenLeaser) AcquireLease(context.Context, string, string) (LeaseHandle, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts++
	if l.refusals != 0 {
		l.refusals--
		return nil, fmt.Errorf("%w: held by node-b", ErrLeaseUnavailable)
	}
	return nopLeaseHandle{}, nil
}

type nopLeaseHandle struct{}

func (nopLeaseHandle) Heartbeat(context.Context) error { return nil }
func (nopLeaseHandle) Release(context.Context)         {}

// While another node still holds the conversation, as it does through
// an ownership handoff, the message is not dropped and not marked read:
// it waits for the conversation, then runs.
func TestSignalLeaseRefusalWaitsForTheConversation(t *testing.T) {
	t.Parallel()
	leaser := &refusingThenLeaser{refusals: 1}
	runner := &scriptedRunner{replies: []string{"pong"}}
	h := newTestSignalHandler(t, SignalConfig{
		UserScopes: map[string]string{signalTestACI: "owner"},
		Leaser:     leaser,
	}, runner)
	f := serveSignal(t, h)

	f.deliver(signalText(signalTestACI, 1765200000000, "ping"))
	signalEventually(t, func() bool { return slices.Contains(f.sent(), "pong") })
	if got := f.receipts(); !slices.Equal(got, []int64{1765200000000}) {
		t.Fatalf("receipts %v, want one, once the turn was admitted", got)
	}
	if n := len(runner.runs()); n != 1 {
		t.Fatalf("%d turns", n)
	}
}

// A conversation that never comes free leaves the message unread and
// out of the record, and the sender is asked to send it again: a
// redelivery of it is then acted on, not taken for a duplicate.
func TestSignalLeaseNeverFreeAsksForAResend(t *testing.T) {
	t.Parallel()
	leaser := &refusingThenLeaser{refusals: -1}
	runner := &scriptedRunner{replies: []string{"pong"}}
	state := &memChannelState{}
	h := newTestSignalHandler(t, SignalConfig{
		UserScopes:   map[string]string{signalTestACI: "owner"},
		Leaser:       leaser,
		ChannelState: state,
	}, runner)
	h.leaseRetry, h.leaseWait = 5*time.Millisecond, 50*time.Millisecond
	f := serveSignal(t, h)

	msg := signalText(signalTestACI, 1765200000000, "ping")
	f.deliver(msg)
	signalEventually(t, func() bool { return len(f.sent()) == 1 })
	if !strings.Contains(f.sent()[0], "send it again") {
		t.Fatalf("sender told %q", f.sent()[0])
	}
	if got := f.receipts(); len(got) != 0 {
		t.Fatalf("receipts %v for a message nothing acted on", got)
	}
	if n := len(runner.runs()); n != 0 {
		t.Fatalf("%d turns", n)
	}

	leaser.mu.Lock()
	leaser.refusals = 0
	leaser.mu.Unlock()
	f.deliver(msg)
	signalEventually(t, func() bool { return slices.Contains(f.sent(), "pong") })
}

// Signal answers every message on its own, whatever the gateway's queue
// mode: a message folded into another's turn would be marked read
// before that turn was admitted, and lost with it if the conversation's
// lease were refused.
func TestSignalRunsEachMessageEvenInDebounceMode(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	runner := &scriptedRunner{replies: []string{"one", "two"}, hold: hold}
	h := newTestSignalHandler(t, SignalConfig{
		UserScopes:    map[string]string{signalTestACI: "owner"},
		Leaser:        &refusingThenLeaser{refusals: 1},
		QueueMode:     QueueDebounce,
		QueueDebounce: 200 * time.Millisecond,
	}, runner)
	h.leaseRetry = 5 * time.Millisecond
	f := serveSignal(t, h)

	stamps := map[string]int64{"first": 1765200000000, "second": 1765200000001}
	f.deliver(signalText(signalTestACI, stamps["first"], "first"))
	f.deliver(signalText(signalTestACI, stamps["second"], "second"))
	signalEventually(t, func() bool { return len(runner.runs()) == 1 })
	settle()
	running := runner.runs()[0].Message
	if got := f.receipts(); !slices.Equal(got, []int64{stamps[running]}) {
		t.Fatalf("receipts %v while only %q's turn is running", got, running)
	}
	close(hold)
	signalEventually(t, func() bool { return len(runner.runs()) == 2 && len(f.receipts()) == 2 })
	got := []string{runner.runs()[0].Message, runner.runs()[1].Message}
	slices.Sort(got)
	if !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("turns ran %q; each message should run as its own turn", got)
	}
}

// gatedLeaser holds the first lease attempt until released, refuses it,
// and grants every later one.
type gatedLeaser struct {
	release chan struct{}
	once    sync.Once
	first   chan struct{}
}

func (l *gatedLeaser) AcquireLease(ctx context.Context, _, _ string) (LeaseHandle, error) {
	isFirst := false
	l.once.Do(func() { isFirst = true })
	if isFirst {
		close(l.first)
		select {
		case <-l.release:
		case <-ctx.Done():
		}
		return nil, fmt.Errorf("%w: held by node-b", ErrLeaseUnavailable)
	}
	return nopLeaseHandle{}, nil
}

// A message waiting for a conversation another node holds keeps its
// place: one that arrives meanwhile runs after it, not before.
func TestSignalLeaseRetryKeepsArrivalOrder(t *testing.T) {
	t.Parallel()
	leaser := &gatedLeaser{release: make(chan struct{}), first: make(chan struct{})}
	runner := &scriptedRunner{replies: []string{"one", "two"}}
	h := newTestSignalHandler(t, SignalConfig{
		UserScopes: map[string]string{signalTestACI: "owner"},
		Leaser:     leaser,
	}, runner)
	h.leaseRetry = 5 * time.Millisecond
	f := serveSignal(t, h)

	f.deliver(signalText(signalTestACI, 1765200000000, "first"))
	<-leaser.first
	f.deliver(signalText(signalTestACI, 1765200000001, "second"))
	settle()
	close(leaser.release)
	signalEventually(t, func() bool { return len(runner.runs()) == 2 })
	if a, b := runner.runs()[0].Message, runner.runs()[1].Message; a != "first" || b != "second" {
		t.Fatalf("turns ran %q then %q; the first message lost its place", a, b)
	}
	signalEventually(t, func() bool { return len(f.receipts()) == 2 })
	if got := f.receipts(); !slices.Equal(got, []int64{1765200000000, 1765200000001}) {
		t.Fatalf("receipts %v, want arrival order", got)
	}
}

// Each message's wait for a conversation another node holds counts from
// when it arrived, not from when the messages ahead of it gave up, so
// every queued message is told to resend within one wait of arriving.
func TestSignalLeaseWaitCountsFromEachMessagesArrival(t *testing.T) {
	t.Parallel()
	const wait = 200 * time.Millisecond
	runner := &scriptedRunner{}
	h := newTestSignalHandler(t, SignalConfig{
		UserScopes: map[string]string{signalTestACI: "owner"},
		Leaser:     &refusingThenLeaser{refusals: -1},
	}, runner)
	h.leaseRetry, h.leaseWait = 5*time.Millisecond, wait
	f := serveSignal(t, h)

	var arrived []time.Time
	for i := range 3 {
		arrived = append(arrived, time.Now())
		f.deliver(signalText(signalTestACI, 1765200000000+int64(i), "message "+strconv.Itoa(i)))
	}
	signalEventually(t, func() bool { return len(f.callsTo("send")) == 3 })
	for i, c := range f.callsTo("send") {
		if late := c.At.Sub(arrived[i]); late > wait+wait/2 {
			t.Errorf("message %d told to resend %s after it arrived; the wait is %s", i, late, wait)
		}
	}
	if n := len(runner.runs()); n != 0 || len(f.receipts()) != 0 {
		t.Fatalf("%d turns and receipts %v while the conversation was held elsewhere", n, f.receipts())
	}
}

// The wait for a held conversation counts from when the message came
// off signal-cli, so time spent recording it does not buy it more.
func TestSignalLeaseWaitIncludesRecordingTheMessage(t *testing.T) {
	t.Parallel()
	const (
		wait  = 200 * time.Millisecond
		write = 300 * time.Millisecond
	)
	h := newTestSignalHandler(t, SignalConfig{
		UserScopes:   map[string]string{signalTestACI: "owner"},
		Leaser:       &refusingThenLeaser{refusals: -1},
		ChannelState: &memChannelState{firstPutDelay: write},
	}, &scriptedRunner{})
	h.leaseRetry, h.leaseWait = 5*time.Millisecond, wait
	f := serveSignal(t, h)

	arrived := time.Now()
	f.deliver(signalText(signalTestACI, 1765200000000, "ping"))
	signalEventually(t, func() bool { return len(f.callsTo("send")) == 1 })
	// The budget ran out while the message was recorded, so it gets one
	// attempt at the lease and no more waiting.
	if late := f.callsTo("send")[0].At.Sub(arrived); late > write+wait/2 {
		t.Fatalf("told to resend %s after arriving; recording took %s and the wait is %s", late, write, wait)
	}
}

// A message waiting in the client's buffer while another sender's is
// recorded has been received all the same: its wait for the lease runs
// from when signal-cli delivered it, not from when Serve got to it.
func TestSignalLeaseWaitIncludesTimeInTheClientsBuffer(t *testing.T) {
	t.Parallel()
	const (
		wait  = 200 * time.Millisecond
		write = 300 * time.Millisecond
	)
	h := newTestSignalHandler(t, SignalConfig{
		UserScopes:   map[string]string{signalTestACI: "owner", signalOtherACI: "owner"},
		Leaser:       &refusingThenLeaser{refusals: -1},
		ChannelState: &memChannelState{firstPutDelay: write},
	}, &scriptedRunner{})
	h.leaseRetry, h.leaseWait = 5*time.Millisecond, wait
	f := serveSignal(t, h)

	arrived := time.Now()
	f.deliver(signalText(signalTestACI, 1765200000000, "first sender"))
	f.deliver(signalText(signalOtherACI, 1765200000001, "second sender"))
	signalEventually(t, func() bool { return len(f.callsTo("send")) == 2 })
	for _, c := range f.callsTo("send") {
		if r := c.Params["recipient"].([]any); r[0] != signalOtherACI {
			continue
		}
		// Its wait ran out while the first sender's message was recorded,
		// so it gets one attempt at the lease and no more waiting.
		if late := c.At.Sub(arrived); late > write+wait/2 {
			t.Fatalf("second sender told to resend %s after arriving; it waited %s in the buffer and the wait is %s", late, write, wait)
		}
	}
}
