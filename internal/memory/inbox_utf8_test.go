package memory

import (
	"strings"
	"testing"
)

func TestInboxUnicodeRoundTrip(t *testing.T) {
	svc := newTestInbox(t, 0)
	for _, r := range []string{"é", "界", "🦞"} {
		subject := strings.Repeat("s", MaxInboxSubject-1)
		item := post(t, svc, "pip", subject+r, 0)
		if item.Subject != subject {
			t.Fatalf("split %q in subject", r)
		}
		result := strings.Repeat("r", MaxInboxResult-1)
		if _, err := svc.Resolve(t.Context(), "pip", item.Id, InboxOutcome{Result: result + r}); err != nil {
			t.Fatal(err)
		}
		saved, err := svc.Get(t.Context(), "pip", item.Id)
		if err != nil || saved.Result != result {
			t.Fatalf("round trip failed for %q: %v", r, err)
		}
	}
}
