package hearth

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// jobReplyLimit is how many replies a job keeps; the oldest is dropped.
	jobReplyLimit = 50
	// jobContextOutcomeBytes bounds the job's request in a reply's context.
	jobContextOutcomeBytes = 4000
	// jobContextReportBytes bounds the latest report excerpt in a reply's context.
	jobContextReportBytes = 8 << 10
	// jobContextStepRunes bounds the latest progress step in a reply's context.
	jobContextStepRunes = ProgressStepMaxRunes
	// chatTitleBytes bounds a job or report title given to a hob conversation.
	chatTitleBytes = 480
)

// JobReply records one message a person sent to a job's hob about the job.
type JobReply struct {
	ID   string    `json:"id"`   // chat-turn request ID
	Turn string    `json:"turn"` // server turn ID, the transcript's turn_id
	At   time.Time `json:"at"`
}

// notFound is a not-found error with its own wording.
type notFound string

func (e notFound) Error() string      { return string(e) }
func (notFound) Is(target error) bool { return target == errNotFound }

var (
	errJobUnavailable = notFound("job unavailable in this conversation")
	// ErrLocalOnlyChat refuses chat context for a local-only job whose report must stay on the cluster.
	ErrLocalOnlyChat = errors.New("local-only jobs cannot be discussed in chat yet")
	errJobReply      = errors.New("reply to a job in its hob's conversation")
)

// jobForChat is the owner's job, only for a conversation with the job's hob.
func jobForChat(w *workspace, bot, id string) (*Job, error) {
	if w == nil || bot == "" || id == "" {
		return nil, errJobUnavailable
	}
	j := w.Jobs[id]
	if j == nil || j.Bot != bot {
		return nil, errJobUnavailable
	}
	return j, nil
}

// ChatJob returns bounded context on the owner's job for its hob, to be passed as untrusted data.
func (s *Service) ChatJob(owner, bot, id string) (string, error) {
	if s.replica != nil && !s.loaded.Load() {
		return "", errJobUnavailable
	}
	s.mu.Lock()
	w := s.state[owner]
	j, err := jobForChat(w, bot, id)
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	if j.IsLocalOnly() {
		s.mu.Unlock()
		return "", ErrLocalOnlyChat
	}
	var step *Progress
	for _, p := range s.liveProgress(owner, w, time.Now().UTC()) {
		if p.Job == j.ID && !p.LocalOnly {
			step = &p
			break
		}
	}
	s.mu.Unlock()

	var b strings.Builder
	fmt.Fprintf(&b, "Job: %s\nState: %s\n\nRequest:\n%s\n", trimBytes(j.Title, chatTitleBytes), j.State, excerpt(j.Outcome, jobContextOutcomeBytes, "[Request excerpt ends here.]"))
	if step != nil {
		fmt.Fprintf(&b, "\nLatest step: %s", trimRunes(step.Step, jobContextStepRunes))
		if step.Percent != nil {
			fmt.Fprintf(&b, " (%d%%)", *step.Percent)
		}
		b.WriteString("\n")
	}
	// The report goes only to its author's conversation, as with ChatReport.
	if a := w.Artifacts[j.Artifact]; a != nil && a.Bot == bot && len(a.Versions) > 0 {
		v := a.Versions[len(a.Versions)-1]
		if !v.LocalOnly {
			fmt.Fprintf(&b, "\nLatest report: %s (version %d)\n%s\n", trimBytes(a.Title, chatTitleBytes), v.Number, excerpt(v.Text, jobContextReportBytes, "[Report excerpt ends here.]"))
		}
	}
	return b.String(), nil
}

// NoteJobReply records a reply on the owner's job and changes nothing else about it.
func (s *Service) NoteJobReply(owner, id string, r JobReply) error {
	if r.ID == "" || r.Turn == "" {
		return errJobReply
	}
	if r.At.IsZero() {
		r.At = time.Now().UTC()
	}
	return s.edit(owner, func(w *workspace) error {
		j := w.Jobs[id]
		if j == nil {
			return errJobUnavailable
		}
		addJobReply(j, r)
		return nil
	})
}

func addJobReply(j *Job, r JobReply) {
	// The same request noted again is a resumed reply under a new turn: it replaces the old one.
	for i := range j.Replies {
		if j.Replies[i].ID == r.ID {
			j.Replies[i] = r
			return
		}
	}
	if len(j.Replies) >= jobReplyLimit {
		j.Replies = j.Replies[len(j.Replies)-jobReplyLimit+1:]
	}
	j.Replies = append(j.Replies, r)
}

func excerpt(text string, limit int, marker string) string {
	if len(text) <= limit {
		return text
	}
	return trimBytes(text, limit) + "\n" + marker
}

func trimRunes(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit])
}
