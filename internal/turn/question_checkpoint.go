package turn

import "time"

// SessionRef identifies one conversation to the durable store.
type SessionRef struct {
	Channel   string
	ChannelID string
	UserID    string
}

// QuestionCheckpoint holds a private turn awaiting one answer. A closed
// receipt retains the binding and deadline with a nil continuation.
type QuestionCheckpoint struct {
	ID                   string
	Text                 string
	Expires              time.Time
	Session              SessionRef
	Team, Sender, TurnID string
	Choices              []string
	Start                int
	Caps                 BudgetCaps
	Continuation         []byte
}
