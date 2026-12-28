package gateway

import (
	"context"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// localOnlyInbox serves one local-only and one plain inbox item.
type localOnlyInbox struct {
	InboxAPI
}

func (localOnlyInbox) List(context.Context, string, memory.InboxFilter) ([]*pb.BotInboxItem, error) {
	return []*pb.BotInboxItem{
		{Id: "secret", Recipient: "worker", RequestedBy: "user:alice", Subject: "SECRET local-only subject", Result: "SECRET local-only result", WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true}},
		{Id: "plain", Recipient: "worker", RequestedBy: "user:alice", Subject: "PLAIN subject", Result: "PLAIN result"},
	}, nil
}

// TestWithHearthWorkSkipsLocalOnlyInboxRows checks that chat context never
// includes local-only inbox work: its subject and result must stay out of the
// prompt even though a plain item from the same queue is visible.
func TestWithHearthWorkSkipsLocalOnlyInboxRows(t *testing.T) {
	s := NewServer(RESTConfig{Bots: &memBots{recs: map[string]*pb.BotRecord{"worker": {Id: "worker", Owner: "user:alice", Enabled: true}}}, Inbox: localOnlyInbox{}}, nil)
	messages := s.withHearthWork(t.Context(), &types.Claims{UserID: "alice"}, "worker", nil)
	if len(messages) != 1 {
		t.Fatalf("want one chat context message, got %d", len(messages))
	}
	content := messages[0].Content
	if !strings.Contains(content, "PLAIN subject") || !strings.Contains(content, "PLAIN result") {
		t.Fatalf("plain inbox work missing from chat context: %q", content)
	}
	if strings.Contains(content, "SECRET") {
		t.Fatalf("local-only inbox work leaked into chat context: %q", content)
	}
}
