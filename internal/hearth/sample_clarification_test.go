package hearth

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSampleClarification(t *testing.T) {
	const request = `{"id":"chat-compare","bot":"bracken","message":"Compare competitor prices","allow_questions":%t}`
	for _, tc := range []struct {
		name            string
		enabled, expire bool
		want            int
	}{
		{"off", false, false, 0},
		{"answer", true, false, http.StatusOK},
		{"expire", true, true, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := chatJobService(t, SampleOptions())
			s.seed(testOwner)
			status, body := postSampleTurn(t, s, testOwner, fmt.Sprintf(request, tc.enabled))
			if status != http.StatusOK {
				t.Fatalf("start: %d %s", status, body)
			}
			current := func() *sampleTurn { return s.state[testOwner].Chat["chat-compare"] }
			q := current().Clarification
			if !tc.enabled {
				if q != nil || current().State == "waiting" {
					t.Fatal("question without opt-in")
				}
				return
			}
			if q == nil || current().Event != "needs_answer" {
				t.Fatal("missing question")
			}
			if tc.expire {
				q.ExpiresAt = time.Now().Add(-time.Second)
				s.Tick(t.Context())
				if current().State != "failed" {
					t.Fatal("expired question is still active")
				}
			}
			text := fmt.Sprintf(`{"question_id":%q,"answer_id":"choice","text":"Annual"}`, q.ID)
			for range 2 {
				w := httptest.NewRecorder()
				s.SampleConversation(w, httptest.NewRequest(http.MethodPost, "/v1/chat-turns/chat-compare/answer", strings.NewReader(text)), testOwner)
				if w.Code != tc.want {
					t.Fatalf("answer: %d %s", w.Code, w.Body.String())
				}
			}
			if tc.expire {
				if current().Clarification.Answer != nil {
					t.Fatal("recorded a late answer")
				}
			} else if current().State != "completed" || !strings.Contains(current().Data["text"], "annual prices") {
				t.Fatal("answer did not select annual prices")
			}
		})
	}
}
