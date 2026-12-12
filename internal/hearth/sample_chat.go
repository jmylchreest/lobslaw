package hearth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type sampleTurn struct {
	AllowQuestions bool                   `json:"allow_questions,omitempty"`
	Clarification  *turn.Clarification    `json:"clarification,omitempty"`
	ID             string                 `json:"id"`
	Bot            string                 `json:"bot"`
	Message        string                 `json:"message"`
	State          string                 `json:"state"`
	Event          string                 `json:"event"`
	Data           map[string]string      `json:"data"`
	Created        time.Time              `json:"created_at"`
	Updated        time.Time              `json:"updated_at"`
	Report         *types.ReportReference `json:"report,omitempty"`
	Job            string                 `json:"job,omitempty"`
}

// sampleTurnRequest has the same fields as the console's POST /v1/chat-turns.
type sampleTurnRequest struct {
	AllowQuestions   bool `json:"allow_questions"`
	ID, Bot, Message string
	SessionID        string                 `json:"session_id"`
	Uploads          []string               `json:"upload_ids"`
	Report           *types.ReportReference `json:"report"`
	Job              string                 `json:"job"`
}

type sampleWork struct {
	ID         string     `json:"id"`
	Sender     string     `json:"sender"`
	Recipient  string     `json:"recipient"`
	Subject    string     `json:"subject"`
	Body       string     `json:"body"`
	Status     string     `json:"status"`
	Kind       string     `json:"kind"`
	Result     string     `json:"result,omitempty"`
	OriginTurn string     `json:"origin_turn_id,omitempty"`
	Created    time.Time  `json:"created_at"`
	Completed  *time.Time `json:"completed_at,omitempty"`
}

func sampleBot(id string) bool { return id == "bracken" || id == "fern" || id == "pip" }

// SampleConversation handles the same read/send contracts as the application
// console, using deterministic actors for the isolated demo only.
func (s *Service) SampleConversation(w http.ResponseWriter, r *http.Request, owner string) {
	if !s.opts.Sample {
		result(w, nil, errNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case len(parts) == 4 && parts[1] == "chat-turns" && parts[3] == "answer" && r.Method == http.MethodPost:
		s.answerSampleQuestion(w, r, owner, parts[2])
	case len(parts) == 2 && parts[1] == "chat-turns" && r.Method == http.MethodPost:
		s.startSampleTurn(w, r, owner)
	case len(parts) == 3 && parts[1] == "chat-turns" && r.Method == http.MethodDelete:
		s.stopSampleTurn(w, owner, parts[2])
	case r.Method == http.MethodGet:
		s.readSampleConversation(w, r, owner, parts)
	default:
		result(w, nil, errNotFound)
	}
}

func (s *Service) startSampleTurn(w http.ResponseWriter, r *http.Request, owner string) {
	var in sampleTurnRequest
	if err := decode(w, r, &in); err != nil {
		result(w, nil, err)
		return
	}
	if in.Job != "" && in.Report != nil {
		result(w, nil, errJobReply)
		return
	}
	if !sampleBot(in.Bot) || !strings.HasPrefix(in.ID, "chat-") || len(in.ID) > 80 || strings.ContainsAny(in.ID, "/?#") || strings.TrimSpace(in.Message) == "" || len(in.Message) > 4000 || len(in.Uploads) > 0 {
		result(w, nil, errors.New("enter a message for a sample hob"))
		return
	}
	now := time.Now().UTC()
	v := sampleTurn{AllowQuestions: in.AllowQuestions, ID: in.ID, Bot: in.Bot, Message: in.Message, State: "running", Event: "start", Data: map[string]string{"turnId": in.ID}, Created: now, Updated: now, Report: in.Report, Job: in.Job}
	err := s.edit(owner, func(a *workspace) error {
		if a.Chat == nil {
			a.Chat = map[string]*sampleTurn{}
		}
		if old := a.Chat[in.ID]; old != nil {
			if old.AllowQuestions != in.AllowQuestions || old.Bot != in.Bot || old.Message != in.Message || !old.Report.Equal(in.Report) || old.Job != in.Job {
				return errConflict
			}
			v = *old
			return nil
		}
		if len(a.Chat) >= 160 {
			return errors.New("sample conversation history is full")
		}
		for _, old := range a.Chat {
			if old.Bot == in.Bot && (old.State == "running" || old.State == "waiting") {
				return errConflict
			}
		}
		if v.Job != "" {
			j, err := jobForChat(a, v.Bot, v.Job)
			if err != nil {
				return err
			}
			addJobReply(j, JobReply{ID: v.ID, Turn: v.ID, At: now})
		}
		var reportReply string
		if v.Report != nil {
			artifact, version, err := reportForChat(a, v.Bot, *v.Report)
			if err != nil {
				return err
			}
			reportReply = sampleReportReply(artifact.Title, version)
		}
		initialSampleReply(&v, now, a.Prefs.Timezone, reportReply)
		a.Chat[in.ID] = &v
		return nil
	})
	if err == nil && v.State == "running" && sampleDelegates(v) {
		s.reportSampleProgress(owner, v, now)
	}
	result(w, v, err)
}

func initialSampleReply(v *sampleTurn, now time.Time, zone, reportReply string) {
	if sampleAsksClock(v.Message) {
		// A clock reading is live data. Return it directly from the
		// saved workshop time zone without starting simulated work.
		completeSampleTurn(v, sampleClockReply(now, zone), now)
	} else if reportReply != "" {
		completeSampleTurn(v, reportReply, now)
	}
	if v.AllowQuestions && v.State == "running" && v.Bot == "bracken" && sampleWords(v.Message) == "compare competitor prices" {
		v.State, v.Event = "waiting", "needs_answer"
		question := turn.Question{
			Text:    "Which billing period should I compare?",
			Reason:  "Annual discounts can change the ranking.",
			Options: []string{"Monthly", "Annual", "Both"},
		}
		v.Clarification = &turn.Clarification{ID: newID(), ExpiresAt: now.Add(5 * time.Minute), Question: question}
	}
}

// reportSampleProgress plays the lead's reports on the workshop example, keyed by its turn as a real chat turn's are.
func (s *Service) reportSampleProgress(owner string, v sampleTurn, now time.Time) {
	step, percent := "Fern is checking the workshop notebook", 30
	if now.Sub(v.Created) >= sampleFernFinishes {
		step, percent = "Pip is summarising what the team needs", 70
	}
	s.recordProgress(owner, Progress{Turn: v.ID, Bot: v.Bot, Team: "hollow", Step: step, Percent: &percent, Updated: now})
}

func (s *Service) stopSampleTurn(w http.ResponseWriter, owner, id string) {
	var v *sampleTurn
	err := s.edit(owner, func(a *workspace) error {
		v = a.Chat[id]
		if v == nil {
			return errNotFound
		}
		if v.State == "running" || v.State == "waiting" {
			v.State = "cancelled"
			v.Event = "error"
			v.Updated = time.Now().UTC()
			v.Data = map[string]string{"message": "Reply stopped."}
		}
		return nil
	})
	result(w, v, err)
}

func (s *Service) readSampleConversation(w http.ResponseWriter, r *http.Request, owner string, parts []string) {
	s.mu.Lock()
	account := s.state[owner]
	s.mu.Unlock()
	var turns []*sampleTurn
	if account != nil {
		for _, v := range account.Chat {
			turns = append(turns, v)
		}
	}
	slices.SortFunc(turns, func(a, b *sampleTurn) int { return a.Created.Compare(b.Created) })
	switch {
	case len(parts) == 2 && parts[1] == "chat-turns":
		var latest *sampleTurn
		for _, v := range turns {
			if v.Bot == r.URL.Query().Get("bot") {
				latest = v
			}
		}
		result(w, map[string]any{"turn": latest}, nil)
	case len(parts) == 3 && parts[1] == "chat-turns":
		if account == nil || account.Chat[parts[2]] == nil {
			result(w, nil, errNotFound)
			return
		}
		result(w, account.Chat[parts[2]], nil)
	case len(parts) == 3 && parts[1] == "sessions":
		id := strings.TrimPrefix(parts[2], "bot:")
		messages := []map[string]any{}
		for _, v := range turns {
			if v.Bot != id || v.State != "completed" {
				continue
			}
			user := map[string]any{"seq": len(messages) + 1, "role": "user", "content": v.Message, "turn_id": v.ID}
			if v.Clarification != nil && v.Clarification.Answer != nil {
				user["clarification"] = v.Clarification
			}
			messages = append(messages, user, map[string]any{"seq": len(messages) + 2, "role": "assistant", "content": v.Data["text"], "turn_id": v.ID})
		}
		result(w, map[string]any{"messages": messages}, nil)
	case len(parts) == 4 && parts[1] == "bots" && parts[3] == "sessions":
		list := []map[string]any{}
		for _, v := range slices.Backward(turns) {
			if v.Bot == parts[2] && v.State == "completed" {
				list = append(list, map[string]any{"id": "bot:" + v.Bot, "updated_at": v.Updated})
				break
			}
		}
		result(w, map[string]any{"sessions": list}, nil)
	case len(parts) == 2 && parts[1] == "activity", len(parts) == 4 && parts[1] == "bots" && parts[3] == "inbox", len(parts) == 4 && parts[1] == "inbox":
		readSampleHandoffs(w, parts, turns)
	default:
		result(w, nil, errNotFound)
	}
}

func readSampleHandoffs(w http.ResponseWriter, parts []string, turns []*sampleTurn) {
	items := sampleHandoffs(turns)
	list := []sampleWork{}
	for _, i := range items {
		if len(parts) == 2 || i.Recipient == parts[2] {
			if len(parts) == 4 && parts[1] == "inbox" && parts[3] == i.ID {
				result(w, i, nil)
				return
			}
			list = append(list, i)
		}
	}
	if parts[1] == "inbox" {
		result(w, nil, errNotFound)
		return
	}
	result(w, map[string]any{"items": list}, nil)
}

func sampleHandoffs(turns []*sampleTurn) []sampleWork {
	var out []sampleWork
	now := time.Now()
	for _, v := range turns {
		if !sampleDelegates(*v) {
			continue
		}
		steps := []struct{ bot, title, result string }{
			{"fern", "Check the workshop notebook", "The notebook has two open items: confirm the date and collect the latest notes."},
			{"pip", "Summarise what the team needs", "Confirm the date first, then use the latest notes to prepare the final brief."},
		}
		for index, a := range steps {
			i := sampleWork{ID: v.ID + "-" + a.bot, Sender: "bot:bracken", Recipient: a.bot, Subject: a.title, Body: v.Message, Status: "claimed", Kind: "task", OriginTurn: v.ID, Created: v.Created.Add(time.Duration(index+1) * time.Millisecond)}
			fernDone := v.Created.Add(sampleFernFinishes)
			switch v.State {
			case "completed":
				i.Status = "done"
				i.Result = a.result
				i.Completed = &v.Updated
			case "cancelled":
				i.Status = "cancelled"
			default:
				if index == 0 && !now.Before(fernDone) {
					i.Status, i.Result, i.Completed = "done", a.result, &fernDone
				} else if index == 1 && now.Before(fernDone) {
					i.Status = "pending"
				}
			}
			out = append(out, i)
		}
	}
	return out
}

// sampleFernFinishes is when Fern's step of the workshop example completes.
const sampleFernFinishes = 2 * time.Second

// Only the opt-in workshop example plays a simulated handoff. In particular,
// mentioning a team member in an unrelated request cannot create fake work.
const sampleChatExample = "Ask Fern to check the workshop notebook, then have Pip pull together a short summary and attach a copy."

func sampleDelegates(v sampleTurn) bool {
	return v.Report == nil && v.Bot == "bracken" && sampleWords(v.Message) == sampleWords(sampleChatExample)
}

func sampleReportReply(title string, v Version) string {
	text := v.Text
	if _, findings, ok := strings.Cut(text, "\n## What I found\n"); ok {
		text, _, _ = strings.Cut(findings, "\n## Next step\n")
	}
	text = strings.TrimSpace(text)
	const limit = 620
	if len(text) > limit {
		text = trimBytes(text, limit) + "…"
	}
	if text == "" {
		return fmt.Sprintf("I found **%s** (v%d). It has no report text to quote here.", title, v.Number)
	}
	return fmt.Sprintf("From **%s** (v%d):\n\n> %s\n\nThis preview can quote the saved report. Answering follow-up questions about it requires a connected model.", title, v.Number, strings.ReplaceAll(text, "\n", "\n> "))
}

func sampleWords(text string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ")
}

var sampleClockQuestion = regexp.MustCompile(`\b(?:what time (?:is it|it is)(?: right now| now| currently)?|what (?:is|s) the time|tell me the time(?: right now| now)?|the time right now|the time now|current time)(?: please)?$`)

func sampleAsksClock(message string) bool {
	return sampleClockQuestion.MatchString(sampleWords(message))
}

func sampleClockReply(now time.Time, zone string) string {
	location, err := workspaceLocation(zone)
	if err != nil {
		location = time.UTC
	}
	return fmt.Sprintf("It’s **%s** (%s).", now.In(location).Format("15:04"), location.String())
}

// sampleWhy is Fern's reason for a sample notebook request, so Ask why shows what a hob would say. %s is the job.
const sampleWhy = "I’m working on %s, and the notes I need are in the Sample notebook. I’d only read it, and only for this job. If you say no, I won’t open it: I’ll finish with what I have and tell you what I couldn’t check. The job waits until you decide."

// sampleAbilities answers "What can you do?" for each sample hob, saying plainly that no model is connected.
var sampleAbilities = map[string]string{
	"bracken": "I take what you need, plan it, and hand the parts to the right hob: Fern researches and Pip writes reports and summaries. Their findings come back here, and anything that touches your files or accounts waits for your approval. No model is connected in this preview, so use **Try an example** to watch a handoff.",
	"fern":    "I research: I check sources and bring back what I found, with links. I ask before opening anything of yours, like the notebook request waiting in your Inbox. No model is connected in this preview, so my replies here are scripted.",
	"pip":     "I turn findings and notes into reports and summaries you can share. No model is connected in this preview, so to see me work with Fern, use **Try an example** in Bracken’s chat.",
}

var sampleAbilityQuestion = regexp.MustCompile(`\b(?:what can (?:you|u) do|what do you do|what are you for|how can you help|what can you help with)\b`)

func sampleAsksAbilities(words string) bool { return sampleAbilityQuestion.MatchString(words) }

func completeSampleTurn(v *sampleTurn, text string, now time.Time) {
	v.State, v.Event, v.Updated = "completed", "reply", now
	v.Data = map[string]string{"text": text, "turnId": v.ID}
}

func (s *Service) advanceSampleChat(ctx context.Context, owner string, v sampleTurn, now time.Time) {
	if now.Sub(v.Created) < 5*time.Second {
		if sampleDelegates(v) {
			s.reportSampleProgress(owner, v, now)
		}
		return
	}
	s.mu.Lock()
	account := s.state[owner]
	var zone string // no workspace yet reads as UTC, like an unset zone
	sampleFollowup := false
	jobTitle := "this job"
	if account != nil {
		zone = account.Prefs.Timezone
		if j := account.Jobs[v.Job]; j != nil && j.Title != "" {
			jobTitle = "**" + j.Title + "**"
		}
		if v.Bot == "fern" || v.Bot == "pip" {
			for _, prior := range account.Chat {
				if !prior.Created.After(v.Created) && prior.State != "cancelled" && sampleDelegates(*prior) {
					sampleFollowup = true
					break
				}
			}
		}
	}
	s.mu.Unlock()
	text := "This workshop is a scripted preview with no model connected. Ask what I can do, or use **Try an example** in Bracken’s chat to see a handoff."
	words := sampleWords(v.Message)
	switch {
	case sampleAsksClock(v.Message): // Also finish clock questions left running by an older preview.
		text = sampleClockReply(now, zone)
	case v.Bot == "fern" && strings.HasPrefix(words, "why are you asking for this permission"):
		text = fmt.Sprintf(sampleWhy, jobTitle)
	case sampleFollowup && (strings.Contains(words, "notebook") || strings.Contains(words, "the date") || strings.Contains(words, "the notes")):
		text = "In the workshop example, the notes don’t confirm a date yet. Your message is saved in this conversation."
	case words == "hello" || words == "hi" || words == "hey":
		text = "Hello! You’re in the sample workshop. Ask what I can do, or use **Try an example** in Bracken’s chat to see a handoff."
	case sampleAsksAbilities(words):
		text = sampleAbilities[v.Bot]
	}
	if sampleDelegates(v) {
		text = "In this example, Fern checked the notebook and Pip pulled the findings together. **The next step is to confirm the date**, then prepare the brief from the latest notes. You can open either hob’s conversation to see the handoff."
		_, err := s.PostDelivery(ctx, owner, "bracken", "hollow", v.ID, "", "Workshop brief", "Sample summary from Fern and Pip.", "workshop-brief.md", base64.StdEncoding.EncodeToString([]byte("# Workshop brief\n\nConfirm the date, then prepare the brief from the latest notes.\n")))
		if err == nil {
			text += " I’ve attached a copy here as well."
		}
	}
	_ = s.edit(owner, func(w *workspace) error {
		current := w.Chat[v.ID]
		if current != nil && current.State == "running" {
			completeSampleTurn(current, text, now)
		}
		return nil
	})
}

func (s *Service) answerSampleQuestion(w http.ResponseWriter, r *http.Request, owner, id string) {
	var a turn.Answer
	if err := decode(w, r, &a); err != nil || !a.Valid() {
		result(w, nil, errors.New("enter a valid answer"))
		return
	}
	err := s.edit(owner, func(ws *workspace) error {
		t := ws.Chat[id]
		if t == nil || t.Clarification == nil || t.Clarification.ID != a.QuestionID {
			return errNotFound
		}
		if prior := t.Clarification.Answer; prior != nil && *prior == a {
			return errNoChange
		}
		now := time.Now().UTC()
		if t.State != "waiting" || !now.Before(t.Clarification.ExpiresAt) {
			return errConflict
		}
		t.Clarification.Answer = &a
		text := "This preview uses sample prices. For both plans, Acorn costs £12 per month or £120 per year. Birch costs £11 per month or £126 per year."
		switch a.Text {
		case "Monthly":
			text = "Sample monthly prices are £12 for Acorn and £11 for Birch. Birch costs £1 less per month."
		case "Annual":
			text = "Sample annual prices are £120 for Acorn and £126 for Birch. Acorn costs £6 less per year."
		}
		completeSampleTurn(t, text, now)
		return nil
	})
	result(w, map[string]bool{"accepted": err == nil}, err)
}

func (s *Service) expireSampleQuestion(owner, id string, now time.Time) {
	_ = s.edit(owner, func(w *workspace) error {
		t := w.Chat[id]
		if t == nil || t.State != "waiting" {
			return errNoChange
		}
		t.State, t.Event, t.Updated = "failed", "error", now
		t.Data = map[string]string{"message": "The question expired without an answer."}
		return nil
	})
}
