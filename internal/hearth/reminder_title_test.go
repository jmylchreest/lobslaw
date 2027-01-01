package hearth

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReminderTitle(t *testing.T) {
	long := "Take the recycling out and bring the garden bins round to the front before eight"
	for text, want := range map[string]string{
		"Drink water":                 "Drink water",
		"Reminder: drink water\nmore": "drink water",
		"  ":                          "Reminder",
		long:                          "Take the recycling out and bring the garden bins round to t…",
	} {
		if got := reminderTitle(text); got != want {
			t.Errorf("reminderTitle(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestReminderTitleFitsTheByteLimit(t *testing.T) {
	for _, text := range []string{strings.Repeat("⏰", 60), strings.Repeat("🐈", 50), strings.Repeat("🐈", 80)} {
		got := reminderTitle(text)
		if len(got) > 180 || !utf8.ValidString(got) {
			t.Errorf("reminderTitle gave %d bytes: %q", len(got), got)
		}
	}
}
