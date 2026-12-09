package gateway

import (
	"errors"
	"strings"
	"testing"
)

func recordingGrants(session, always string, noun string) (grantFns, *[]string) {
	called := &[]string{}
	return grantFns{
		session: func() string { *called = append(*called, "session"); return session },
		always:  func() string { *called = append(*called, "always"); return always },
		noun:    noun,
	}, called
}

// resolvePromptVerbOK resolves with a resolve that always wins.
func resolvePromptVerbOK(verb string, grants grantFns) (promptOutcome, bool) {
	out, ok, _ := resolvePromptVerb(verb, func(PromptDecision, PromptScope) error { return nil }, grants)
	return out, ok
}

// The property this extraction exists for: a grant that could not be
// recorded must narrow to a one-shot AND must not tell the user the
// agent will stop asking. Getting only half of that right is the
// failure — the scope is what the code does, the reply is what the
// user believes.
func TestAFailedGrantNarrowsAndSaysNothingMore(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"approve-session", "approve-always"} {
		grants, _ := recordingGrants("", "", "conversation")
		out, ok := resolvePromptVerbOK(verb, grants)
		if !ok {
			t.Fatalf("%s: not recognised", verb)
		}
		if out.Scope != PromptScopeOnce {
			t.Errorf("%s: Scope = %v, want PromptScopeOnce when nothing was recorded", verb, out.Scope)
		}
		if out.Decision != PromptApproved {
			t.Errorf("%s: a failed grant must still approve THIS call", verb)
		}
		if out.Reply != "Approved." {
			t.Errorf("%s: Reply = %q — it must not promise a grant that was not recorded", verb, out.Reply)
		}
	}
}

// A recorded grant keeps its scope and says what it covers.
func TestARecordedGrantKeepsItsScope(t *testing.T) {
	t.Parallel()
	grants, _ := recordingGrants("shell:run git status", "shell:run git status", "conversation")

	sess, _ := resolvePromptVerbOK("approve-session", grants)
	if sess.Scope != PromptScopeSession {
		t.Errorf("Scope = %v, want PromptScopeSession", sess.Scope)
	}
	if !strings.Contains(sess.Reply, "git status") {
		t.Errorf("the reply should name what was granted: %q", sess.Reply)
	}

	always, _ := resolvePromptVerbOK("approve-always", grants)
	if always.Scope != PromptScopeAlways {
		t.Errorf("Scope = %v, want PromptScopeAlways", always.Scope)
	}
}

// The noun is the one part that SHOULD differ per channel — it is the
// word the user already uses for where they are. Extracting the logic
// must not have flattened it.
func TestTheChannelKeepsItsOwnNoun(t *testing.T) {
	t.Parallel()
	slack, _ := recordingGrants("x", "x", "conversation")
	tg, _ := recordingGrants("x", "x", "chat")

	s, _ := resolvePromptVerbOK("approve-session", slack)
	g, _ := resolvePromptVerbOK("approve-session", tg)

	if !strings.Contains(s.Reply, "conversation") {
		t.Errorf("slack reply lost its noun: %q", s.Reply)
	}
	if !strings.Contains(g.Reply, "chat") {
		t.Errorf("telegram reply lost its noun: %q", g.Reply)
	}
}

// A plain approve or deny must not reach a grant path at all.
func TestOnceAndDenyRecordNoGrant(t *testing.T) {
	t.Parallel()
	for verb, want := range map[string]PromptDecision{
		"approve": PromptApproved,
		"deny":    PromptDenied,
	} {
		grants, called := recordingGrants("x", "x", "conversation")
		out, ok := resolvePromptVerbOK(verb, grants)
		if !ok || out.Decision != want || out.Scope != PromptScopeOnce {
			t.Errorf("%s: got %+v ok=%v", verb, out, ok)
		}
		if len(*called) != 0 {
			t.Errorf("%s reached a grant path: %v", verb, *called)
		}
	}
}

// An unknown verb is malformed callback input. Silence, not an error.
func TestAnUnknownVerbIsRefused(t *testing.T) {
	t.Parallel()
	grants, called := recordingGrants("x", "x", "conversation")
	if _, ok := resolvePromptVerbOK("approve-everything-forever", grants); ok {
		t.Error("an unrecognised verb was accepted")
	}
	if len(*called) != 0 {
		t.Errorf("an unrecognised verb reached a grant path: %v", *called)
	}
}

// The three Resolve failures stay distinguishable: the user's next
// move differs, and collapsing them makes all three look like a bug.
func TestResolveFailureRepliesStayDistinct(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, err := range []error{ErrPromptNotFound, ErrPromptResolved, errors.New("raft down")} {
		r := resolveFailureReply(err)
		if r == "" {
			t.Fatalf("%v produced an empty reply", err)
		}
		if seen[r] {
			t.Errorf("%v shares a reply with another cause: %q", err, r)
		}
		seen[r] = true
	}
}

// A grant takes effect only once the resolve it belongs to has won: an
// answer whose resolve loses to another, or fails to be written, records
// nothing, and the caller is told why.
func TestAGrantWaitsForItsResolveToWin(t *testing.T) {
	t.Parallel()
	for _, lost := range []error{ErrPromptResolved, ErrPromptNotFound, errors.New("raft: no quorum")} {
		for _, verb := range []string{"approve", "approve-session", "approve-session-risk", "approve-always", "deny"} {
			grants, called := recordingGrants("x", "x", "conversation")
			grants.sessionRisk = func() string { *called = append(*called, "risk"); return "x" }
			_, ok, err := resolvePromptVerb(verb, func(PromptDecision, PromptScope) error { return lost }, grants)
			if !ok || !errors.Is(err, lost) {
				t.Errorf("%s with %v: ok=%v err=%v", verb, lost, ok, err)
			}
			if len(*called) != 0 {
				t.Errorf("%s recorded %v though its resolve failed with %v", verb, *called, lost)
			}
		}
	}
}

// The resolve comes first, with the scope the verb asks for, and the
// grant after it, before resolvePromptVerb returns and so before any
// resume.
func TestTheGrantFollowsItsResolve(t *testing.T) {
	t.Parallel()
	for verb, want := range map[string]PromptScope{
		"approve-session":      PromptScopeSession,
		"approve-session-risk": PromptScopeSession,
		"approve-always":       PromptScopeAlways,
	} {
		var steps []string
		grants := grantFns{
			session:     func() string { steps = append(steps, "grant"); return "x" },
			sessionRisk: func() string { steps = append(steps, "grant"); return "x" },
			always:      func() string { steps = append(steps, "grant"); return "x" },
			noun:        "conversation",
		}
		out, _, err := resolvePromptVerb(verb, func(d PromptDecision, s PromptScope) error {
			steps = append(steps, "resolve")
			if d != PromptApproved || s != want {
				t.Errorf("%s resolved %v/%v, want approved/%v", verb, d, s, want)
			}
			return nil
		}, grants)
		if err != nil || out.Scope != want || strings.Join(steps, ",") != "resolve,grant" {
			t.Errorf("%s: %v, scope %v, steps %v", verb, err, out.Scope, steps)
		}
	}
}

// An unknown verb resolves nothing.
func TestAnUnknownVerbResolvesNothing(t *testing.T) {
	t.Parallel()
	resolved := false
	grants, _ := recordingGrants("x", "x", "conversation")
	if _, ok, _ := resolvePromptVerb("approve-everything-forever", func(PromptDecision, PromptScope) error { resolved = true; return nil }, grants); ok || resolved {
		t.Errorf("ok=%v resolved=%v", ok, resolved)
	}
}
