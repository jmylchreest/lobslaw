package hearth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

const (
	savedSchedule = `"title":"Scan","outcome":"Compare","bot":"fern","team":"","formats":["md"],"context":"","cadence":"custom","time":"06:30","timezone":"UTC","days":[5,1]`
	savedMonitor  = `"name":"Status","bot":"fern","team":"","url":"sample://status","header":"Authorization","field":"status","match":"","key":"first-key","interval":15`
)

func savedID(t *testing.T, body string) string {
	t.Helper()
	var saved struct{ ID, Request string }
	if err := json.Unmarshal([]byte(body), &saved); err != nil || saved.ID == "" || saved.Request != "request-1" {
		t.Fatalf("saved record = %s, %v", body, err)
	}
	return saved.ID
}

func TestRepeatedSaveReturnsTheFirstRecord(t *testing.T) {
	for _, tc := range []struct{ path, body, from, to string }{
		{"schedules", savedSchedule, `06:30`, `07:30`},
		{"monitors", savedMonitor, `"interval":15`, `"interval":30`},
		{"monitors", savedMonitor, `first-key`, `other-key`},
	} {
		t.Run(tc.path+" "+tc.to, func(t *testing.T) {
			offDuty := false
			s, err := Open(t.TempDir(), Options{Sample: true, Validate: func(context.Context, string, JobInput) error {
				if offDuty {
					return errors.New("the selected hob is not available")
				}
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			body := `{` + tc.body + `,"request":"request-1"}`
			records := func() int { w := s.state[testOwner]; return len(w.Schedules) + len(w.Monitors) }
			code, first := postHearth(t, s, tc.path, body)
			if code != http.StatusOK {
				t.Fatalf("save = %d: %s", code, first)
			}
			if !getSnapshot(t, s, testOwner).SavesOnce {
				t.Fatal("the browser is not told that repeats are safe")
			}
			before := records()
			offDuty = true
			code, again := postHearth(t, s, tc.path, body)
			if code != http.StatusOK || savedID(t, again) != savedID(t, first) || strings.Contains(again, "first-key") {
				t.Fatalf("retry = %d: %s", code, again)
			}
			if code, got := postHearth(t, s, tc.path, strings.Replace(body, tc.from, tc.to, 1)); code != http.StatusConflict || strings.Contains(got, "key") {
				t.Fatalf("other settings = %d: %s, want a conflict", code, got)
			}
			if code, got := postHearth(t, s, tc.path, strings.Replace(body, "request-1", strings.Repeat("r", 97), 1)); code != http.StatusBadRequest {
				t.Fatalf("long request = %d: %s", code, got)
			}
			if n := records(); n != before {
				t.Fatalf("%d records, want %d", n, before)
			}
			offDuty = false
			for _, next := range []string{`,"request":"request-2"}`, `}`, `}`} {
				if code, got := postHearth(t, s, tc.path, `{`+tc.body+next); code != http.StatusOK {
					t.Fatalf("new save = %d: %s", code, got)
				}
			}
			if n := records(); n != before+3 {
				t.Fatalf("%d records, want %d", n, before+3)
			}
		})
	}
}

// lostAnswer keeps the record but not the answer, once.
type lostAnswer struct {
	*memWorkspaceStore
	lose bool
}

func (l *lostAnswer) Save(ctx context.Context, owner string, r WorkspaceRecord) error {
	err := l.memWorkspaceStore.Save(ctx, owner, r)
	if l.lose && err == nil {
		l.lose = false
		return fmt.Errorf("%w: timed out", ErrUnconfirmed)
	}
	return err
}

func TestSaveKeptWithoutAnAnswerIsNotRepeated(t *testing.T) {
	for path, body := range map[string]string{"schedules": savedSchedule, "monitors": savedMonitor} {
		t.Run(path, func(t *testing.T) {
			store := &lostAnswer{memWorkspaceStore: &memWorkspaceStore{records: map[string]WorkspaceRecord{}}}
			s, err := OpenReplicated(t.TempDir(), Options{Sample: true}, store)
			if err != nil {
				t.Fatal(err)
			}
			if code, got := postHearth(t, s, "preferences", `{"sound":true}`); code != http.StatusOK {
				t.Fatalf("setup = %d: %s", code, got)
			}
			records := func() int { w := s.state[testOwner]; return len(w.Schedules) + len(w.Monitors) }
			before := records()
			store.lose = true
			body := `{` + body + `,"request":"request-1"}`
			if code, got := postHearth(t, s, path, body); code != http.StatusServiceUnavailable {
				t.Fatalf("lost answer = %d: %s, want it called unavailable, not refused", code, got)
			}
			code, got := postHearth(t, s, path, body)
			if code != http.StatusOK {
				t.Fatalf("retry = %d: %s", code, got)
			}
			savedID(t, got)
			if n := records(); n != before+1 {
				t.Fatalf("%d records, want %d", n, before+1)
			}
		})
	}
}

func TestSavesAtOnceMakeOneRecord(t *testing.T) {
	for path, body := range map[string]string{"schedules": savedSchedule, "monitors": savedMonitor} {
		t.Run(path, func(t *testing.T) {
			// Every try is past the first lookup before any is saved.
			const tries = 8
			var arrived sync.WaitGroup
			arrived.Add(tries)
			s, err := Open(t.TempDir(), Options{Sample: true, Validate: func(context.Context, string, JobInput) error {
				arrived.Done()
				arrived.Wait()
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]string, tries)
			var done sync.WaitGroup
			for i := range ids {
				done.Go(func() {
					if code, got := postHearth(t, s, path, `{`+body+`,"request":"request-1"}`); code == http.StatusOK {
						ids[i] = savedID(t, got)
					}
				})
			}
			done.Wait()
			for _, id := range ids {
				if id == "" || id != ids[0] {
					t.Fatalf("records = %q, want one", ids)
				}
			}
		})
	}
}
