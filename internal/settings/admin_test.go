package settings

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type memStore struct {
	mu      sync.Mutex
	rec     memory.ClusterSettings
	saves   int
	saveErr error
	racing  func()
}

func (m *memStore) Load() (memory.ClusterSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return memory.ClusterSettings{Revision: m.rec.Revision, Values: maps.Clone(m.rec.Values)}, nil
}

func (m *memStore) Save(_ context.Context, next memory.ClusterSettings) error {
	if m.racing != nil {
		m.racing()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return m.saveErr
	}
	if next.Revision != m.rec.Revision {
		return memory.ErrClaimConflict
	}
	m.rec = memory.ClusterSettings{Revision: next.Revision + 1, Values: next.Values}
	m.saves++
	return nil
}

type auditSink struct {
	mu      sync.Mutex
	entries []types.AuditEntry
	err     error
}

func (a *auditSink) append(_ context.Context, e types.AuditEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, e)
	return a.err
}

// operatorOnly allows settings:write to role:operator under a named rule and denies everything else with no rule.
func operatorOnly(_ context.Context, claims *types.Claims, action, resource string) (policy.Decision, error) {
	if action == ActionWrite && strings.HasPrefix(resource, ResourcePrefix) && slices.Contains(claims.Roles, "operator") {
		return policy.Decision{Effect: types.EffectAllow, RuleID: "default-operator-settings-write"}, nil
	}
	return policy.Decision{Effect: types.EffectDeny, Reason: "no rule matched (default-deny)"}, nil
}

type adminRig struct {
	admin *Admin
	store *memStore
	audit *auditSink
}

func newAdminRig(t *testing.T) *adminRig {
	t.Helper()
	file := &config.Config{Compute: config.ComputeConfig{Limits: config.LimitsConfig{MaxToolCallsPerTurn: 20}}}
	store := &memStore{rec: memory.ClusterSettings{Values: map[string]memory.ClusterSetting{}}}
	sink := &auditSink{}
	live := NewLive(file.Compute, store, nil)
	return &adminRig{
		store: store, audit: sink,
		admin: &Admin{File: file, Live: live, Store: store, Authorize: operatorOnly, Audit: sink.append, Now: func() time.Time { return time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC) }},
	}
}

var (
	operator = &types.Claims{UserID: "alice", Roles: []string{"operator"}}
	member   = &types.Claims{UserID: "bob"}
)

func TestOperatorSetsAndClearsALimitWithAnAuditEntryEach(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	ctx := t.Context()

	change, err := rig.admin.Set(ctx, operator, KeyMaxToolCalls, 7, 0)
	if err != nil || change.Revision != 1 || change.Before != 20 || change.After != 7 || change.Source != SourceStored {
		t.Fatalf("set = %+v, %v", change, err)
	}
	stored, _ := rig.store.Load()
	if got := stored.Values[KeyMaxToolCalls]; string(got.Value) != "7" || got.UpdatedBy != "user:alice" || !got.UpdatedAt.Equal(time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("stored = %+v", got)
	}

	change, err = rig.admin.Clear(ctx, operator, KeyMaxToolCalls, 1)
	if err != nil || change.Revision != 2 || change.Before != 7 || change.After != 20 || change.Source != SourceFile {
		t.Fatalf("clear = %+v, %v", change, err)
	}
	if stored, _ = rig.store.Load(); len(stored.Values) != 0 {
		t.Fatalf("override still stored: %+v", stored.Values)
	}

	if len(rig.audit.entries) != 4 {
		t.Fatalf("%d audit entries, want an admission and an outcome per change", len(rig.audit.entries))
	}
	admitted, set, admittedClear, clr := rig.audit.entries[0], rig.audit.entries[1], rig.audit.entries[2], rig.audit.entries[3]
	if set.Action != AuditSet || set.Target != "settings/"+KeyMaxToolCalls || set.ActorScope != "user:alice" || set.PolicyRule != "default-operator-settings-write" || set.Effect != types.EffectAllow ||
		!slices.Equal(set.Argv, []string{"key=" + KeyMaxToolCalls, "before=20", "after=7", "revision=1", "outcome=success"}) {
		t.Fatalf("set audit = %+v", set)
	}
	if !slices.Equal(admitted.Argv, []string{"key=" + KeyMaxToolCalls, "before=20", "after=7", "revision=1", "outcome=admitted"}) || admitted.Action != AuditSet {
		t.Fatalf("admission audit = %+v", admitted)
	}
	if clr.Action != AuditClear || !slices.Equal(clr.Argv, []string{"key=" + KeyMaxToolCalls, "before=7", "after=20", "revision=2", "outcome=success"}) ||
		!slices.Contains(admittedClear.Argv, "outcome=admitted") {
		t.Fatalf("clear audit = %+v, admission %+v", clr, admittedClear)
	}
}

func TestAnyoneWithoutAPolicyAllowIsRefusedAndAudited(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	if _, err := rig.admin.Set(t.Context(), member, KeyMaxToolCalls, 7, 0); !errors.Is(err, ErrForbidden) {
		t.Fatalf("set by a non-operator = %v, want ErrForbidden", err)
	}
	if _, err := rig.admin.Clear(t.Context(), member, KeyMaxToolCalls, 0); !errors.Is(err, ErrForbidden) {
		t.Fatalf("clear by a non-operator = %v, want ErrForbidden", err)
	}
	if rig.store.saves != 0 {
		t.Fatal("a refused caller wrote")
	}
	if len(rig.audit.entries) != 2 {
		t.Fatalf("%d audit entries, want one per refusal", len(rig.audit.entries))
	}
	for _, e := range rig.audit.entries {
		if e.Effect != types.EffectDeny || e.ActorScope != "user:bob" || e.PolicyRule != "" || !slices.Contains(e.Argv, "outcome=denied") {
			t.Fatalf("refusal audit = %+v", e)
		}
	}
}

func TestRequireConfirmationIsNotAnAllow(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.admin.Authorize = func(context.Context, *types.Claims, string, string) (policy.Decision, error) {
		return policy.Decision{Effect: types.EffectRequireConfirmation, RuleID: "r"}, nil
	}
	if _, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, 7, 0); !errors.Is(err, ErrForbidden) || rig.store.saves != 0 {
		t.Fatalf("err=%v saves=%d", err, rig.store.saves)
	}
}

func TestAnonymousServiceAndBotCallersAreNotSignedIn(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	for _, c := range []*types.Claims{nil, {}, {UserID: types.AnonymousUserID, Roles: []string{"operator"}}, {UserID: "service:ci", Roles: []string{"operator"}}, {UserID: "bot:helper", Roles: []string{"operator"}}} {
		if _, err := rig.admin.List(t.Context(), c); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("list(%+v) = %v", c, err)
		}
		if _, err := rig.admin.Set(t.Context(), c, KeyMaxToolCalls, 7, 0); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("set(%+v) = %v", c, err)
		}
		if _, err := rig.admin.Clear(t.Context(), c, KeyMaxToolCalls, 0); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("clear(%+v) = %v", c, err)
		}
	}
	if rig.store.saves != 0 || len(rig.audit.entries) != 0 {
		t.Fatal("an unauthenticated caller reached the store or the audit log")
	}
}

func TestOnlyTierOneKeysWithinBoundsAreChanged(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	for _, key := range []string{"cluster.data_dir", "auth.jwt_secret_ref", "no.such.key", "compute.context.compact_trigger_tokens"} {
		if _, err := rig.admin.Set(t.Context(), operator, key, 1, 0); !errors.Is(err, ErrNotTier1) {
			t.Errorf("set %s = %v, want ErrNotTier1", key, err)
		}
		if _, err := rig.admin.Clear(t.Context(), operator, key, 0); !errors.Is(err, ErrNotTier1) {
			t.Errorf("clear %s = %v, want ErrNotTier1", key, err)
		}
	}
	for _, v := range []int64{0, -1, 501} {
		if _, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, v, 0); !errors.Is(err, ErrOutOfBounds) {
			t.Errorf("set %d = %v, want ErrOutOfBounds", v, err)
		}
	}
	if _, err := rig.admin.Set(t.Context(), operator, strings.Repeat("k", maxKeyLength+1), 1, 0); !errors.Is(err, ErrNotTier1) {
		t.Errorf("a very long key = %v", err)
	}
	if rig.store.saves != 0 || len(rig.audit.entries) != 0 {
		t.Fatal("a refused change wrote or was audited as a change")
	}
}

func TestAJunkKeyIsRefusedWithoutAuditWhoeverAsks(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	for _, key := range []string{"", "compute.limits.max_tool_calls_per_turn\nforged=1", "Compute.Limits.Max_Tool_Calls_Per_Turn", "no.such.key", "cluster.data_dir", "a b", "../../etc"} {
		for _, who := range []*types.Claims{member, operator} {
			if _, err := rig.admin.Set(t.Context(), who, key, 1, 0); !errors.Is(err, ErrNotTier1) {
				t.Errorf("set %q by %s = %v, want ErrNotTier1", key, who.UserID, err)
			}
			if _, err := rig.admin.Clear(t.Context(), who, key, 0); !errors.Is(err, ErrNotTier1) {
				t.Errorf("clear %q by %s = %v, want ErrNotTier1", key, who.UserID, err)
			}
		}
	}
	if len(rig.audit.entries) != 0 {
		t.Fatalf("junk keys wrote %d audit entries", len(rig.audit.entries))
	}
}

func TestAStaleRevisionIsAConflictBeforeAndDuringTheSave(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	if _, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, 7, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, 8, 0); !errors.Is(err, memory.ErrClaimConflict) {
		t.Fatalf("stale set = %v", err)
	}
	if _, err := rig.admin.Clear(t.Context(), operator, KeyMaxToolCalls, 0); !errors.Is(err, memory.ErrClaimConflict) {
		t.Fatalf("stale clear = %v", err)
	}
	rig.store.racing = func() { rig.store.mu.Lock(); rig.store.rec.Revision++; rig.store.mu.Unlock() }
	if _, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, 9, 1); !errors.Is(err, memory.ErrClaimConflict) {
		t.Fatalf("a write that lost the race = %v", err)
	}
	var outcomes []string
	for _, e := range rig.audit.entries {
		outcomes = append(outcomes, e.Argv[len(e.Argv)-1])
	}
	if want := []string{"outcome=admitted", "outcome=success", "outcome=admitted", "outcome=failed"}; !slices.Equal(outcomes, want) {
		t.Fatalf("audit outcomes = %v, want %v: a conflict seen before the save is not audited, one lost during it is", outcomes, want)
	}
}

func TestClearingAKeyWithNoOverrideSaysSo(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	if _, err := rig.admin.Clear(t.Context(), operator, KeyMaxToolCalls, 0); !errors.Is(err, ErrNoOverride) {
		t.Fatalf("clear = %v", err)
	}
}

func TestSaveFailuresAreClassifiedAsRetryableOrDefinite(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want error
	}{
		"election":        {memory.ErrNoLeader, ErrUnavailable},
		"unreachable":     {memory.ErrForwardUnavailable, ErrUnavailable},
		"leadership lost": {memory.ErrNotLeader, ErrUnavailable},
		"conflict":        {memory.ErrClaimConflict, memory.ErrClaimConflict},
		"no key":          {memory.ErrClusterSettingsNoKey, ErrNotConfigured},
		"leader refused":  {memory.ErrForwardRejected, memory.ErrForwardRejected},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newAdminRig(t)
			rig.store.saveErr = tc.err
			_, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, 7, 0)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want != ErrUnavailable && errors.Is(err, ErrUnavailable) {
				t.Fatal("a definite refusal was reported as retryable")
			}
			if n := len(rig.audit.entries); n != 2 || !slices.Contains(rig.audit.entries[1].Argv, "outcome=failed") {
				t.Fatalf("audit = %+v, want an admission then a failure", rig.audit.entries)
			}
		})
	}
}

func TestAnAuditFailureBeforeTheSaveRefusesTheWrite(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.audit.err = errors.New("sink down")
	if _, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, 7, 0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("set = %v, want ErrUnavailable", err)
	}
	if rig.store.saves != 0 {
		t.Fatal("an unaudited change was stored")
	}
}

func TestAnAuditFailureAfterTheSaveDoesNotUndoIt(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	calls := 0
	rig.admin.Audit = func(ctx context.Context, e types.AuditEntry) error {
		calls++
		if calls == 2 {
			return errors.New("sink down")
		}
		return rig.audit.append(ctx, e)
	}
	if _, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, 7, 0); err != nil {
		t.Fatalf("set = %v", err)
	}
	if rig.store.saves != 1 {
		t.Fatal("the change was not stored")
	}
}

func TestAWriterOnAFollowerForwardsTheWholeWriteAndAuditsNothingItself(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.admin.IsLeader = func() bool { return false }
	var got struct {
		claims   *types.Claims
		key      string
		value    *int64
		revision uint64
	}
	rig.admin.Forward = func(_ context.Context, c *types.Claims, key string, v *int64, rev uint64) (Change, error) {
		got.claims, got.key, got.value, got.revision = c, key, v, rev
		return Change{Key: key, Revision: rev + 1, After: 7}, nil
	}
	change, err := rig.admin.Set(t.Context(), member, KeyMaxToolCalls, 7, 3)
	if err != nil || change.Revision != 4 || got.claims != member || got.key != KeyMaxToolCalls || got.value == nil || *got.value != 7 || got.revision != 3 {
		t.Fatalf("change = %+v, %v; forwarded %+v", change, err, got)
	}
	if _, err := rig.admin.Clear(t.Context(), member, KeyMaxToolCalls, 3); err != nil || got.value != nil {
		t.Fatalf("clear forwarded %+v, %v", got, err)
	}
	if rig.store.saves != 0 || len(rig.audit.entries) != 0 {
		t.Fatal("a follower decided, saved or audited a write the leader owns")
	}
}

func TestAFollowerRefusesJunkAndBadValuesWithoutForwarding(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.admin.IsLeader = func() bool { return false }
	forwarded := 0
	rig.admin.Forward = func(context.Context, *types.Claims, string, *int64, uint64) (Change, error) {
		forwarded++
		return Change{}, nil
	}
	if _, err := rig.admin.Set(t.Context(), operator, "x\ny", 1, 0); !errors.Is(err, ErrNotTier1) {
		t.Errorf("junk key = %v", err)
	}
	if _, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, 9999, 0); !errors.Is(err, ErrOutOfBounds) {
		t.Errorf("out of bounds = %v", err)
	}
	if forwarded != 0 {
		t.Fatalf("%d refused writes were forwarded", forwarded)
	}
}

func TestAFollowerWithNoRouteToTheLeaderIsRetryable(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.admin.IsLeader = func() bool { return false }
	if _, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, 7, 0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("set = %v, want ErrUnavailable", err)
	}
	if rig.store.saves != 0 || len(rig.audit.entries) != 0 {
		t.Fatal("a follower with no leader route committed or audited")
	}
}

func TestOnlyTheLeaderRunsAForwardedWrite(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.admin.IsLeader = func() bool { return false }
	v := int64(7)
	if _, err := rig.admin.WriteOnLeader(t.Context(), operator, KeyMaxToolCalls, &v, 0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("write on a non-leader = %v, want ErrUnavailable", err)
	}
	rig.admin.IsLeader = func() bool { return true }
	if _, err := rig.admin.WriteOnLeader(t.Context(), operator, KeyMaxToolCalls, &v, 0); err != nil {
		t.Fatalf("write on the leader = %v", err)
	}
	if _, err := rig.admin.WriteOnLeader(t.Context(), member, KeyMaxToolCalls, &v, 1); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a non-operator's forwarded write = %v, want ErrForbidden", err)
	}
}

func TestWithNoAuditSinkNothingIsServed(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.admin.Ready = func() bool { return false }
	if _, err := rig.admin.List(t.Context(), operator); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("list = %v", err)
	}
	if _, err := rig.admin.Set(t.Context(), operator, KeyMaxToolCalls, 7, 0); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("set = %v", err)
	}
	if _, err := rig.admin.Clear(t.Context(), operator, KeyMaxToolCalls, 0); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("clear = %v", err)
	}
	v := int64(7)
	if _, err := rig.admin.WriteOnLeader(t.Context(), operator, KeyMaxToolCalls, &v, 0); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("forwarded write = %v", err)
	}
}

func TestEachLiveRowSaysWhetherTheCallerMayWriteIt(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.admin.Authorize = func(_ context.Context, _ *types.Claims, _, resource string) (policy.Decision, error) {
		if resource == ResourcePrefix+KeyMaxRecall {
			return policy.Decision{Effect: types.EffectAllow, RuleID: "r"}, nil
		}
		return policy.Decision{Effect: types.EffectDeny}, nil
	}
	view, err := rig.admin.List(t.Context(), member)
	if err != nil {
		t.Fatal(err)
	}
	if !view.CanWrite {
		t.Fatal("the view should say a live key is writable")
	}
	for _, r := range view.Rows {
		if r.Tier == Tier1 && r.CanWrite != (r.Key == KeyMaxRecall) {
			t.Errorf("%s can_write = %v", r.Key, r.CanWrite)
		}
	}
}

func TestListShowsTierOneRowsWithSourceBoundsAndUnlimited(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.admin.File.Compute.Limits.MaxToolCallsPerTurn = 0
	rig.admin.Live = NewLive(rig.admin.File.Compute, rig.store, nil)
	if _, err := rig.admin.Set(t.Context(), operator, KeyMaxRecall, 4, 0); err != nil {
		t.Fatal(err)
	}
	if err := rig.admin.Live.Reload(); err != nil {
		t.Fatal(err)
	}
	view, err := rig.admin.List(t.Context(), member)
	if err != nil {
		t.Fatal(err)
	}
	if view.Revision != 1 || view.CanWrite {
		t.Fatalf("revision=%d can_write=%v", view.Revision, view.CanWrite)
	}
	rows := map[string]Row{}
	for _, r := range view.Rows {
		rows[r.Key] = r
	}
	calls := rows[KeyMaxToolCalls]
	if calls.Tier != Tier1 || calls.Value != int64(0) || calls.ZeroMeans != ZeroMeansUnlimited || calls.Source != SourceFile || *calls.Min != 1 || *calls.Max != 500 || *calls.Default != 30 || *calls.FileValue != 0 {
		t.Fatalf("tool call row = %+v", calls)
	}
	recall := rows[KeyMaxRecall]
	if recall.Value != int64(4) || recall.Source != SourceStored || recall.UpdatedBy != "user:alice" || recall.UpdatedAt == nil || *recall.FileValue != 3 {
		t.Fatalf("recall row = %+v", recall)
	}
	if operatorView, _ := rig.admin.List(t.Context(), operator); !operatorView.CanWrite {
		t.Fatal("the operator cannot see that they may write")
	}
	if _, listedTwice := rows["compute.max_recall"]; !listedTwice || len(view.Rows) != len(Leaves()) {
		t.Fatalf("%d rows for %d leaves: a key is missing or listed twice", len(view.Rows), len(Leaves()))
	}
}

func TestTierThreeRowsShowTheTOMLToCopyForPlainValues(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.admin.File.Cluster.DataDir = "/var/lib/lobslaw"
	rig.admin.File.Logging.Level = "debug"
	view, _ := rig.admin.List(t.Context(), operator)
	rows := map[string]Row{}
	for _, r := range view.Rows {
		rows[r.Key] = r
	}
	row := rows["cluster.data_dir"]
	if row.Tier != Tier3 || row.Value != "/var/lib/lobslaw" || row.TOML != "[cluster]\ndata_dir = \"/var/lib/lobslaw\"\n" || row.Source != SourceFile || !row.Set {
		t.Fatalf("row = %+v", row)
	}
	if rows["logging.level"].TOML != "[logging]\nlevel = \"debug\"\n" {
		t.Fatalf("logging.level = %+v", rows["logging.level"])
	}
	unset := rows["logging.format"]
	if unset.Set || unset.TOML != "" {
		t.Fatalf("an unset key has a TOML line: %+v", unset)
	}
	if table := rows["gateway.channels"]; table.Kind != "table" || table.Value != nil || table.TOML != "" {
		t.Fatalf("a table leaf must not be shown: %+v", table)
	}
}

func TestACallerWhoCannotWriteSeesNoTierThreeValues(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	rig.admin.File.Cluster.ListenAddr = "10.1.2.3:7443"
	rig.admin.File.Memory.Snapshot.Recipients = []string{"age1recipient"}
	rig.admin.File.Auth.JWTSecretRef = "env:JWT"
	view, err := rig.admin.List(t.Context(), member)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(view)
	for _, leak := range []string{"10.1.2.3", "age1recipient", "env:JWT"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("a non-writer saw %q", leak)
		}
	}
	var tier3, set int
	for _, r := range view.Rows {
		switch {
		case r.Tier == Tier3:
			tier3++
			if r.Value != nil || r.TOML != "" {
				t.Errorf("tier 3 row %s has a value for a non-writer: %+v", r.Key, r)
			}
			if r.Key == "cluster.listen_addr" && (!r.Set || r.Kind != "string") {
				t.Errorf("the key, kind and set flag stay visible: %+v", r)
			}
		case r.Value == nil:
			t.Errorf("live row %s lost its value", r.Key)
		default:
			set++
		}
	}
	if tier3 == 0 || set == 0 {
		t.Fatalf("tier 3 rows %d, live rows %d", tier3, set)
	}
}

const sentinel = "SENTINEL-must-never-be-returned"

// setEverySecret fills every secret-looking leaf of cfg with the sentinel and every other plain string with a visible marker.
func setEverySecret(t *testing.T, cfg *config.Config) (secrets, visible int) {
	t.Helper()
	for _, leaf := range Leaves() {
		v, ok := leaf.Value(cfg)
		if !ok || !v.CanSet() {
			continue
		}
		mark := "visible-value"
		if leaf.Secret {
			mark = sentinel
		}
		switch {
		case v.Kind() == reflect.String && v.Type() == reflect.TypeFor[string]():
			v.SetString(mark)
		case v.Kind() == reflect.Map && v.Type().Key().Kind() == reflect.String && v.Type().Elem().Kind() == reflect.String:
			m := reflect.MakeMap(v.Type())
			m.SetMapIndex(reflect.ValueOf("k").Convert(v.Type().Key()), reflect.ValueOf(mark).Convert(v.Type().Elem()))
			v.Set(m)
		case v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.String:
			v.Set(reflect.ValueOf([]string{mark}).Convert(v.Type()))
		default:
			continue
		}
		if leaf.Secret {
			secrets++
		} else {
			visible++
		}
	}
	return secrets, visible
}

func TestListNeverReturnsASecretWhateverIsSet(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	secrets, visible := setEverySecret(t, rig.admin.File)
	if secrets < 10 || visible < 10 {
		t.Fatalf("only %d secret and %d plain leaves were filled; the fixture is not exercising the walk", secrets, visible)
	}
	view, err := rig.admin.List(t.Context(), operator)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), sentinel) {
		t.Fatalf("a secret value is in the response: %s", raw)
	}
	var secretRows, shown int
	for _, r := range view.Rows {
		switch {
		case r.Secret:
			secretRows++
			if r.Value != nil || r.TOML != "" {
				t.Errorf("secret row %s carries a value: %+v", r.Key, r)
			}
		case r.Value == "visible-value":
			shown++
		}
	}
	if secretRows == 0 || shown == 0 {
		t.Fatalf("secret rows %d, visible rows %d: the listing hides everything or flags nothing", secretRows, shown)
	}
	for _, r := range view.Rows {
		if r.Secret && r.Key == "auth.jwt_secret_ref" && !r.Set {
			t.Error("a configured secret should report that it is set")
		}
	}
}
