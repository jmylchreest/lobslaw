package settings

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const (
	// ActionWrite is the policy action for changing or clearing a live setting.
	ActionWrite = "settings:write"
	// ResourcePrefix starts the policy resource of a setting; the key follows.
	ResourcePrefix = "settings/"
	// AuditSet and AuditClear are the audit actions for a committed change.
	AuditSet   = "settings.set"
	AuditClear = "settings.clear"

	// SourceFile and SourceStored say where an effective value came from.
	SourceFile   = "file"
	SourceStored = "stored"

	// The outcome recorded in each audit entry.
	outcomeDenied   = "denied"
	outcomeAdmitted = "admitted"
	outcomeSuccess  = "success"
	outcomeFailed   = "failed"

	maxKeyLength = 256
	auditTimeout = 5 * time.Second
)

// Errors the admin surface returns; the REST layer maps each to a status.
var (
	ErrUnauthenticated = errors.New("settings: a signed-in user is required")
	ErrForbidden       = errors.New("settings: not permitted by policy")
	// ErrConflict and ErrLeaderRefused are the storage errors a write can return, named here so callers need not import storage.
	ErrConflict      = memory.ErrClaimConflict
	ErrLeaderRefused = memory.ErrForwardRejected
	ErrNoOverride    = errors.New("settings: no stored override for that key")
	ErrUnavailable   = errors.New("settings: the cluster is not ready, retry")
	ErrNotConfigured = errors.New("settings: not available on this node")
)

// Store is the cluster record the admin reads and compare-and-swaps.
type Store interface {
	Load() (memory.ClusterSettings, error)
	Save(ctx context.Context, next memory.ClusterSettings) error
}

// Authorizer is the policy check; a rule that does not allow the action leaves it refused.
type Authorizer func(ctx context.Context, claims *types.Claims, action, resource string) (policy.Decision, error)

// Auditor appends one audit entry.
type Auditor func(ctx context.Context, entry types.AuditEntry) error

// Forwarder sends a write to the Raft leader, which runs the whole of it.
type Forwarder func(ctx context.Context, claims *types.Claims, key string, value *int64, revision uint64) (Change, error)

// Admin lists settings and changes tier 1 ones; only the leader commits, so each change lands in the Raft audit chain.
type Admin struct {
	File      *config.Config
	Live      *Live
	Store     Store
	Authorize Authorizer
	Audit     Auditor
	Log       *slog.Logger
	Now       func() time.Time

	// IsLeader says whether this node commits writes itself; nil means it does.
	IsLeader func() bool
	// Forward carries a write to the leader when this node is not it.
	Forward Forwarder
	// Ready reports whether the audit trail can take entries; nil means it can.
	Ready func() bool
}

// Row is one setting as the console shows it.
type Row struct {
	Key       string     `json:"key"`
	Tier      Tier       `json:"tier"`
	Kind      string     `json:"kind"`
	Secret    bool       `json:"secret,omitempty"`
	Set       bool       `json:"set"`
	Value     any        `json:"value,omitempty"`
	CanWrite  bool       `json:"can_write,omitempty"`
	Source    string     `json:"source"`
	Min       *int64     `json:"min,omitempty"`
	Max       *int64     `json:"max,omitempty"`
	Default   *int64     `json:"default,omitempty"`
	FileValue *int64     `json:"file_value,omitempty"`
	ZeroMeans string     `json:"zero_means,omitempty"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	TOML      string     `json:"toml,omitempty"`
}

// View is the full settings listing.
type View struct {
	Revision uint64 `json:"revision"`
	CanWrite bool   `json:"can_write"`
	Rows     []Row  `json:"settings"`
}

// Change reports a committed write; Revision is the new store revision.
type Change struct {
	Key      string `json:"key"`
	Revision uint64 `json:"revision"`
	Before   int64  `json:"before"`
	After    int64  `json:"after"`
	Source   string `json:"source"`
}

// List returns every setting without secret values; only a caller who may write sees tier 3 values and TOML.
func (a *Admin) List(ctx context.Context, claims *types.Claims) (View, error) {
	if err := signedIn(claims); err != nil {
		return View{}, err
	}
	if !a.ready() {
		return View{}, ErrNotConfigured
	}
	snap := a.Live.Current()
	view := View{Revision: snap.Revision()}
	for _, e := range catalogue {
		row := a.liveRow(e, snap)
		row.CanWrite = a.mayWrite(ctx, claims, e.Key)
		view.CanWrite = view.CanWrite || row.CanWrite
		view.Rows = append(view.Rows, row)
	}
	for _, leaf := range Leaves() {
		if _, listed := Lookup(leaf.Key); !listed {
			view.Rows = append(view.Rows, a.fileRow(leaf, view.CanWrite))
		}
	}
	return view, nil
}

func (a *Admin) mayWrite(ctx context.Context, claims *types.Claims, key string) bool {
	d, err := a.Authorize(ctx, claims, ActionWrite, ResourcePrefix+key)
	return err == nil && d.Effect == types.EffectAllow
}

func (a *Admin) ready() bool { return a.Ready == nil || a.Ready() }

func (a *Admin) liveRow(e Entry, snap *Snapshot) Row {
	fileValue := e.FileValue(&a.File.Compute)
	row := Row{Key: e.Key, Tier: e.Tier, Kind: "int", Set: true, Value: e.Read(snap), Source: SourceFile, Min: &e.Min, Max: &e.Max, Default: &e.Default, FileValue: &fileValue, ZeroMeans: e.ZeroMeans}
	for key, o := range snap.Overrides() {
		if key == e.Key {
			row.Source, row.UpdatedBy = SourceStored, o.UpdatedBy
			at := o.UpdatedAt
			row.UpdatedAt = &at
		}
	}
	return row
}

func (a *Admin) fileRow(leaf Leaf, showValue bool) Row {
	row := Row{Key: leaf.Key, Tier: Tier3, Kind: kindOf(leaf.Type), Secret: leaf.Secret, Source: SourceFile}
	v, ok := leaf.Value(a.File)
	if !ok {
		return row
	}
	row.Set = !v.IsZero()
	if leaf.Secret || !showValue {
		return row
	}
	if value, plain := plainValue(v); plain {
		row.Value = value
		if row.Set {
			row.TOML, _ = RenderTOML(leaf.Key, value)
		}
	}
	return row
}

var durationType = reflect.TypeFor[time.Duration]()

func kindOf(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t == durationType:
		return "duration"
	case t.Kind() == reflect.Bool:
		return "bool"
	case t.Kind() >= reflect.Int && t.Kind() <= reflect.Uint64:
		return "int"
	case t.Kind() == reflect.Float32 || t.Kind() == reflect.Float64:
		return "float"
	case t.Kind() == reflect.String:
		return "string"
	case (t.Kind() == reflect.Slice || t.Kind() == reflect.Array) && isScalar(t.Elem()):
		return "list"
	}
	return "table"
}

func isScalar(t reflect.Type) bool {
	switch kindOf(t) {
	case "bool", "int", "float", "string", "duration":
		return true
	}
	return false
}

// plainValue is v as a JSON value when it is a scalar or a list of scalars; tables are never shown.
func plainValue(v reflect.Value) (any, bool) {
	switch kindOf(v.Type()) {
	case "duration":
		return time.Duration(v.Int()).String(), true
	case "bool", "int", "float", "string", "list":
		return v.Interface(), true
	}
	return nil, false
}

func signedIn(claims *types.Claims) error {
	if claims == nil || claims.UserID == "" || claims.UserID == types.AnonymousUserID ||
		strings.HasPrefix(claims.UserID, "service:") || strings.HasPrefix(claims.UserID, identity.KindBot+":") {
		return ErrUnauthenticated
	}
	return nil
}

func actorOf(claims *types.Claims) string {
	if strings.Contains(claims.UserID, ":") {
		return claims.UserID
	}
	return "user:" + claims.UserID
}

// Set stores value as the override for a tier 1 key, if revision is the stored one and policy allows it.
func (a *Admin) Set(ctx context.Context, claims *types.Claims, key string, value int64, revision uint64) (Change, error) {
	return a.write(ctx, claims, key, &value, revision)
}

// Clear removes the stored override for key, returning it to the file value.
func (a *Admin) Clear(ctx context.Context, claims *types.Claims, key string, revision uint64) (Change, error) {
	return a.write(ctx, claims, key, nil, revision)
}

// WriteOnLeader is the leader's half of a forwarded write; a node that is not the leader refuses it.
func (a *Admin) WriteOnLeader(ctx context.Context, claims *types.Claims, key string, value *int64, revision uint64) (Change, error) {
	entry, err := a.admit(claims, key)
	if err != nil {
		return Change{}, err
	}
	if !a.leads() {
		return Change{}, fmt.Errorf("%w: this node is not the leader", ErrUnavailable)
	}
	return a.commit(ctx, claims, entry, value, revision)
}

func (a *Admin) write(ctx context.Context, claims *types.Claims, key string, value *int64, revision uint64) (Change, error) {
	entry, err := a.admit(claims, key)
	if err != nil {
		return Change{}, err
	}
	if a.leads() {
		return a.commit(ctx, claims, entry, value, revision)
	}
	if a.Forward == nil {
		return Change{}, fmt.Errorf("%w: no route to the leader", ErrUnavailable)
	}
	if value != nil {
		if err := entry.Validate(*value, &a.File.Compute); err != nil {
			return Change{}, err
		}
	}
	return a.Forward(ctx, claims, key, value, revision)
}

func (a *Admin) leads() bool { return a.IsLeader == nil || a.IsLeader() }

// admit refuses, without auditing, a caller who is not signed in and a key that is not a live setting.
func (a *Admin) admit(claims *types.Claims, key string) (Entry, error) {
	if err := signedIn(claims); err != nil {
		return Entry{}, err
	}
	if !a.ready() {
		return Entry{}, ErrNotConfigured
	}
	return liveEntry(key)
}

func validKeyChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_'
}

func liveEntry(key string) (Entry, error) {
	if key == "" || len(key) > maxKeyLength || strings.IndexFunc(key, func(r rune) bool { return !validKeyChar(r) }) >= 0 {
		return Entry{}, fmt.Errorf("%w: not a setting key", ErrNotTier1)
	}
	entry, ok := Lookup(key)
	if !ok || entry.Tier != Tier1 {
		return Entry{}, fmt.Errorf("%w: %s is changed in config.toml", ErrNotTier1, key)
	}
	return entry, nil
}

// commit runs on the leader: policy, bounds, revision, then an audit entry before the save and the outcome after.
func (a *Admin) commit(ctx context.Context, claims *types.Claims, entry Entry, value *int64, revision uint64) (Change, error) {
	key := entry.Key
	action := AuditSet
	if value == nil {
		action = AuditClear
	}
	decision, err := a.Authorize(ctx, claims, ActionWrite, ResourcePrefix+key)
	if err != nil {
		return Change{}, fmt.Errorf("settings: policy check: %w", err)
	}
	if decision.Effect != types.EffectAllow {
		a.record(ctx, claims, action, key, decision, types.EffectDeny, nil, outcomeDenied)
		return Change{}, ErrForbidden
	}
	if value != nil {
		if err := entry.Validate(*value, &a.File.Compute); err != nil {
			return Change{}, err
		}
	}
	stored, err := a.Store.Load()
	if err != nil {
		return Change{}, fmt.Errorf("settings: read stored values: %w", err)
	}
	if stored.Revision != revision {
		return Change{}, fmt.Errorf("%w: settings changed since revision %d, now %d", memory.ErrClaimConflict, revision, stored.Revision)
	}
	applied, _ := Resolve(&a.File.Compute, stored)
	before := entry.FileValue(&a.File.Compute)
	if o, has := applied[key]; has {
		before = o.Value
	}
	next := memory.ClusterSettings{Revision: stored.Revision, Values: maps.Clone(stored.Values)}
	change := Change{Key: key, Revision: revision + 1, Before: before}
	if value == nil {
		if _, has := next.Values[key]; !has {
			return Change{}, ErrNoOverride
		}
		delete(next.Values, key)
		change.After, change.Source = entry.FileValue(&a.File.Compute), SourceFile
	} else {
		raw, _ := json.Marshal(*value)
		next.Values[key] = memory.ClusterSetting{Value: raw, UpdatedBy: actorOf(claims), UpdatedAt: a.now().UTC()}
		change.After, change.Source = *value, SourceStored
	}
	if err := a.appendAudit(ctx, claims, action, key, decision, types.EffectAllow, &change, outcomeAdmitted); err != nil {
		if a.Log != nil {
			a.Log.Error("settings: audit append failed; write refused", "action", action, "key", key, "err", err)
		}
		return Change{}, fmt.Errorf("%w: cannot audit the change", ErrUnavailable)
	}
	if err := a.Store.Save(ctx, next); err != nil {
		a.record(ctx, claims, action, key, decision, types.EffectAllow, &change, outcomeFailed)
		return Change{}, classifySave(err)
	}
	a.record(ctx, claims, action, key, decision, types.EffectAllow, &change, outcomeSuccess)
	return change, nil
}

func classifySave(err error) error {
	switch {
	case errors.Is(err, memory.ErrClaimConflict):
		return fmt.Errorf("%w: settings changed while saving", memory.ErrClaimConflict)
	case errors.Is(err, memory.ErrNoLeader), errors.Is(err, memory.ErrForwardUnavailable), errors.Is(err, memory.ErrNotLeader):
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	case errors.Is(err, memory.ErrClusterSettingsNoKey):
		return fmt.Errorf("%w: %w", ErrNotConfigured, err)
	}
	return fmt.Errorf("settings: save: %w", err)
}

func (a *Admin) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// record audits a refusal or an outcome; it never fails the request, because the write has already been decided.
func (a *Admin) record(ctx context.Context, claims *types.Claims, action, key string, d policy.Decision, effect types.Effect, c *Change, outcome string) {
	if err := a.appendAudit(ctx, claims, action, key, d, effect, c, outcome); err != nil && a.Log != nil {
		a.Log.Warn("settings: audit append failed", "action", action, "key", key, "outcome", outcome, "err", err)
	}
}

func (a *Admin) appendAudit(ctx context.Context, claims *types.Claims, action, key string, d policy.Decision, effect types.Effect, c *Change, outcome string) error {
	argv := []string{"key=" + key}
	if c != nil {
		argv = append(argv, "before="+strconv.FormatInt(c.Before, 10), "after="+strconv.FormatInt(c.After, 10), "revision="+strconv.FormatUint(c.Revision, 10))
	}
	argv = append(argv, "outcome="+outcome)
	digest := sha256.Sum256([]byte(strings.Join(argv, "\x00")))
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	return a.Audit(auditCtx, types.AuditEntry{
		ActorScope: actorOf(claims), Action: action, Target: ResourcePrefix + key, Argv: argv,
		PolicyRule: d.RuleID, Effect: effect, ResultHash: fmt.Sprintf("%x", digest),
	})
}
