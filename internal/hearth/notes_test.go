package hearth

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
)

func TestNoteIsSavedOnlyOverTheOneItReplaces(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !getSnapshot(t, s, testOwner).ChecksNotes {
		t.Fatal("the browser is not told that notes are checked")
	}
	for _, step := range []struct {
		name, fields string
		code         int
		want         string
	}{
		{"first", `"text":"one","from":""`, http.StatusOK, "one"},
		{"over the one it replaces", `"text":"two","from":"one"`, http.StatusOK, "two"},
		{"repeated", `"text":"two","from":"one"`, http.StatusOK, "two"},
		{"over an older one", `"text":"three","from":"one"`, http.StatusConflict, "two"},
		{"without saying which", `"text":"four"`, http.StatusOK, "four"},
		{"cleared", `"text":"","from":"four"`, http.StatusOK, ""},
	} {
		if code, body := postHearth(t, s, "notes", `{"bot":"fern","team":"",`+step.fields+`}`); code != step.code {
			t.Fatalf("%s = %d: %s, want %d", step.name, code, body, step.code)
		}
		if got := s.state[testOwner].Notes["fern"]; got != step.want {
			t.Fatalf("%s left %q, want %q", step.name, got, step.want)
		}
	}
}

func TestNotesSavedAtOnceKeepOne(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var kept sync.Map
	var done sync.WaitGroup
	for _, text := range []string{"a", "b", "c", "d", "e", "f"} {
		done.Go(func() {
			if code, _ := postHearth(t, s, "notes", `{"bot":"fern","team":"","from":"","text":"`+text+`"}`); code == http.StatusOK {
				kept.Store(text, true)
			}
		})
	}
	done.Wait()
	n := 0
	kept.Range(func(text, _ any) bool {
		n++
		return s.state[testOwner].Notes["fern"] == text
	})
	if n != 1 {
		t.Fatalf("%d of the saves were called saved, want 1", n)
	}
}

func TestSavedNoteSaysItsRevision(t *testing.T) {
	saved := func(t *testing.T, s *Service, text string) uint64 {
		t.Helper()
		code, body := postHearth(t, s, "notes", `{"bot":"fern","team":"","text":"`+text+`"}`)
		var out struct {
			Revision uint64 `json:"revision,string"`
		}
		if err := json.Unmarshal([]byte(body), &out); code != http.StatusOK || err != nil {
			t.Fatalf("save = %d: %s (%v)", code, body, err)
		}
		return out.Revision
	}
	local, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	replicated, err := OpenReplicated(t.TempDir(), Options{}, &memWorkspaceStore{records: map[string]WorkspaceRecord{}})
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Service{"local": local, "replicated": replicated} {
		t.Run(name, func(t *testing.T) {
			first := saved(t, s, "one")
			if got := getSnapshot(t, s, testOwner).Revision; got != first {
				t.Fatalf("workspace is at %d after saving %d", got, first)
			}
			if again := saved(t, s, "two"); again <= first {
				t.Fatalf("the next save is %d, not after %d", again, first)
			}
		})
	}
}
