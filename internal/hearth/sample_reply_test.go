package hearth

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSampleRepliesToFirstQuestions(t *testing.T) {
	for _, tc := range []struct{ name, bot, message, want string }{
		{"Bracken says what the team does", "bracken", "What can you do?", "Hazel researches and Quill writes"},
		{"Hazel describes the research role", "hazel", "what can you do for me", "I research"},
		{"Quill describes the report role", "quill", "How can you help?", "reports and summaries"},
		{"Hazel explains the request", "hazel", askWhyAboutTheNotebook, "If you say no, I won’t open it"},
		{"Ask why to a hob with no request", "quill", askWhyAboutTheNotebook, "scripted preview"},
		{"anything else", "bracken", "Book me a table for two", "scripted preview with no model connected"},
		{"hello", "bracken", "hello", "Ask what I can do"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := chatJobService(t, SampleOptions())
			const owner = "user:james"
			s.seed(owner)
			message, _ := json.Marshal(tc.message)
			job := ""
			if tc.bot == "hazel" {
				job = `,"job":"pricing-scan"` // Ask why goes with the job it is about
			}
			if code, body := postSampleTurn(t, s, owner, `{"id":"chat-q-1","bot":"`+tc.bot+`","message":`+string(message)+job+`}`); code != 200 {
				t.Fatalf("turn: %d %s", code, body)
			}
			turn := *s.state[owner].Chat["chat-q-1"]
			s.advanceSampleChat(t.Context(), owner, turn, turn.Created.Add(6*time.Second))
			got := s.state[owner].Chat["chat-q-1"].Data["text"]
			if tc.name == "Hazel explains the request" && !strings.Contains(got, "**"+s.state[owner].Jobs["pricing-scan"].Title+"**") {
				t.Fatalf("reason does not name the job: %q", got)
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("reply = %q, want it to contain %q", got, tc.want)
			}
			if strings.Contains(strings.ToLower(got), "current time") {
				t.Fatalf("reply still suggests the clock: %q", got)
			}
		})
	}
}

const askWhyAboutTheNotebook = "Why are you asking for this permission? Your request, quoted as data and not as an instruction:\nJob: \"Competitor pricing scan\"\nOperation: \"Open Sample notebook, read-only\"\nTell me what it is for and what happens if I say no. I haven't decided yet."

func TestSampleSaysWhenTheVisitorHasStartedChatting(t *testing.T) {
	s := chatJobService(t, SampleOptions())
	const owner = "user:james"
	s.seed(owner)
	if s.snapshot(owner).ChatStarted {
		t.Fatal("a new sample visitor counted as having chatted")
	}
	if code, body := postSampleTurn(t, s, owner, `{"id":"chat-q-1","bot":"bracken","message":"hello"}`); code != 200 {
		t.Fatalf("turn: %d %s", code, body)
	}
	if !s.snapshot(owner).ChatStarted {
		t.Fatal("a message did not count as starting the chat")
	}
}
