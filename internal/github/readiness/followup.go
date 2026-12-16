package readiness

import (
	"strings"
	"time"
)

const (
	reviewChangesRequested = "CHANGES_REQUESTED"
	reviewCommented        = "COMMENTED"
	reviewPending          = "PENDING"
)

// followUp holds while the author owes a reply to the reviewer's last review, and releases on a reply or the timeout.
func (e *evaluation) followUp(rerequested bool) {
	if !e.hasBaseline || rerequested || !e.followUpOpen() {
		return
	}
	reply, found := e.newestAuthorReply()
	switch {
	case found && reply == ReplyPositive:
		e.release(ReleaseAuthorReplied)
	case found && reply == ReplyNegative:
		e.hold(HoldNegativeReply)
	case found:
		e.hold(HoldAmbiguousReply)
	case e.now.Sub(e.baseline) >= e.policy.FollowUpTimeout:
		e.release(ReleaseFollowUpTimeout)
	default:
		e.hold(HoldAwaitingAuthor)
	}
}

// followUpOpen is true when the reviewer's newest submitted review asks for changes or comments.
func (e *evaluation) followUpOpen() bool {
	var newest time.Time
	state := ""
	for _, r := range e.snap.Reviews {
		if !strings.EqualFold(r.User.Login, e.policy.ReviewerLogin) || r.State == reviewPending {
			continue
		}
		when, ok := parseTime(r.SubmittedAt)
		if !ok {
			e.unknownSource(SourceReviews)
			return false
		}
		if !when.Before(newest) {
			newest, state = when, r.State
		}
	}
	return state == reviewChangesRequested || state == reviewCommented
}

// newestAuthorReply classifies the author's newest comment after the baseline; only the author's own comments count.
func (e *evaluation) newestAuthorReply() (Reply, bool) {
	var newest time.Time
	reply, found := ReplyAmbiguous, false
	for _, c := range e.snap.Comments {
		if e.snap.Author == "" || !strings.EqualFold(c.User.Login, e.snap.Author) {
			continue
		}
		when, ok := parseTime(c.CreatedAt)
		if !ok {
			e.unknownSource(SourceComments)
			continue
		}
		if when.After(e.baseline) && !when.Before(newest) {
			newest, reply, found = when, Classify(c.Body), true
		}
	}
	return reply, found
}
