package hearth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTeachSkillRequiresOwnedFinishedWork(t *testing.T) {
	calls := 0
	s, err := Open(t.TempDir(), Options{ProposeSkill: func(_ context.Context, owner, name, steps string) (string, error) {
		calls++
		if owner != "user:alice" || name != "workshop-review" || steps != "Review today's notes." {
			t.Fatalf("unexpected draft: %s, %s, %s", owner, name, steps)
		}
		return "skill:" + name, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit("user:alice", func(w *workspace) error {
		w.Jobs["finished"] = &Job{ID: "finished", State: "delivered", Bot: "fern", Title: "Review", Outcome: "Review notes"}
		w.Jobs["working"] = &Job{ID: "working", State: "working"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	post := func(owner, job string) int {
		w := httptest.NewRecorder()
		s.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/teach-skill/"+job, strings.NewReader(`{"name":"workshop-review","steps":"Review today's notes."}`)), owner)
		return w.Code
	}
	if post("user:bob", "finished") != 404 || post("user:alice", "working") != 404 || post("user:alice", "finished") != 200 || calls != 1 {
		t.Fatalf("skill draft escaped job and owner boundary; proposals = %d", calls)
	}
}
