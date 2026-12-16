package github

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Timeline event types that readiness depends on; every other type is only counted.
const (
	TimelineReviewRequested      = "review_requested"
	TimelineReviewRequestRemoved = "review_request_removed"
	TimelineReadyForReview       = "ready_for_review"
	TimelineConvertToDraft       = "convert_to_draft"
	TimelineHeadRefForcePushed   = "head_ref_force_pushed"
	TimelineCommitted            = "committed"
)

var timelineKinds = map[string]bool{
	TimelineReviewRequested: true, TimelineReviewRequestRemoved: true, TimelineReadyForReview: true,
	TimelineConvertToDraft: true, TimelineHeadRefForcePushed: true, TimelineCommitted: true,
}

// TimelineEvent is one kept event; an empty CreatedAt means GitHub gave no usable time, so it is unknown.
// ID and NodeID are GitHub's stable event identity when present. CommitDate is commit metadata, never an event or push time.
type TimelineEvent struct {
	Event             string `json:"event"`
	ID                string `json:"id,omitempty"`
	NodeID            string `json:"node_id,omitempty"`
	Actor             string `json:"actor,omitempty"`
	ReviewRequester   string `json:"review_requester,omitempty"`
	RequestedReviewer string `json:"requested_reviewer,omitempty"`
	RequestedTeam     string `json:"requested_team,omitempty"`
	SHA               string `json:"sha,omitempty"`
	CreatedAt         string `json:"created_at,omitempty"`
	CommitDate        string `json:"commit_date,omitempty"`
}

// Timeline is the newest bounded window, oldest first; Truncated alone means newer events are missing, with OldestOmitted older ones.
type Timeline struct {
	Events        []TimelineEvent `json:"events"`
	Omitted       int             `json:"omitted"`
	Truncated     bool            `json:"truncated"`
	OldestOmitted bool            `json:"oldest_omitted"`
}

type timelineRaw struct {
	Event             string          `json:"event"`
	ID                json.RawMessage `json:"id"`
	NodeID            string          `json:"node_id"`
	CreatedAt         *string         `json:"created_at"`
	Actor             *Actor          `json:"actor"`
	ReviewRequester   *Actor          `json:"review_requester"`
	RequestedReviewer *Actor          `json:"requested_reviewer"`
	RequestedTeam     *struct {
		Slug string `json:"slug"`
	} `json:"requested_team"`
	SHA       string `json:"sha"`
	CommitID  string `json:"commit_id"`
	Committer *struct {
		Date *string `json:"date"`
	} `json:"committer"`
}

// timelinePage decodes only a JSON array, so null, an object or a scalar is refused rather than read as an empty page.
type timelinePage []timelineRaw

// UnmarshalJSON rejects any top-level value that is not an array.
func (p *timelinePage) UnmarshalJSON(data []byte) error {
	if jsontext.Value(data).Kind() != '[' {
		return errors.New("github: timeline page is not an array")
	}
	return json.Unmarshal(data, (*[]timelineRaw)(p))
}

// PullRequestTimeline reads the newest bounded window of timeline events in at most maxTimelineRequests requests.
func (s *Service) PullRequestTimeline(ctx context.Context, owner, repo string, number int) (Timeline, error) {
	root, token, err := s.numberedRepository(ctx, owner, repo, number)
	if err != nil {
		return Timeline{}, err
	}
	base := fmt.Sprintf("%s/issues/%d/timeline?per_page=%d", root, number, MaxReviewItems)
	requests := 0
	get := func(page int) ([]timelineRaw, string, error) {
		if requests >= maxTimelineRequests {
			return nil, "", errors.New("github: timeline request bound reached")
		}
		requests++
		path := base
		if page > 1 {
			path += "&page=" + strconv.Itoa(page)
		}
		items := timelinePage{}
		link, err := s.readJSONLink(ctx, path, token, &items)
		if err == nil && len(items) > MaxReviewItems {
			err = errors.New("github: review response exceeded limit")
		}
		return items, link, err
	}
	first, link, err := get(1)
	if err != nil {
		return Timeline{}, err
	}
	last, hasLast := lastPage(link)
	more := strings.Contains(link, `rel="next"`) || (hasLast && last != 1)
	if last < 2 {
		return buildTimeline(first, more, false), nil
	}
	newest, _, err := get(last)
	if err != nil {
		return Timeline{}, err
	}
	window, from := newest, last
	if len(newest) < MaxReviewItems {
		prev := first
		if last > 2 {
			if prev, _, err = get(last - 1); err != nil {
				return Timeline{}, err
			}
		}
		window, from = slices.Concat(prev, newest), last-1
	}
	dropped := from > 1
	if len(window) > MaxReviewItems {
		window, dropped = window[len(window)-MaxReviewItems:], true
	}
	return buildTimeline(window, dropped, dropped), nil
}

func buildTimeline(items []timelineRaw, truncated, oldestOmitted bool) Timeline {
	out := Timeline{Events: []TimelineEvent{}, Truncated: truncated, OldestOmitted: oldestOmitted}
	for _, raw := range items {
		if !timelineKinds[raw.Event] {
			out.Omitted++
			continue
		}
		out.Events = append(out.Events, raw.keep())
	}
	return out
}

// lastPage parses only the page number of a rel="last" link; the URL itself is never used. Zero means unusable.
func lastPage(link string) (page int, found bool) {
	for part := range strings.SplitSeq(link, ",") {
		target, params, _ := strings.Cut(part, ";")
		if !strings.Contains(params, `rel="last"`) {
			continue
		}
		u, err := url.Parse(strings.Trim(strings.TrimSpace(target), "<>"))
		if err != nil {
			return 0, true
		}
		n, err := strconv.Atoi(u.Query().Get("page"))
		if err != nil || n < 1 || n > maxTimelinePage {
			return 0, true
		}
		return n, true
	}
	return 0, false
}

func (r timelineRaw) keep() TimelineEvent {
	event := TimelineEvent{Event: r.Event, Actor: loginOf(r.Actor), ReviewRequester: loginOf(r.ReviewRequester), SHA: r.commitSHA()}
	if r.RequestedReviewer != nil {
		event.RequestedReviewer = boundedText(r.RequestedReviewer.Login, maxLoginBytes)
	}
	if r.RequestedTeam != nil {
		event.RequestedTeam = boundedText(r.RequestedTeam.Slug, maxLoginBytes)
	}
	event.ID = r.eventID()
	event.NodeID = boundedOpaque(r.NodeID, maxNodeIDBytes)
	if r.Event == TimelineCommitted {
		if r.Committer != nil {
			event.CommitDate = knownTime(r.Committer.Date)
		}
		return event
	}
	event.CreatedAt = knownTime(r.CreatedAt)
	return event
}

func loginOf(a *Actor) string {
	if a == nil {
		return ""
	}
	return boundedText(a.Login, maxLoginBytes)
}

func (r timelineRaw) commitSHA() string {
	sha := r.SHA
	if r.Event == TimelineHeadRefForcePushed {
		sha = r.CommitID
	}
	if len(sha) != headSHABytes || strings.Trim(sha, "0123456789abcdef") != "" {
		return ""
	}
	return sha
}

// eventID returns GitHub's numeric event id exactly as sent, or empty unless it is a positive integer within int64.
func (r timelineRaw) eventID() string {
	if len(r.ID) == 0 || len(r.ID) > maxEventIDBytes {
		return ""
	}
	if n, err := strconv.ParseInt(string(r.ID), 10, 64); err != nil || n < 1 || strconv.FormatInt(n, 10) != string(r.ID) {
		return ""
	}
	return string(r.ID)
}

// boundedOpaque keeps a short printable-ASCII identifier, or empty when it is over the limit or holds anything else.
func boundedOpaque(s string, limit int) string {
	if len(s) > limit || strings.ContainsFunc(s, func(r rune) bool { return r < '!' || r > '~' }) {
		return ""
	}
	return s
}

func boundedText(s string, limit int) string {
	if len(s) > limit || strings.ContainsFunc(s, unicode.IsControl) {
		return ""
	}
	return s
}

// knownTime returns a normalised time, or empty when the source is missing, null or malformed.
func knownTime(raw *string) string {
	if raw == nil {
		return ""
	}
	t, err := time.Parse(time.RFC3339, *raw)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
