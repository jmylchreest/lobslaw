// Package settings classifies every config key into a tier and keeps the live view of the tier 1 limits.
package settings

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// Tier says how a setting may be changed.
type Tier uint8

const (
	// Tier1 settings change live from the cluster store with no restart.
	Tier1 Tier = 1
	// Tier2 settings are proposed as a diff and applied with a fresh sign-in; none are listed yet.
	Tier2 Tier = 2
	// Tier3 settings are edited in config.toml and need a restart; every unlisted key is tier 3.
	Tier3 Tier = 3
)

// Kind is the value type of a tier 1 setting.
type Kind uint8

// KindInt is a whole number.
const KindInt Kind = 1

// Keys of the tier 1 settings.
const (
	KeyMaxToolCalls    = "compute.limits.max_tool_calls_per_turn"
	KeyTailTokens      = "compute.context.tail_tokens"
	KeyMaxRecall       = "compute.max_recall"
	KeyMaxRecallTokens = "compute.max_recall_tokens"
)

// ZeroMeansUnlimited marks a key whose effective zero is no limit at all.
const ZeroMeansUnlimited = "unlimited"

// Bounds for the live limits; zero is refused as it means unlimited or default, and the upper bounds are new.
const (
	minToolCalls    = 1
	maxToolCalls    = 500
	minTailTokens   = 1
	maxTailTokens   = 1_000_000
	minRecall       = 1
	maxRecall       = 50
	minRecallTokens = 1
	maxRecallTokens = 20_000
)

// ErrOutOfBounds is returned when a value is outside the range a key allows.
var ErrOutOfBounds = errors.New("settings: value out of bounds")

// ErrNotTier1 is returned when a live change names a key that is not tier 1.
var ErrNotTier1 = errors.New("settings: key is not a live setting")

// Entry is one catalogued setting.
type Entry struct {
	Key      string
	Tier     Tier
	Kind     Kind
	Min, Max int64
	Default  int64

	// ZeroMeans names what an effective value of zero stands for, when it is not a literal zero.
	ZeroMeans string

	fileValue func(*config.ComputeConfig) int64
	apply     func(*Snapshot, int64)
	read      func(*Snapshot) int64
}

// Read is the value this snapshot uses for the key.
func (e Entry) Read(s *Snapshot) int64 { return e.read(s) }

// FileValue is the value config.toml gives this key, or the built-in default when it leaves it unset.
func (e Entry) FileValue(cfg *config.ComputeConfig) int64 { return e.fileValue(cfg) }

// Validate checks v against the bounds and against what config.toml already requires of the key.
func (e Entry) Validate(v int64, cfg *config.ComputeConfig) error {
	if v < e.Min || v > e.Max {
		return fmt.Errorf("%w: %s must be between %d and %d (got %d)", ErrOutOfBounds, e.Key, e.Min, e.Max, v)
	}
	if e.Key == KeyTailTokens && cfg.Context.CompactMaxSummaryTokens != nil && v <= int64(*cfg.Context.CompactMaxSummaryTokens) {
		return fmt.Errorf("%w: %s must exceed compute.context.compact_max_summary_tokens (%d)", ErrOutOfBounds, e.Key, *cfg.Context.CompactMaxSummaryTokens)
	}
	return nil
}

var catalogue = []Entry{
	{
		Key: KeyMaxToolCalls, Tier: Tier1, Kind: KindInt, Min: minToolCalls, Max: maxToolCalls, Default: compute.DefaultMaxToolCallsPerTurn, ZeroMeans: ZeroMeansUnlimited,
		fileValue: func(c *config.ComputeConfig) int64 { return int64(compute.FromComputeConfig(*c).MaxToolCalls) },
		apply:     func(s *Snapshot, v int64) { s.caps.MaxToolCalls = int(v) },
		read:      func(s *Snapshot) int64 { return int64(s.caps.MaxToolCalls) },
	},
	{
		Key: KeyTailTokens, Tier: Tier1, Kind: KindInt, Min: minTailTokens, Max: maxTailTokens, Default: compute.DefaultTailTokens,
		fileValue: func(c *config.ComputeConfig) int64 {
			return int64(compute.ContextBudgetFromConfig(c.Context).TailTokens)
		},
		apply: func(s *Snapshot, v int64) { s.context = s.context.WithTailTokens(int(v)) },
		read:  func(s *Snapshot) int64 { return int64(s.context.TailTokens) },
	},
	{
		Key: KeyMaxRecall, Tier: Tier1, Kind: KindInt, Min: minRecall, Max: maxRecall, Default: compute.DefaultMaxRecall,
		fileValue: func(c *config.ComputeConfig) int64 { return positiveOr(c.MaxRecall, compute.DefaultMaxRecall) },
		apply:     func(s *Snapshot, v int64) { s.maxRecall = int(v) },
		read:      func(s *Snapshot) int64 { return int64(s.maxRecall) },
	},
	{
		Key: KeyMaxRecallTokens, Tier: Tier1, Kind: KindInt, Min: minRecallTokens, Max: maxRecallTokens, Default: compute.DefaultMaxRecallTokens,
		fileValue: func(c *config.ComputeConfig) int64 {
			return positiveOr(c.MaxRecallTokens, compute.DefaultMaxRecallTokens)
		},
		apply: func(s *Snapshot, v int64) { s.maxRecallTokens = int(v) },
		read:  func(s *Snapshot) int64 { return int64(s.maxRecallTokens) },
	},
}

func positiveOr(v, fallback int) int64 {
	if v > 0 {
		return int64(v)
	}
	return int64(fallback)
}

// Entries lists the catalogued settings in key order.
func Entries() []Entry { return slices.Clone(catalogue) }

// Lookup returns the catalogue entry for key.
func Lookup(key string) (Entry, bool) {
	for _, e := range catalogue {
		if e.Key == key {
			return e, true
		}
	}
	return Entry{}, false
}

// TierOf is the tier of key; a key the catalogue does not list is tier 3.
func TierOf(key string) Tier {
	if e, ok := Lookup(key); ok {
		return e.Tier
	}
	return Tier3
}

// Leaf is one settable key found by walking config.Config.
type Leaf struct {
	Key    string
	Type   reflect.Type
	Secret bool
	index  []int
}

// Value reads the leaf from cfg; ok is false when a pointer on the way to it is nil.
func (l Leaf) Value(cfg *config.Config) (v reflect.Value, ok bool) {
	v = reflect.ValueOf(cfg).Elem()
	for _, i := range l.index {
		for v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return reflect.Value{}, false
			}
			v = v.Elem()
		}
		v = v.Field(i)
	}
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return reflect.Value{}, false
		}
		v = v.Elem()
	}
	return v, true
}

// Leaves lists every leaf key of config.Config in key order; a slice or map field is one leaf.
var Leaves = sync.OnceValue(func() []Leaf {
	var out []Leaf
	walk(reflect.TypeFor[config.Config](), "", nil, nil, &out)
	slices.SortFunc(out, func(a, b Leaf) int { return strings.Compare(a.Key, b.Key) })
	return out
})

func walk(t reflect.Type, prefix string, path []reflect.Type, index []int, out *[]Leaf) {
	if slices.Contains(path, t) {
		return
	}
	path = append(path, t)
	for field := range t.Fields() {
		fieldIndex := append(slices.Clone(index), field.Index...)
		if !field.IsExported() {
			continue
		}
		name, opts, _ := strings.Cut(field.Tag.Get("koanf"), ",")
		if name == "-" {
			continue
		}
		squash := slices.Contains(strings.Split(opts, ","), "squash")
		if name == "" && !squash {
			name = strings.ToLower(field.Name)
		}
		key := prefix
		if !squash {
			key = join(prefix, name)
		}
		ft := field.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct && ft != reflect.TypeFor[time.Time]() {
			walk(ft, key, path, fieldIndex, out)
			continue
		}
		*out = append(*out, Leaf{Key: key, Type: field.Type, Secret: IsSecretKey(key), index: fieldIndex})
	}
}

func join(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

// IsSecretKey reports whether key may hold a secret, a reference to one or a URL that embeds credentials; it errs towards true.
func IsSecretKey(key string) bool {
	for seg := range strings.SplitSeq(strings.ToLower(key), ".") {
		switch {
		case strings.Contains(seg, "secret"), strings.Contains(seg, "password"), strings.Contains(seg, "passphrase"),
			strings.Contains(seg, "bearer"), strings.Contains(seg, "credential"),
			strings.HasSuffix(seg, "_ref"), strings.HasSuffix(seg, "_key"), seg == "key", seg == "ref",
			seg == "token", strings.HasSuffix(seg, "_token"),
			strings.HasSuffix(seg, "_url"), strings.HasSuffix(seg, "endpoint"), strings.HasSuffix(seg, "proxy"), seg == "target":
			return true
		}
	}
	return false
}

// RenderTOML is the config.toml text that sets key to value, with its table header.
func RenderTOML(key string, value any) (string, error) {
	if d, ok := value.(time.Duration); ok {
		value = d.String()
	}
	parts := strings.Split(key, ".")
	nested := map[string]any{parts[len(parts)-1]: value}
	for i := len(parts) - 2; i >= 0; i-- {
		nested = map[string]any{parts[i]: nested}
	}
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(nested); err != nil {
		return "", fmt.Errorf("settings: render %s: %w", key, err)
	}
	return dropEmptyHeaders(buf.String()), nil
}

// dropEmptyHeaders removes a table header whose only content is the header of one of its own subtables.
func dropEmptyHeaders(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	out := lines[:0:0]
	for i, line := range lines {
		if name, ok := tableName(line); ok && i+1 < len(lines) {
			if next, isTable := tableName(lines[i+1]); isTable && strings.HasPrefix(next, name+".") {
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n") + "\n"
}

func tableName(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "[") || !strings.HasSuffix(line, "]") {
		return "", false
	}
	return strings.Trim(line, "[]"), true
}
