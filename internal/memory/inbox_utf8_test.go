package memory

import (
	"strings"
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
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
		journal, err := svc.Journal(t.Context(), &pb.BotInboxItem{
			Recipient: "pip", Body: "journal entry", Subject: subject + r, Result: result + r,
		})
		if err != nil {
			t.Fatal(err)
		}
		entry, err := svc.Get(t.Context(), "pip", journal.Id)
		if err != nil || entry.Subject != subject || entry.Result != result {
			t.Fatalf("explicit subject or journal result split %q: %v", r, err)
		}
		if _, err := svc.Resolve(t.Context(), "pip", item.Id, InboxOutcome{Result: result + r}); err != nil {
			t.Fatal(err)
		}
		saved, err := svc.Get(t.Context(), "pip", item.Id)
		if err != nil || saved.Result != result {
			t.Fatalf("round trip failed for %q: %v", r, err)
		}
	}
}
