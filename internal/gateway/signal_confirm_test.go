package gateway

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

// confirmingRunner pauses every turn on a confirmation for a write to
// write_file, and finishes every resumed one.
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

// Anything that is not exactly one of the offered answers asks again
// and approves nothing: a typo narrows, it never widens.
func TestSignalUnclearReplyAsksAgain(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{"0", "6", "11", "01", "+1", "1.", "1 please", "1 4", "4\n1", "approve", "always", "y", "yes please", "١"} {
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

// With two prompts waiting, a reply answers the newest; the next reply
// answers the one before it.
func TestSignalReplyAnswersTheNewestPrompt(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	hh := newSignalConfirmHarness(t, SignalConfig{})
	hh.runner.hold = hold
	hh.f.deliver(signalText(signalTestACI, 1765200000000, "first"))
	hh.f.deliver(signalText(signalTestACI, 1765200000001, "second"))
	signalEventually(t, func() bool { return hh.runner.ran() == 1 })
	close(hold)
	signalEventually(t, func() bool { return len(hh.prompts.raised()) == 2 })
	signalEventually(t, func() bool { return strings.Count(strings.Join(hh.f.sent(), "\n"), "Reply with a number") == 2 })
	older, newer := hh.prompts.raised()[0], hh.prompts.raised()[1]

	hh.answer(t, signalTestACI, 1765200000002, "1")
	signalEventually(t, func() bool { return hh.runner.resumes() == 1 })
	if d, _ := hh.decision(t, newer); d != PromptApproved {
		t.Fatalf("newest prompt %v", d)
	}
	if d, _ := hh.decision(t, older); d != PromptPending {
		t.Fatalf("older prompt %v after answering the newest", d)
	}
	hh.answer(t, signalTestACI, 1765200000003, "no")
	signalEventually(t, func() bool { d, _ := hh.decision(t, older); return d == PromptDenied })
}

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
	// A reply quoting "4. Always allow" answers with its own text alone.
	hh.f.deliver(`{"sourceUuid":"` + signalTestACI + `","timestamp":1765200000002,"dataMessage":{"timestamp":1765200000002,` +
		`"message":"1","quote":{"id":1765200000000,"authorUuid":"` + signalTestACI + `","text":"4. Always allow"}}}`)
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

var signalAnswerLine = regexp.MustCompile(`^\s*\d+\s*[.)]`)

// The prompts a sender may answer are kept in channel state, so a reply
// after a restart still finds the question it answers.
func TestSignalAnswerSurvivesARestart(t *testing.T) {
	t.Parallel()
	hh := newSignalConfirmHarness(t, SignalConfig{})
	id := hh.ask(t, signalTestACI, 1765200000000, "save it")

	restarted := &signalConfirmHarness{
		runner: hh.runner, prompts: hh.prompts, approvals: hh.approvals,
		h: newTestSignalHandler(t, hh.h.cfg, hh.runner),
	}
	restarted.f = serveSignal(t, restarted.h)
	restarted.answer(t, signalTestACI, 1765200000001, "1")
	signalEventually(t, func() bool { return hh.runner.resumes() == 1 })
	if d, _ := restarted.decision(t, id); d != PromptApproved {
		t.Fatalf("answer after a restart left the prompt %v", d)
	}
}
