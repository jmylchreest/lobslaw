package soul

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jmylchreest/lobslaw/pkg/promptgen"
)

// TuneSource is the provenance recorded on every TuneState this
// file writes. It lands in the replicated tune record and in the
// audit trail, so it identifies the soul_tune builtin as the actor
// rather than a background pass — keep it in step with the builtin's
// registered name in internal/compute/builtin_soul.go.
const TuneSource = "soul_tune"

// ErrAmbiguousFragment prevents an ambiguous needle from removing an arbitrary retained fragment.
var ErrAmbiguousFragment = errors.New("multiple fragments matched; use a more specific needle")

// foldCase normalises case for fragment comparison. Go's strings.ToLower alone
// leaves Greek final sigma (ς) un-folded, while strings.EqualFold does not fold
// İ (U+0130) to i. ToUpper-then-lower folds both: ς→σ, İ→i, ſ→s, K→k.
func foldCase(s string) string {
	return strings.ToLower(strings.ToUpper(s))
}

// SetName replaces the soul's name after sanitisation. Persists via
// the TuneStore (raft in prod). Returns the cleaned name on success.
func (a *Adjuster) SetName(ctx context.Context, name string) (string, error) {
	cleaned, err := SanitiseName(name)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.refreshLocked(ctx); err != nil {
		return "", err
	}
	state := a.tune.Clone()
	state.Name = &cleaned
	state.UpdatedBy = TuneSource
	if err := a.store.Put(ctx, state); err != nil {
		return "", err
	}
	a.tune = state
	return cleaned, nil
}

// AddFragment appends a sanitised fragment. Refuses duplicates and
// respects MaxFragments. Returns the cleaned fragment + the new
// total count on success.
func (a *Adjuster) AddFragment(ctx context.Context, text string) (string, int, error) {
	cleaned, err := SanitiseFragment(text)
	if err != nil {
		return "", 0, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.refreshLocked(ctx); err != nil {
		return "", 0, err
	}
	current := a.currentFragmentsLocked()
	for _, existing := range current {
		if foldCase(promptgen.CleanFragment(existing)) == foldCase(cleaned) {
			return "", 0, errors.New("fragment already present")
		}
	}
	if len(current) >= MaxFragments {
		return "", 0, fmt.Errorf("fragment cap reached (%d) — remove one first", MaxFragments)
	}
	updated := append(append([]string(nil), current...), cleaned)
	state := a.tune.Clone()
	state.Fragments = &updated
	state.UpdatedBy = TuneSource
	if err := a.store.Put(ctx, state); err != nil {
		return "", 0, err
	}
	a.tune = state
	return cleaned, len(updated), nil
}

// RemoveFragment gives literal exact matches priority over folded exact and substring matches.
// An ambiguous needle removes nothing; identical copies at the winning step are
// removed together. Substring match keeps the UX
// forgiving — "forget the liverpool thing" matches "User supports
// Liverpool FC". Returns the removed fragment.
func (a *Adjuster) RemoveFragment(ctx context.Context, needle string) (string, error) {
	rawNeedle := needle
	needle = foldCase(strings.TrimSpace(needle))
	if needle == "" {
		return "", errors.New("needle empty")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.refreshLocked(ctx); err != nil {
		return "", err
	}
	current := a.currentFragmentsLocked()
	cleanedNeedle := foldCase(promptgen.CleanFragment(needle))
	// Literal exact matches take precedence because distinct retained fragments can clean identically.
	// Match with foldCase, not EqualFold: EqualFold does not fold İ (U+0130) to i,
	// and foldCase also collapses Greek final sigma, so case- and script-variant
	// duplicates are found on both sides of every comparison.
	for step, matches := range []func(string) bool{
		func(f string) bool { return strings.TrimSpace(f) == strings.TrimSpace(rawNeedle) },
		func(f string) bool { return foldCase(strings.TrimSpace(f)) == needle },
		func(f string) bool {
			return cleanedNeedle != "" && foldCase(promptgen.CleanFragment(f)) == cleanedNeedle
		},
		func(f string) bool { return strings.Contains(foldCase(f), needle) },
		func(f string) bool {
			return cleanedNeedle != "" && strings.Contains(foldCase(promptgen.CleanFragment(f)), cleanedNeedle)
		},
	} {
		var matched []int
		for i, f := range current {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if matches(f) {
				matched = append(matched, i)
			}
		}
		if len(matched) == 0 {
			continue
		}
		// Several matches are only safe when EqualFold considers their trimmed text identical;
		// otherwise the needle is ambiguous and nothing is removed.
		if len(matched) > 1 {
			first := strings.TrimSpace(current[matched[0]])
			for _, idx := range matched {
				if !strings.EqualFold(strings.TrimSpace(current[idx]), first) {
					return "", ErrAmbiguousFragment
				}
			}
		}
		// EqualFold-identical copies are one logical fragment: drop every
		// matched copy in a single store write, not just the first.
		removed := current[matched[0]]
		if step == 0 {
			matched = matched[:0]
			for i, f := range current {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				if strings.EqualFold(strings.TrimSpace(f), strings.TrimSpace(removed)) {
					matched = append(matched, i)
				}
			}
		}
		drop := make(map[int]struct{}, len(matched))
		for _, idx := range matched {
			drop[idx] = struct{}{}
		}
		updated := make([]string, 0, len(current)-len(matched))
		for i, f := range current {
			if _, ok := drop[i]; !ok {
				updated = append(updated, f)
			}
		}
		state := a.tune.Clone()
		state.Fragments = &updated
		state.UpdatedBy = TuneSource
		if err := a.store.Put(ctx, state); err != nil {
			return "", err
		}
		a.tune = state
		return removed, nil
	}
	if cleanedNeedle == "" {
		return "", errors.New("needle empty")
	}
	return "", errors.New("no fragment matched")
}

// ListFragments returns a copy of the merged fragment list.
func (a *Adjuster) ListFragments() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	current := a.currentFragmentsLocked()
	out := make([]string, len(current))
	copy(out, current)
	return out
}

// currentFragmentsLocked returns the merged fragment list (tune
// override or baseline). Caller holds a.mu.
func (a *Adjuster) currentFragmentsLocked() []string {
	if a.tune != nil && a.tune.Fragments != nil {
		return *a.tune.Fragments
	}
	return a.baseline.Config.Fragments
}

// Tune is the agent-callable adjuster for the bounded numeric
// emotive_style dimensions. delta is the desired change (+1 / -1
// typical); the result is clamped to 0–10 AND ±MaxDriftFromBaseline
// from the loaded baseline. Bypasses cooldown — Tune is intentional
// operator-or-owner action, not natural-language feedback drift.
func (a *Adjuster) Tune(ctx context.Context, dimension string, delta int) (int, int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.refreshLocked(ctx); err != nil {
		return 0, 0, err
	}
	prev, baseline, ok := a.emotiveValueLocked(dimension)
	if !ok {
		return 0, 0, fmt.Errorf("unknown dimension %q (want excitement|formality|directness|sarcasm|humor)", dimension)
	}
	newValue := clamp(prev+delta, baseline)
	if newValue == prev {
		return prev, newValue, fmt.Errorf("already at cap (current=%d, baseline=%d ± %d)", prev, baseline, MaxDriftFromBaseline)
	}
	state := a.tune.Clone()
	if err := setEmotiveLocked(state, dimension, newValue); err != nil {
		return prev, prev, err
	}
	state.UpdatedBy = TuneSource
	if err := a.store.Put(ctx, state); err != nil {
		return prev, prev, err
	}
	a.tune = state
	return prev, newValue, nil
}

// SetEmojiUsage sets the categorical emoji_usage field.
func (a *Adjuster) SetEmojiUsage(ctx context.Context, value string) error {
	switch value {
	case "minimal", "moderate", "generous":
	default:
		return fmt.Errorf("emoji_usage=%q must be minimal|moderate|generous", value)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.refreshLocked(ctx); err != nil {
		return err
	}
	state := a.tune.Clone()
	state.EmojiUsage = &value
	state.UpdatedBy = TuneSource
	if err := a.store.Put(ctx, state); err != nil {
		return err
	}
	a.tune = state
	return nil
}

// HistoryRollback restores the soul tune to a previous version.
// steps=1 reverts the most recent change. Returns a human-readable
// label describing the restored state.
func (a *Adjuster) HistoryRollback(ctx context.Context, steps int) (string, error) {
	if steps < 1 {
		return "", errors.New("steps must be >= 1")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	restored, err := a.store.Rollback(ctx, steps)
	if err != nil {
		return "", err
	}
	a.tune = restored
	if restored != nil && !restored.UpdatedAt.IsZero() {
		return restored.UpdatedAt.UTC().Format("20060102T150405.000"), nil
	}
	return fmt.Sprintf("rolled back %d steps", steps), nil
}

// RefreshTune re-reads the current tune from the store. Wired by
// the node package as the FSM soul-tune change hook so a remote
// mutation (other node became leader) propagates to this Adjuster's
// in-memory cache without a process restart.
func (a *Adjuster) RefreshTune(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.refreshLocked(ctx)
}

// Reset removes explicit overrides; the current operator baseline takes effect.
func (a *Adjuster) Reset(ctx context.Context, field string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.refreshLocked(ctx); err != nil {
		return err
	}
	state := a.tune.Clone()
	switch field {
	case "all":
		state = &TuneState{Revision: state.Revision}
	case "name":
		state.Name = nil
	case DimExcitement:
		state.Excitement = nil
	case DimFormality:
		state.Formality = nil
	case DimDirectness:
		state.Directness = nil
	case DimSarcasm:
		state.Sarcasm = nil
	case DimHumor:
		state.Humor = nil
	case "emoji_usage":
		state.EmojiUsage = nil
	case "fragments":
		state.Fragments = nil
	default:
		return fmt.Errorf("soul reset: unknown field %q", field)
	}
	state.UpdatedBy = TuneSource
	if err := a.store.Put(ctx, state); err != nil {
		return err
	}
	a.tune = state
	return nil
}
