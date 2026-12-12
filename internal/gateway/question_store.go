package gateway

import (
	"errors"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// QuestionJournal is supplied by node wiring. Consume atomically closes a
// live checkpoint and returns true to exactly one caller.
type QuestionJournal interface {
	Save(key string, q *turn.QuestionCheckpoint) error
	Find(key string) (*turn.QuestionCheckpoint, error)
	Consume(key, id string) (bool, error)
	Status(ref SessionRef, turnID string) (pending, duplicate bool, err error)
	CancelSession(ref SessionRef) error
}

type channelQuestion turn.QuestionCheckpoint

type questionStore struct {
	QuestionJournal
	runner turn.QuestionRunner
}

func openQuestions(journal QuestionJournal, runner turn.Runner) (*questionStore, error) {
	if journal == nil {
		return nil, nil
	}
	qr, ok := runner.(turn.QuestionRunner)
	if !ok {
		return nil, errors.New("channel questions require local compute")
	}
	return &questionStore{QuestionJournal: journal, runner: qr}, nil
}

func (s *questionStore) save(key string, q *channelQuestion) error {
	return s.Save(key, (*turn.QuestionCheckpoint)(q))
}

func (s *questionStore) find(key string) (*channelQuestion, error) {
	if s == nil {
		return nil, nil
	}
	q, err := s.Find(key)
	return (*channelQuestion)(q), err
}

func (q *channelQuestion) restore(caps turn.BudgetCaps) (*Continuation, error) {
	var wire pb.Continuation
	if err := proto.Unmarshal(q.Continuation, &wire); err != nil {
		return nil, err
	}
	c, err := turn.DecodeContinuation(&wire, caps)
	if err != nil {
		return nil, err
	}
	if c.Request.SharedConversation || c.Request.Claims == nil || q.Start < 0 || q.Start >= len(c.Messages) {
		return nil, errors.New("invalid question checkpoint")
	}
	c.Request.Channel, c.Request.ChannelID, c.Request.TurnID = q.Session.Channel, q.Session.ChannelID, q.TurnID
	return c, nil
}

func (s *questionStore) blocked(ref SessionRef, turnID string) string {
	if s == nil {
		return ""
	}
	pending, duplicate, err := s.Status(ref, turnID)
	switch {
	case err != nil:
		return questionUnavailable
	case pending:
		return questionPending
	case duplicate:
		return questionClosed
	default:
		return ""
	}
}
