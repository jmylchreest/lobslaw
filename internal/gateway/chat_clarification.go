package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

type answerWaiter struct {
	ctx   context.Context
	ready chan string
}

func (t *chatTurns) clarifier(owner string, req chatTurnRequest) *turn.Clarifier {
	if !req.AllowQuestions || req.Bot == "" {
		return nil
	}
	return &turn.Clarifier{Ask: func(ctx context.Context, q turn.Question) (string, error) {
		expires := time.Now().UTC().Add(DefaultPromptTTL)
		if deadline, ok := ctx.Deadline(); ok && deadline.Before(expires) {
			expires = deadline
		}
		question := &turn.Clarification{Question: q, ID: ids.New(), ExpiresAt: expires}
		wait := &answerWaiter{ctx: ctx, ready: make(chan string, 1)}
		key := chatTurnKey(owner, req.ID)
		if err := t.waitForAnswer(key, question, wait); err != nil {
			return "", err
		}
		timer := time.NewTimer(time.Until(expires))
		defer timer.Stop()
		select {
		case text := <-wait.ready:
			return text, ctx.Err()
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			// A submission may have won just before expiry while the timer fired.
			t.mu.Lock()
			defer t.mu.Unlock()
			select {
			case text := <-wait.ready:
				return text, ctx.Err()
			default:
				return "", errors.New("the question expired without an answer. No further work was done")
			}
		}
	}}
}

func (t *chatTurns) waitForAnswer(key string, q *turn.Clarification, wait *answerWaiter) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	current := t.entries[key]
	if current == nil || !activeChatTurn(current.State) || current.Clarification != nil || wait.ctx.Err() != nil {
		return errors.New("chat no longer accepts questions")
	}
	next := *current
	next.State, next.Event, next.UpdatedAt = "waiting", "needs_answer", time.Now().UTC()
	next.Clarification, next.waiter, next.Data = q, wait, nil
	if err := t.save(&next); err != nil {
		return err
	}
	*current = next
	return nil
}

func (s *Server) answerChatTurn(w http.ResponseWriter, r *http.Request, auth requestAuth, id string) {
	if r.Method != http.MethodPost {
		s.jsonErr(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	owner := auth.Claims.UserID
	current := s.chatTurns.get(owner, id)
	if current == nil || current.Bot == "" {
		s.jsonErr(w, http.StatusNotFound, "turn not found")
		return
	}
	if !s.chatTurnVisible(r.Context(), auth.Claims, current.Bot, w) {
		return
	}
	var a turn.Answer
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&a) != nil || dec.Decode(new(any)) != io.EOF || !a.Valid() || !chatRequestID.MatchString(a.AnswerID) {
		s.jsonErr(w, http.StatusBadRequest, "provide an answer of up to 2000 characters")
		return
	}
	accepted, err := s.chatTurns.answer(owner, id, a)
	if err != nil {
		s.jsonErr(w, http.StatusInternalServerError, "could not save the answer")
		return
	}
	if !accepted {
		s.jsonErr(w, http.StatusConflict, "this question is no longer waiting for an answer")
		return
	}
	respondJSON(w, http.StatusOK, map[string]bool{"accepted": true})
}

// Serialize the decision with Stop, expiry and competing tabs. Persist a
// receipt before waking the original call. No approval or new turn is issued.
func (t *chatTurns) answer(owner, id string, a turn.Answer) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	current := t.entries[chatTurnKey(owner, id)]
	if current == nil || current.Clarification == nil || current.Clarification.ID != a.QuestionID {
		return false, nil
	}
	q := *current.Clarification
	if q.Answer != nil {
		return *q.Answer == a, nil
	}
	wait := current.waiter
	if current.State != "waiting" || current.Event != "needs_answer" || wait == nil || wait.ctx.Err() != nil || !time.Now().Before(q.ExpiresAt) {
		return false, nil
	}
	next := *current
	q.Answer = &a
	next.Clarification, next.waiter = &q, nil
	next.State, next.Event, next.UpdatedAt = "running", "answered", time.Now().UTC()
	if err := t.save(&next); err != nil {
		return false, err
	}
	*current = next
	wait.ready <- a.Text
	return true, nil
}
