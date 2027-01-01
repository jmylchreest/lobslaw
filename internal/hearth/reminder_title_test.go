package hearth

import "testing"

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
