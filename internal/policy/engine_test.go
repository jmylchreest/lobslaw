package policy

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func newTestEngine(t *testing.T) (*Engine, *memory.Store) {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(dir, "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return NewEngine(store, nil), store
}

// seedRule writes a rule directly to the store (bypassing Raft —
// these are unit tests for the engine, not the service).
func seedRule(t *testing.T, store *memory.Store, r *lobslawv1.PolicyRule) {
	t.Helper()
	raw, err := proto.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(memory.BucketPolicyRules, r.Id, raw); err != nil {
		t.Fatal(err)
	}
}

func TestEngineDefaultDeny(t *testing.T) {
	t.Parallel()
	eng, _ := newTestEngine(t)
	dec, err := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "alice"}, "tool:exec", "bash")
	if err != nil {
		t.Fatal(err)
	}
	if dec.Effect != types.EffectDeny {
		t.Errorf("effect = %v, want deny", dec.Effect)
	}
	if dec.RuleID != "" {
		t.Errorf("RuleID = %q, want empty (no rule matched)", dec.RuleID)
	}
}

func TestEngineMatchesExact(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id:       "r-1",
		Subject:  "user:alice",
		Action:   "tool:exec",
		Resource: "bash",
		Effect:   "allow",
		Priority: 10,
	})
	dec, err := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "alice"}, "tool:exec", "bash")
	if err != nil {
		t.Fatal(err)
	}
	if dec.Effect != types.EffectAllow {
		t.Errorf("effect = %v, want allow", dec.Effect)
	}
	if dec.RuleID != "r-1" {
		t.Errorf("RuleID = %q, want r-1", dec.RuleID)
	}
}

func TestEnginePriorityOrderingWins(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	// Lower priority deny, higher priority allow. Higher should win.
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "low", Subject: "user:alice", Action: "tool:exec", Resource: "*",
		Effect: "deny", Priority: 1,
	})
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "high", Subject: "user:alice", Action: "tool:exec", Resource: "bash",
		Effect: "allow", Priority: 100,
	})
	dec, err := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "alice"}, "tool:exec", "bash")
	if err != nil {
		t.Fatal(err)
	}
	if dec.RuleID != "high" {
		t.Errorf("RuleID = %q, want high (priority ordering broken)", dec.RuleID)
	}
}

// TestEngineSoulToolsScopedAllowBeatsBuiltinDeny mirrors the EXACT
// rule pair the deploy seeds for the soul_* tools — a wildcard deny
// at priority 10 (from seedDefaultPolicyRules) and an operator-allow
// at priority 20 scoped to the owner. This is the configuration that
// led to the user's "agent keeps saying soul_tune is policy-blocked"
// loop; once the operator allow rule's subject was changed from bare
// "owner" to "scope:owner" the engine evaluates allow as the winner.
// Regression-guard so the same misconfiguration can't slip back in.
func TestEngineSoulToolsScopedAllowBeatsBuiltinDeny(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id:      "lobslaw-builtin-deny-soul_tune",
		Subject: "*", Action: "tool:exec", Resource: "soul_tune",
		Effect: "deny", Priority: 10,
	})
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id:      "owner-soul-tools",
		Subject: "scope:owner", Action: "tool:exec", Resource: "soul_*",
		Effect: "allow", Priority: 20,
	})
	dec, err := eng.Evaluate(context.Background(),
		&types.Claims{Scope: "owner"}, "tool:exec", "soul_tune")
	if err != nil {
		t.Fatal(err)
	}
	if dec.Effect != "allow" || dec.RuleID != "owner-soul-tools" {
		t.Errorf("expected owner-soul-tools allow to win; got rule=%q effect=%q",
			dec.RuleID, dec.Effect)
	}

	// Same evaluation with claims.Scope="default" must HIT THE DENY
	// — strangers in default scope don't get owner-level tools.
	dec, err = eng.Evaluate(context.Background(),
		&types.Claims{Scope: "default"}, "tool:exec", "soul_tune")
	if err != nil {
		t.Fatal(err)
	}
	if dec.Effect != "deny" {
		t.Errorf("non-owner scope must still be denied; got %q", dec.Effect)
	}
}

func TestEnginePriorityTieBreaksByID(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "b", Subject: "*", Action: "*", Resource: "*",
		Effect: "allow", Priority: 5,
	})
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "a", Subject: "*", Action: "*", Resource: "*",
		Effect: "deny", Priority: 5,
	})
	dec, err := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "x"}, "anything", "anything")
	if err != nil {
		t.Fatal(err)
	}
	// Ties broken by ID ascending — "a" beats "b" at equal priority.
	if dec.RuleID != "a" {
		t.Errorf("RuleID = %q, want a (tie-break by id)", dec.RuleID)
	}
}

func TestEngineRoleSubject(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "admins-ok", Subject: "role:admin", Action: "*", Resource: "*",
		Effect: "allow", Priority: 10,
	})
	// Alice has role; Bob doesn't.
	aliceDec, _ := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "alice", Roles: []string{"admin", "user"}},
		"any", "any")
	bobDec, _ := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "bob", Roles: []string{"user"}},
		"any", "any")
	if aliceDec.Effect != types.EffectAllow {
		t.Errorf("alice: %v, want allow", aliceDec.Effect)
	}
	if bobDec.Effect != types.EffectDeny {
		t.Errorf("bob: %v, want deny (no admin role)", bobDec.Effect)
	}
}

func TestEngineScopeFilter(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "work-only", Subject: "*", Action: "*", Resource: "*",
		Effect: "allow", Priority: 10, Scope: "work",
	})
	workDec, _ := eng.Evaluate(context.Background(),
		&types.Claims{Scope: "work"}, "a", "b")
	homeDec, _ := eng.Evaluate(context.Background(),
		&types.Claims{Scope: "home"}, "a", "b")
	if workDec.Effect != types.EffectAllow {
		t.Errorf("work scope: %v, want allow", workDec.Effect)
	}
	if homeDec.Effect != types.EffectDeny {
		t.Errorf("home scope: %v, want deny", homeDec.Effect)
	}
}

func TestEngineRequireConfirmationEffect(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "irreversible", Subject: "*", Action: "tool:exec", Resource: "rm",
		Effect: "require_confirmation", Priority: 10,
	})
	dec, err := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "alice"}, "tool:exec", "rm")
	if err != nil {
		t.Fatal(err)
	}
	if dec.Effect != types.EffectRequireConfirmation {
		t.Errorf("effect = %v, want require_confirmation", dec.Effect)
	}
}

func TestEngineUnknownConditionFailsClosed(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "r", Subject: "*", Action: "*", Resource: "*",
		Effect: "allow", Priority: 10,
		Conditions: []*lobslawv1.Condition{
			{Key: "time_of_day", Op: "between", Value: "09:00-17:00"},
		},
	})
	// No evaluator registered for "time_of_day" → rule should be
	// skipped → default-deny.
	dec, err := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "alice"}, "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	if dec.Effect != types.EffectDeny {
		t.Errorf("unknown condition should fail closed: got %v", dec.Effect)
	}
}

func TestEngineConditionEvaluatorTrue(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	eng.RegisterCondition("always", func(_ context.Context, _ types.Condition) (bool, error) {
		return true, nil
	})
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "r", Subject: "*", Action: "*", Resource: "*",
		Effect: "allow", Priority: 10,
		Conditions: []*lobslawv1.Condition{{Key: "always"}},
	})
	dec, err := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "alice"}, "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	if dec.Effect != types.EffectAllow {
		t.Errorf("effect = %v, want allow (condition held)", dec.Effect)
	}
}

func TestEngineConditionEvaluatorFalseSkipsRule(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	eng.RegisterCondition("never", func(_ context.Context, _ types.Condition) (bool, error) {
		return false, nil
	})
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "cond-allow", Subject: "*", Action: "*", Resource: "*",
		Effect: "allow", Priority: 100,
		Conditions: []*lobslawv1.Condition{{Key: "never"}},
	})
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "fallback-deny", Subject: "*", Action: "*", Resource: "*",
		Effect: "deny", Priority: 1,
	})
	dec, err := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "alice"}, "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	if dec.RuleID != "fallback-deny" {
		t.Errorf("RuleID = %q, want fallback-deny (first rule's condition false)", dec.RuleID)
	}
}

func TestEngineConditionEvaluatorErrorSkipsRule(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	eng.RegisterCondition("broken", func(_ context.Context, _ types.Condition) (bool, error) {
		return false, errors.New("transient failure")
	})
	seedRule(t, store, &lobslawv1.PolicyRule{
		Id: "r", Subject: "*", Action: "*", Resource: "*",
		Effect: "allow", Priority: 10,
		Conditions: []*lobslawv1.Condition{{Key: "broken"}},
	})
	dec, err := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "alice"}, "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	if dec.Effect != types.EffectDeny {
		t.Errorf("evaluator error should fail closed: got %v", dec.Effect)
	}
}

func TestEngineNilClaims(t *testing.T) {
	t.Parallel()
	eng, _ := newTestEngine(t)
	dec, err := eng.Evaluate(context.Background(), nil, "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	if dec.Effect != types.EffectDeny {
		t.Errorf("nil claims: %v, want deny", dec.Effect)
	}
}

func TestPatternMatches(t *testing.T) {
	t.Parallel()
	cases := []struct {
		pattern, value string
		want           bool
	}{
		{"", "anything", true},
		{"*", "anything", true},
		{"memory:read", "memory:read", true},
		{"memory:read", "memory:write", false},
		{"memory:*", "memory:read", true},
		{"memory:*", "memory:write", true},
		{"memory:*", "tool:exec", false},
		{"*:read", "memory:read", true},
		{"*:read", "tool:exec", false},
		{"*error*", "big_error_here", true},
		{"*error*", "no-match", false},
		{"exact", "not-exact", false},
	}
	for _, tc := range cases {
		t.Run(tc.pattern+"|"+tc.value, func(t *testing.T) {
			if got := patternMatches(tc.pattern, tc.value); got != tc.want {
				t.Errorf("patternMatches(%q, %q) = %v, want %v", tc.pattern, tc.value, got, tc.want)
			}
		})
	}
}

func TestPatternMatchesExported(t *testing.T) {
	t.Parallel()
	if !PatternMatches("house.*", "house.unlock_door") {
		t.Error(`PatternMatches("house.*", "house.unlock_door") = false, want true`)
	}
	if PatternMatches("house.*", "garage.open") {
		t.Error(`PatternMatches("house.*", "garage.open") = true, want false`)
	}
}

func TestSubjectMatches(t *testing.T) {
	t.Parallel()
	claims := &types.Claims{
		UserID: "alice",
		Roles:  []string{"admin", "user"},
		Scope:  "work",
	}
	cases := []struct {
		subject string
		want    bool
	}{
		{"", true},
		{"*", true},
		{"user:alice", true},
		{"user:bob", false},
		{"role:admin", true},
		{"role:user", true},
		{"role:guest", false},
		{"scope:work", true},
		{"scope:home", false},
		{"node:n-1", false}, // unknown kind — fail closed
		{"bogus", false},    // malformed — fail closed
	}
	for _, tc := range cases {
		t.Run(tc.subject, func(t *testing.T) {
			if got := subjectMatches(tc.subject, claims); got != tc.want {
				t.Errorf("subjectMatches(%q) = %v, want %v", tc.subject, got, tc.want)
			}
		})
	}
}

func TestEngineMalformedRuleDoesntBreakEvaluation(t *testing.T) {
	t.Parallel()
	eng, store := newTestEngine(t)
	// Bogus raw bytes in the bucket — should be surfaced as an error
	// from loadRules.
	if err := store.Put(memory.BucketPolicyRules, "garbage", []byte{0xff, 0xff, 0xff}); err != nil {
		t.Fatal(err)
	}
	_, err := eng.Evaluate(context.Background(),
		&types.Claims{UserID: "alice"}, "a", "b")
	if err == nil {
		t.Fatal("expected error from malformed rule bytes")
	}
}

// An interior wildcard used to match the literal asterisk, so a rule
// like "(remote=*) git *" matched a host actually named "*" and nothing
// else — a rule that reads as "git on any host" and grants nothing.
//
// The dangerous half is the shape operators reach for instead. "* git *"
// did match, as Contains(" git "), which grants every command with the
// word git anywhere in it: `rm -rf / ; git x` included. Interior
// wildcards exist so nobody has to write that.
func TestInteriorWildcardsMatchAndDoNotOverGrant(t *testing.T) {
	t.Parallel()

	cases := []struct {
		pattern, value string
		want           bool
		why            string
	}{
		{"(remote=*) git *", "(remote=web01) git pull", true, "any host, git anything"},
		{"(remote=*) git *", "(remote=db02) git status", true, "a different host"},
		{"(remote=*) git *", "(remote=web01) rm -rf /", false, "not a git command"},
		{"(remote=web01) git *", "(remote=db02) git pull", false, "host is part of the grant"},
		{"(remote=*) git *", "(remote=web01) sudo git push", false, "git must lead, not merely appear"},

		// The shapes that already worked keep working — this is a
		// superset, and an operator's existing rules must not shift.
		{"*", "anything at all", true, "match-all"},
		{"git *", "git pull", true, "prefix, as before"},
		{"*.example.com", "api.example.com", true, "suffix, as before"},
		{"*secret*", "a secret value", true, "contains, as before"},
		{"memory:read", "memory:read", true, "exact, as before"},
		{"memory:read", "memory:write", false, "exact, non-match"},

		// filepath.Match would narrow this one from "anything under
		// /etc" to "one level under /etc", tightening a shipped rule.
		{"write_file:/etc/*", "write_file:/etc/ssl/certs/ca.pem", true, "star crosses separators"},

		// Head and tail must not count the same characters twice.
		{"ab*ab", "ab", false, "overlapping anchors"},
		{"ab*ab", "abab", true, "adjacent anchors"},
	}
	for _, c := range cases {
		if got := patternMatches(c.pattern, c.value); got != c.want {
			t.Errorf("patternMatches(%q, %q) = %v, want %v — %s", c.pattern, c.value, got, c.want, c.why)
		}
	}
}
