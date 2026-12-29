package soul

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func newTestAdjuster(t *testing.T) (*Adjuster, *MemoryTuneStore) {
	t.Helper()
	tmp := t.TempDir()
	path := filepath.Join(tmp, "SOUL.md")
	body := `---
name: bot
scope: default
persona_description: a test bot
emotive_style:
  emoji_usage: minimal
  excitement: 5
  formality: 5
  directness: 5
  sarcasm: 5
  humor: 5
adjustments:
  feedback_coefficient: 0.15
feedback:
  classifier: regex
---

freeform body here
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryTuneStore()
	a, err := NewAdjuster(AdjusterConfig{Soul: s, Store: store, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	return a, store
}

func TestSetNamePersistsToStore(t *testing.T) {
	t.Parallel()
	a, store := newTestAdjuster(t)
	got, err := a.SetName(context.Background(), "Lobs")
	if err != nil {
		t.Fatal(err)
	}
	if got != "Lobs" {
		t.Errorf("got %q", got)
	}
	persisted, err := store.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if persisted == nil || persisted.Name == nil || *persisted.Name != "Lobs" {
		t.Errorf("name not persisted to store: %+v", persisted)
	}
	// Soul() should reflect the override; baseline body unchanged.
	if a.Soul().Config.Name != "Lobs" {
		t.Errorf("Soul() didn't reflect SetName: %+v", a.Soul().Config)
	}
}

func TestSetNameJoiners(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"\u200c\u200d", "\u200d \u200c", "گل\u200cناز"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, store := newTestAdjuster(t)
			got, err := a.SetName(t.Context(), name)
			persisted, storeErr := store.Get(t.Context())
			if storeErr != nil {
				t.Fatal(storeErr)
			}
			if name != "گل\u200cناز" {
				if err == nil || err.Error() != "name: fragment empty after sanitisation" || got != "" {
					t.Errorf("SetName(%q) = %q, %v, want empty-name rejection", name, got, err)
				}
				if persisted != nil || a.Soul().Config.Name != "bot" {
					t.Errorf("rejected name changed stored or effective state: %+v", persisted)
				}
				return
			}
			if err != nil || got != name {
				t.Fatalf("SetName(%q) = %q, %v", name, got, err)
			}
			if persisted == nil || persisted.Name == nil || *persisted.Name != name || a.Soul().Config.Name != name {
				t.Errorf("name failed to round-trip: %+v", persisted)
			}
		})
	}
}

func TestTuneClampsToBaselineDrift(t *testing.T) {
	t.Parallel()
	a, _ := newTestAdjuster(t)
	for i := range 3 {
		_, _, err := a.Tune(context.Background(), "sarcasm", 1)
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	prev, next, err := a.Tune(context.Background(), "sarcasm", 1)
	if err == nil {
		t.Errorf("expected cap-reached error; got prev=%d next=%d", prev, next)
	}
}

func TestTuneRejectsUnknownDimension(t *testing.T) {
	t.Parallel()
	a, _ := newTestAdjuster(t)
	if _, _, err := a.Tune(context.Background(), "arrogance", 1); err == nil {
		t.Error("expected error for unknown dimension")
	}
}

func TestAddFragmentSanitisesAndPersists(t *testing.T) {
	t.Parallel()
	a, store := newTestAdjuster(t)
	cleaned, total, err := a.AddFragment(context.Background(), "  user supports `Liverpool` FC  ")
	if err != nil {
		t.Fatal(err)
	}
	if cleaned != "user supports Liverpool FC" {
		t.Errorf("cleaned = %q", cleaned)
	}
	if total != 1 {
		t.Errorf("total = %d, want 1", total)
	}
	persisted, _ := store.Get(context.Background())
	if persisted == nil || persisted.Fragments == nil || len(*persisted.Fragments) != 1 {
		t.Errorf("fragment not persisted: %+v", persisted)
	}
}

func TestAddFragmentRefusesDuplicates(t *testing.T) {
	t.Parallel()
	a, _ := newTestAdjuster(t)
	if _, _, err := a.AddFragment(context.Background(), "likes coffee"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.AddFragment(context.Background(), "likes coffee"); err == nil {
		t.Error("expected duplicate rejection")
	}
}

func TestAddFragmentRespectsCap(t *testing.T) {
	t.Parallel()
	a, _ := newTestAdjuster(t)
	for i := range MaxFragments {
		if _, _, err := a.AddFragment(context.Background(), "fragment number "+strings.Repeat("x", i+1)); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	if _, _, err := a.AddFragment(context.Background(), "one too many"); err == nil {
		t.Error("expected cap to refuse extra fragment")
	}
}

func TestAddFragmentRefusesUncleanedDuplicate(t *testing.T) {
	t.Parallel()
	a, store := newTestAdjuster(t)
	fragments := []string{"likes <tea>"}
	if err := store.Put(t.Context(), &TuneState{Fragments: &fragments}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.AddFragment(t.Context(), "likes <tea>"); err == nil || err.Error() != "fragment already present" {
		t.Fatalf("expected duplicate rejection, got %v", err)
	}
	persisted, err := store.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if persisted == nil || persisted.Fragments == nil || len(*persisted.Fragments) != 1 || (*persisted.Fragments)[0] != "likes <tea>" {
		t.Errorf("duplicate rejection changed stored fragments: %+v", persisted)
	}
}

func TestRemoveFragmentMatchesCleanedNeedle(t *testing.T) {
	t.Parallel()
	a, store := newTestAdjuster(t)
	if _, _, err := a.AddFragment(t.Context(), "likes [rugby] on Sundays"); err != nil {
		t.Fatal(err)
	}
	removed, err := a.RemoveFragment(t.Context(), "[rugby]")
	if err != nil {
		t.Fatal(err)
	}
	if removed != "likes (rugby) on Sundays" {
		t.Errorf("removed = %q", removed)
	}
	if got := a.ListFragments(); len(got) != 0 {
		t.Errorf("post-remove fragments = %v, want empty", got)
	}
	persisted, err := store.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if persisted == nil || persisted.Fragments == nil || len(*persisted.Fragments) != 0 {
		t.Errorf("removal not persisted: %+v", persisted)
	}
}

func TestRemoveFragmentSubstring(t *testing.T) {
	t.Parallel()
	a, _ := newTestAdjuster(t)
	_, _, _ = a.AddFragment(context.Background(), "user supports Liverpool FC")
	_, _, _ = a.AddFragment(context.Background(), "prefers tea")
	removed, err := a.RemoveFragment(context.Background(), "liverpool")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(removed, "Liverpool") {
		t.Errorf("removed = %q", removed)
	}
	if got := a.ListFragments(); len(got) != 1 || got[0] != "prefers tea" {
		t.Errorf("post-remove fragments wrong: %v", got)
	}
}

func TestRemoveFragmentRetainedText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		fragments []string
		needle    string
		removed   string
		want      []string
		wantErr   string
	}{
		{"literal first", []string{"likes (rugby)", "likes [rugby]"}, " [RUGBY] ", "likes [rugby]", []string{"likes (rugby)"}, ""},
		{"ambiguous cleaned", []string{"likes (rugby)", "likes [rugby]"}, "<rugby>", "", []string{"likes (rugby)", "likes [rugby]"}, "multiple fragments matched; use a more specific needle"},
		{"unique cleaned", []string{"likes (rugby)", "likes tea"}, "[rugby]", "likes (rugby)", []string{"likes tea"}, ""},
		{"ambiguous raw substring", []string{"likes (rugby)", "likes [rugby]"}, "rugby", "", []string{"likes (rugby)", "likes [rugby]"}, ErrAmbiguousFragment.Error()},
		{"raw exact before substring", []string{"likes rugby a lot", " likes rugby "}, " LIKES RUGBY ", " likes rugby ", []string{"likes rugby a lot"}, ""},
		{"cleaned exact before raw substring", []string{"likes <rugby>", "likes (rugby) a lot"}, "likes (rugby)", "likes <rugby>", []string{"likes (rugby) a lot"}, ""},
		{"identical fragments removes all", []string{"likes rugby", " LIKES RUGBY "}, "Likes Rugby", "likes rugby", []string{}, ""},
		{"literal dotless i", []string{"Note: kil", "Note: kıl"}, "Note: kıl", "Note: kıl", []string{"Note: kil"}, ""},
		{"ambiguous lossy fold", []string{"kil", "KİL"}, "KIL", "", []string{"kil", "KİL"}, ErrAmbiguousFragment.Error()},
		{"İzmir trip exact match", []string{"\u0130zmir trip", "\u0130zmir trip planning"}, "\u0130zmir trip", "\u0130zmir trip", []string{"\u0130zmir trip planning"}, ""},
		{"ambiguous cleaned exact", []string{"likes <rugby>", "likes [rugby]", "likes (rugby) a lot"}, "likes (rugby)", "", []string{"likes <rugby>", "likes [rugby]", "likes (rugby) a lot"}, ErrAmbiguousFragment.Error()},
		{"literal before empty cleaning", []string{"likes `rugby`"}, "`", "likes `rugby`", []string{}, ""},
		{"no match", []string{"likes tea"}, "rugby", "", []string{"likes tea"}, "no fragment matched"},
		{"empty list", []string{}, "rugby", "", []string{}, "no fragment matched"},
		{"empty needle", []string{"likes rugby"}, " \t ", "", []string{"likes rugby"}, "needle empty"},
		{"cleaned empty", []string{"likes rugby"}, "`", "", []string{"likes rugby"}, "needle empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, store := newTestAdjuster(t)
			if err := store.Put(t.Context(), &TuneState{Fragments: &tc.fragments}); err != nil {
				t.Fatal(err)
			}
			before, err := store.Get(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			removed, err := a.RemoveFragment(t.Context(), tc.needle)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if tc.wantErr == ErrAmbiguousFragment.Error() && !errors.Is(err, ErrAmbiguousFragment) {
				t.Errorf("error = %v, want ErrAmbiguousFragment", err)
			}
			if removed != tc.removed {
				t.Errorf("removed = %q, want %q", removed, tc.removed)
			}
			persisted, err := store.Get(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if persisted == nil || persisted.Fragments == nil || !slices.Equal(*persisted.Fragments, tc.want) {
				t.Fatalf("stored fragments = %+v, want %v", persisted, tc.want)
			}
			if tc.wantErr != "" && persisted.Revision != before.Revision {
				t.Errorf("rejected removal wrote revision %d, was %d", persisted.Revision, before.Revision)
			}
		})
	}
}

func TestRemoveFragmentRemovesAllIdenticalCopies(t *testing.T) {
	t.Parallel()
	for _, needle := range []string{"likes rugby", "Likes Rugby"} {
		t.Run(needle, func(t *testing.T) {
			t.Parallel()
			a, store := newTestAdjuster(t)
			fragments := []string{"likes rugby", " LIKES RUGBY ", "likes tea"}
			if err := store.Put(t.Context(), &TuneState{Fragments: &fragments}); err != nil {
				t.Fatal(err)
			}
			removed, err := a.RemoveFragment(t.Context(), needle)
			if err != nil {
				t.Fatal(err)
			}
			if removed != "likes rugby" {
				t.Errorf("removed = %q, want %q", removed, "likes rugby")
			}
			persisted, err := store.Get(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if persisted == nil || persisted.Fragments == nil || len(*persisted.Fragments) != 1 || (*persisted.Fragments)[0] != "likes tea" {
				t.Fatalf("stored fragments = %+v, want [likes tea]", persisted)
			}
		})
	}
}

func TestRemoveFragmentFoldsFinalSigma(t *testing.T) {
	t.Parallel()
	a, store := newTestAdjuster(t)
	fragments := []string{"ΤΟ ΣΠΙΤΙ ΜΑΣ"}
	if err := store.Put(t.Context(), &TuneState{Fragments: &fragments}); err != nil {
		t.Fatal(err)
	}
	removed, err := a.RemoveFragment(t.Context(), "το σπιτι μας")
	if err != nil {
		t.Fatalf("final-sigma needle should match: %v", err)
	}
	if removed != "ΤΟ ΣΠΙΤΙ ΜΑΣ" {
		t.Errorf("removed = %q, want %q", removed, "ΤΟ ΣΠΙΤΙ ΜΑΣ")
	}
	persisted, err := store.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if persisted == nil || persisted.Fragments == nil || len(*persisted.Fragments) != 0 {
		t.Errorf("stored fragments = %+v, want empty", persisted)
	}
}

func TestAddFragmentFoldsDottedCapitalI(t *testing.T) {
	t.Parallel()
	a, store := newTestAdjuster(t)
	fragments := []string{"İzmir trip"}
	if err := store.Put(t.Context(), &TuneState{Fragments: &fragments}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.AddFragment(t.Context(), "izmir trip"); err == nil || err.Error() != "fragment already present" {
		t.Fatalf("expected duplicate rejection, got %v", err)
	}
	persisted, err := store.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if persisted == nil || persisted.Fragments == nil || len(*persisted.Fragments) != 1 || (*persisted.Fragments)[0] != "İzmir trip" {
		t.Errorf("duplicate rejection changed stored fragments: %+v", persisted)
	}
}

func TestHistoryRollbackRestoresPriorVersion(t *testing.T) {
	t.Parallel()
	a, _ := newTestAdjuster(t)
	if _, err := a.SetName(context.Background(), "Lobs"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetName(context.Background(), "Bobs"); err != nil {
		t.Fatal(err)
	}
	// Two persists happened. Step back 1 → restore the state before
	// the most recent Put, which is the "Lobs" state.
	if _, err := a.HistoryRollback(context.Background(), 1); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if got := a.Soul().Config.Name; got != "Lobs" {
		t.Errorf("rollback didn't restore Lobs: got %q", got)
	}
}

func TestSetEmojiUsageRejectsInvalid(t *testing.T) {
	t.Parallel()
	a, _ := newTestAdjuster(t)
	if err := a.SetEmojiUsage(context.Background(), "excessive"); err == nil {
		t.Error("expected rejection for invalid emoji_usage")
	}
	if err := a.SetEmojiUsage(context.Background(), "generous"); err != nil {
		t.Errorf("valid value rejected: %v", err)
	}
}

// keep types package used so TestX cases that reference it compile
var _ = types.SoulConfig{}
