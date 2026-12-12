package turn

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Question contains only model-authored display text. The gateway supplies
// the audience, identifiers and expiry independently.
type Question struct {
	Text    string   `json:"question"`
	Reason  string   `json:"reason,omitempty"`
	Options []string `json:"options,omitempty"`
}

// Clarifier is a local capability shared across the legs of one live turn.
// It is never encoded into remote requests or task continuations.
type Clarifier struct {
	Ask  func(context.Context, Question) (string, error)
	used atomic.Bool
}

func (c *Clarifier) Available() bool { return c != nil && c.Ask != nil && !c.used.Load() }

func (c *Clarifier) AskOnce(ctx context.Context, q Question) (string, error) {
	if !c.Available() || !c.used.CompareAndSwap(false, true) {
		return "", errors.New("clarification unavailable")
	}
	return c.Ask(ctx, q)
}

// Clarification is the public question and, once accepted, the answer
// retained with a conversation. Its ID and deadline come from the server.
type Clarification struct {
	Question
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
	Answer    *Answer   `json:"answer,omitempty"`
}

type Answer struct {
	QuestionID string `json:"question_id"`
	AnswerID   string `json:"answer_id"`
	Text       string `json:"text"`
}

func (a Answer) Valid() bool {
	return a.AnswerID != "" && len(a.AnswerID) <= 80 && a.QuestionID != "" && strings.TrimSpace(a.Text) != "" && utf8.RuneCountInString(a.Text) <= 2000
}
