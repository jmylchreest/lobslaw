package gateway

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/bots"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type deleteTestInbox struct {
	InboxAPI
	cancelled []string
}

func (d *deleteTestInbox) List(context.Context, string, bots.InboxFilter) ([]*lobslawv1.BotInboxItem, error) {
	return []*lobslawv1.BotInboxItem{{Id: "one", Status: lobslawv1.InboxStatus_INBOX_STATUS_PENDING}, {Id: "two", Status: lobslawv1.InboxStatus_INBOX_STATUS_PENDING}}, nil
}
func (d *deleteTestInbox) Cancel(_ context.Context, _, id string) (*lobslawv1.BotInboxItem, error) {
	d.cancelled = append(d.cancelled, id)
	return &lobslawv1.BotInboxItem{Id: id}, nil
}

type deleteTestRoutines struct {
	RoutineAPI
	cancelled int
}

func (d *deleteTestRoutines) CountBotSchedules(context.Context, string) (int, error) { return 3, nil }
func (d *deleteTestRoutines) CancelBotSchedules(context.Context, string) (int, error) {
	d.cancelled = 3
	return 3, nil
}

func TestBotDeleteReportsThenCancelsAndProtectsOwnership(t *testing.T) {
	t.Parallel()
	inbox, routines := &deleteTestInbox{}, &deleteTestRoutines{}
	srv := startWebREST(t, &captureRunner{}, func(c *RESTConfig) {
		c.Bots = &memBots{recs: map[string]*lobslawv1.BotRecord{
			"worker": {Id: "worker", Owner: "user:alice", Enabled: true},
			"chief":  {Id: "chief", Owner: "user:alice", Enabled: true, IsCoordinator: true},
			"theirs": {Id: "theirs", Owner: "user:bob", Enabled: true},
		}}
		c.Groups = &memGroups{recs: []*lobslawv1.GroupRecord{{Id: "ops", Name: "Operations", CoordinatorBotId: "chief", Owner: "user:alice"}}}
		c.Inbox, c.Routines = inbox, routines
	})
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	call := func(method, path string) (int, string) {
		t.Helper()
		resp := doJSON(t, method, webBaseURL(srv)+path, "", auth)
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	if code, _ := call(http.MethodGet, "/v1/bots/theirs?impact=delete"); code != http.StatusForbidden {
		t.Fatalf("non-owner counts = %d, want 403", code)
	}
	if code, _ := call(http.MethodDelete, "/v1/bots/theirs"); code != http.StatusForbidden {
		t.Fatalf("non-owner delete = %d, want 403", code)
	}
	code, body := call(http.MethodDelete, "/v1/bots/chief")
	if code != http.StatusConflict || !strings.Contains(body, "Operations") {
		t.Fatalf("team lead delete = %d %s, want 409 naming the team", code, body)
	}
	if len(inbox.cancelled) != 0 || routines.cancelled != 0 {
		t.Fatal("a refused delete cancelled work")
	}

	code, body = call(http.MethodGet, "/v1/bots/worker?impact=delete")
	if code != http.StatusOK || !strings.Contains(body, `"queued_jobs":2`) || !strings.Contains(body, `"schedules":3`) {
		t.Fatalf("counts = %d %s", code, body)
	}
	if len(inbox.cancelled) != 0 {
		t.Fatal("reading the counts cancelled work")
	}
	if code, body = call(http.MethodDelete, "/v1/bots/worker"); code != http.StatusNoContent {
		t.Fatalf("owner delete = %d %s", code, body)
	}
	if len(inbox.cancelled) != 2 || routines.cancelled != 3 {
		t.Fatalf("delete cancelled %v jobs and %d schedules, want 2 and 3", inbox.cancelled, routines.cancelled)
	}
}
