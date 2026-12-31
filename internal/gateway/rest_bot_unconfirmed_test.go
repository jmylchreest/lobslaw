package gateway

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/bots"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type failingBots struct {
	memBots
	err error
}

func (f *failingBots) Put(context.Context, *lobslawv1.BotRecord, uint64) (*lobslawv1.BotRecord, error) {
	return nil, f.err
}
func (f *failingBots) Delete(context.Context, string) error { return f.err }

func TestBotWriteStatusSaysWhetherItMayStillLand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"timed out", fmt.Errorf("bots: %w: %w", bots.ErrUnconfirmed, context.DeadlineExceeded), http.StatusServiceUnavailable},
		{"conflict", fmt.Errorf("bots: %w", types.ErrConflict), http.StatusConflict},
		{"refused", fmt.Errorf("bots: instructions are too long"), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := startWebREST(t, &captureRunner{}, func(c *RESTConfig) {
				c.Bots = &failingBots{err: tc.err, memBots: memBots{recs: map[string]*lobslawv1.BotRecord{"worker": {Id: "worker", Owner: "user:alice", Revision: 1}}}}
				c.Groups = &memGroups{recs: []*lobslawv1.GroupRecord{{Id: "ops", Name: "Operations", Owner: "user:alice"}}}
				c.Inbox, c.Routines = &deleteTestInbox{}, &deleteTestRoutines{}
			})
			auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
			for _, call := range []struct{ method, path, body string }{
				{http.MethodPost, "/v1/bots", `{"id":"sorrel","group_id":"ops"}`},
				{http.MethodPatch, "/v1/bots/worker", `{"revision":"1","display_name":"W"}`},
				{http.MethodDelete, "/v1/bots/worker", ""},
			} {
				resp := doJSON(t, call.method, webBaseURL(srv)+call.path, call.body, auth)
				_ = resp.Body.Close()
				if resp.StatusCode != tc.want {
					t.Errorf("%s %s = %d, want %d", call.method, call.path, resp.StatusCode, tc.want)
				}
			}
		})
	}
}
