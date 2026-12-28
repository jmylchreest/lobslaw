package compute

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// A local-only turn never reaches a role client below TrustLocal; each role degrades instead.

// localOnly puts the turn under the local-only restriction.
func localOnly(t *testing.T) context.Context {
	t.Helper()
	return turn.WithRestrictions(t.Context(), &pb.WorkRestrictions{LocalOnly: true})
}

// localOnlyRoleJudge builds a judge at the given tier and counts provider calls.
func localOnlyRoleJudge(t *testing.T, tier types.TrustTier) (*Judge, *scriptedLLM) {
	t.Helper()
	llm := &scriptedLLM{reply: `{"complexity": 40}`}
	return &Judge{
		provider:      llm,
		model:         "m",
		providerTrust: tier,
		domains:       make(domainSet),
		timeout:       judgeTimeout,
		log:           slog.New(slog.DiscardHandler),
	}, llm
}

// Local-only never reaches a public or undeclared preflight judge; it degrades to neutral.
func TestLocalOnlySkipsPublicPreflight(t *testing.T) {
	t.Parallel()
	for _, tier := range []types.TrustTier{types.TrustPublic, types.TrustPrivate, types.TrustUnset} {
		t.Run(tier.String(), func(t *testing.T) {
			t.Parallel()
			j, llm := localOnlyRoleJudge(t, tier)
			got := j.Judge(localOnly(t), "read my local notes", "")
			if llm.calls != 0 {
				t.Errorf("judge called %d time(s) under local-only; the turn's content would leave the host", llm.calls)
			}
			if !isNeutral(got) {
				t.Errorf("got %+v; a skipped judge must degrade to the neutral judgment", got)
			}
		})
	}
}

// A local-tier judge still serves local-only; any tier still judges unrestricted turns.
func TestLocalOnlyAllowedJudgeStillRuns(t *testing.T) {
	t.Parallel()
	local, localLLM := localOnlyRoleJudge(t, types.TrustLocal)
	if got := local.Judge(localOnly(t), "a question", ""); got.Complexity != 40 {
		t.Errorf("complexity = %d; the local judge's answer was dropped", got.Complexity)
	}
	if localLLM.calls != 1 {
		t.Errorf("calls = %d; a local-tier judge must serve a local-only turn", localLLM.calls)
	}

	public, publicLLM := localOnlyRoleJudge(t, types.TrustPublic)
	public.Judge(t.Context(), "a question", "")
	if publicLLM.calls != 1 {
		t.Errorf("calls = %d; an unrestricted turn must still be judged by any tier", publicLLM.calls)
	}
}

// --- summariser ---

type countingSummariserProvider struct {
	reply string
	calls int
}

func (c *countingSummariserProvider) Chat(_ context.Context, _ ChatRequest) (*ChatResponse, error) {
	c.calls++
	return &ChatResponse{Content: c.reply}, nil
}

// A below-local summariser refuses local-only turns rather than return the prior summary.
func TestLocalOnlySkipsPublicSummariser(t *testing.T) {
	t.Parallel()
	p := &countingSummariserProvider{reply: "a fresh summary"}
	s := NewLLMSummarizer(p, "m", SummarizerConfig{ProviderTrust: types.TrustPublic})
	got, err := s.SummarizeConversation(localOnly(t), "the prior summary",
		[]Message{{Role: "user", Content: "secret local content"}})
	if !errors.Is(err, ErrSummaryWithheld) {
		t.Errorf("err = %v; want ErrSummaryWithheld", err)
	}
	if p.calls != 0 {
		t.Errorf("summariser called %d time(s) under local-only; the transcript would leave the host", p.calls)
	}
	if got != "" {
		t.Errorf("summary = %q; must be empty when withheld", got)
	}
}

// A withheld summary leaves the session untouched, so replay never drops folded messages.
func TestLocalOnlyWithheldSummaryLeavesStoreUntouched(t *testing.T) {
	t.Parallel()
	for _, prior := range []string{"the prior summary", ""} {
		t.Run("prior="+prior, func(t *testing.T) {
			t.Parallel()
			store := newFakeSummaryStore()
			store.summary = prior
			// Two messages, one kept: the aged message forces a fold, so the gate is what stops it.
			store.add(fatMessage("local secret"), fatMessage("local secret"))
			store.through = 0
			titler := &fakeTitler{}
			p := &countingSummariserProvider{}
			c := NewCompactor(store, NewLLMSummarizer(p, "m", SummarizerConfig{ProviderTrust: types.TrustPublic}),
				CompactorConfig{KeepMessages: 1, TriggerTokens: 100, Titler: titler})

			ran, err := c.MaybeCompact(localOnly(t), turn.SessionKey{Channel: "rest", ChannelID: "1"})
			if ran || err != nil {
				t.Fatalf("MaybeCompact = (%v, %v); a withheld summary is not a failure and not a fold", ran, err)
			}
			if p.calls != 0 {
				t.Errorf("summariser called %d time(s) under local-only; the transcript would leave the host", p.calls)
			}
			if titler.calls != 0 {
				t.Errorf("titler called %d time(s); there is no summary to title", titler.calls)
			}
			if store.puts != 0 {
				t.Errorf("puts = %d; the store was touched on a withheld fold", store.puts)
			}
			if store.summary != prior || store.through != 0 || store.title != "" {
				t.Errorf("store changed: summary=%q through=%d title=%q", store.summary, store.through, store.title)
			}
		})
	}
}

// A local-tier summariser still serves local-only; any tier still serves unrestricted turns.
func TestLocalOnlySummariserStillRuns(t *testing.T) {
	t.Parallel()
	// Local-tier provider must serve a local-only turn.
	p := &countingSummariserProvider{reply: "a fresh summary"}
	s := NewLLMSummarizer(p, "m", SummarizerConfig{ProviderTrust: types.TrustLocal})
	if got, err := s.SummarizeConversation(localOnly(t), "prior", []Message{{Role: "user", Content: "content"}}); err != nil || got != "a fresh summary" || p.calls != 1 {
		t.Fatalf("local-tier summariser under local-only: got %q, %v, %d calls", got, err, p.calls)
	}

	// Public-tier provider serves an unrestricted turn as normal.
	p2 := &countingSummariserProvider{reply: "a fresh summary"}
	s2 := NewLLMSummarizer(p2, "m", SummarizerConfig{ProviderTrust: types.TrustPublic})
	if got, err := s2.SummarizeConversation(t.Context(), "prior", []Message{{Role: "user", Content: "content"}}); err != nil || got != "a fresh summary" || p2.calls != 1 {
		t.Fatalf("unrestricted turn: got %q, %v, %d calls", got, err, p2.calls)
	}
}

// --- command risk ---

// Local-only never consults a below-local risk judge; the static verdict stands, never safer.
func TestLocalOnlySkipsPublicRiskJudge(t *testing.T) {
	t.Parallel()
	for _, tier := range []types.TrustTier{types.TrustPublic, types.TrustPrivate, types.TrustUnset} {
		t.Run(tier.String(), func(t *testing.T) {
			t.Parallel()
			p := &countingRiskProvider{label: commandrisk.LabelDeletes}
			j := &RiskJudge{provider: p, trust: RiskTrustResolveUnknown, providerTrust: tier, log: slog.New(slog.DiscardHandler)}
			static := commandrisk.RiskVerdict{Labels: commandrisk.L(commandrisk.LabelWrites)}
			got := AdjudicateWith(localOnly(t), static, "rm -rf ./build", j)
			if p.calls != 0 {
				t.Errorf("risk judge called %d time(s) under local-only; the command would leave the host", p.calls)
			}
			if !commandrisk.HasLabel(got.Labels, commandrisk.LabelWrites) || got.FromModel {
				t.Errorf("got %+v; the static verdict must stand, unjudged", got)
			}
		})
	}
}

// A local-tier risk judge serves local-only; any tier still judges unrestricted turns.
func TestLocalOnlyRiskJudgeStillRuns(t *testing.T) {
	t.Parallel()
	static := commandrisk.RiskVerdict{Labels: commandrisk.L(commandrisk.LabelUnreadable)}

	p := &countingRiskProvider{label: commandrisk.LabelDeletes}
	j := &RiskJudge{provider: p, trust: RiskTrustResolveUnknown, providerTrust: types.TrustLocal, log: slog.New(slog.DiscardHandler)}
	got := AdjudicateWith(localOnly(t), static, "rm -rf ./build", j)
	if p.calls != 1 {
		t.Fatalf("calls = %d; a local-tier judge must serve a local-only turn", p.calls)
	}
	if !commandrisk.HasLabel(got.Labels, commandrisk.LabelDeletes) || !got.FromModel {
		t.Errorf("got %+v; the local judge's answer should stand", got)
	}

	p2 := &countingRiskProvider{label: commandrisk.LabelDeletes}
	j2 := &RiskJudge{provider: p2, trust: RiskTrustResolveUnknown, providerTrust: types.TrustPublic, log: slog.New(slog.DiscardHandler)}
	AdjudicateWith(t.Context(), static, "rm -rf ./build", j2)
	if p2.calls != 1 {
		t.Errorf("calls = %d; an unrestricted turn must still be judged by any tier", p2.calls)
	}
}

// A nil judge is still usable: an unjudged command keeps its static verdict.
func TestNilRiskJudgeKeepsStaticVerdict(t *testing.T) {
	t.Parallel()
	var j *RiskJudge
	static := commandrisk.RiskVerdict{Labels: commandrisk.L(commandrisk.LabelWrites)}
	got := AdjudicateWith(localOnly(t), static, "rm -rf ./build", j)
	if !commandrisk.HasLabel(got.Labels, commandrisk.LabelWrites) || got.FromModel {
		t.Errorf("got %+v; a nil judge must keep the static verdict", got)
	}
}
