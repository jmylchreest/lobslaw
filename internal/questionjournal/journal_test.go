package questionjournal

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

func TestEncryptedCheckpointAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, "telegram", "token")
	if err != nil {
		t.Fatal(err)
	}
	q := &turn.QuestionCheckpoint{ID: "q", TurnID: "turn", Expires: time.Now().Add(time.Minute), Continuation: []byte("Compare prices")}
	if err := s.Save("key", q); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(s.path)
	if err != nil || bytes.Contains(raw, q.Continuation) {
		t.Fatal("invalid encrypted checkpoint")
	}
	other, err := Open(dir, "telegram", "rotated")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := other.Find("key"); err != nil || got != nil {
		t.Fatal("different bot token opened checkpoint")
	}
	s, err = Open(dir, "telegram", "token")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Find("key"); err != nil || got == nil || !bytes.Equal(got.Continuation, q.Continuation) {
		t.Fatal("checkpoint did not survive restart")
	}
	if won, err := s.Consume("key", "q"); !won || err != nil {
		t.Fatal("could not claim question")
	}
	if pending, duplicate, err := s.Status(q.Session, q.TurnID); err != nil || pending || !duplicate {
		t.Fatal("lost duplicate receipt")
	}
}

func TestChannelQuestionExpiryAndConcurrentClaims(t *testing.T) {
	dir := t.TempDir()
	open := func() *Journal {
		s, err := Open(dir, "slack", "secret")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := open(), open()
	for _, expired := range []bool{true, false} {
		expires := time.Now().Add(time.Minute)
		key := "live"
		if expired {
			expires = time.Now().Add(-time.Minute)
			key = "expired"
		}
		if err := a.Save(key, &turn.QuestionCheckpoint{ID: key, TurnID: key, Expires: expires, Continuation: []byte{1}}); err != nil {
			t.Fatal(err)
		}
		results := make(chan bool, 2)
		for _, s := range []*Journal{a, b} {
			go func() {
				won, err := s.Consume(key, key)
				if err != nil {
					t.Error(err)
				}
				results <- won
			}()
		}
		first, second := <-results, <-results
		if first && second || (first || second) == expired {
			t.Fatal("unexpected claim result")
		}
	}
}
