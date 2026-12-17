package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// The caps are read as each message arrives, so an operator's change reaches the next turn and no earlier one.
func TestWebhookReadsTheTurnBudgetAsEachRequestArrives(t *testing.T) {
	t.Parallel()
	current := turn.BudgetCaps{MaxToolCalls: 20}
	var seen []int
	h := mustNewWebhookWithStub(t, "secret", "ok").h
	h.cfg.DefaultBudget = func() turn.BudgetCaps { return current }
	h.cfg.StartTask = func(_ context.Context, req turn.Request) (*pb.TaskApprovalRecord, error) {
		seen = append(seen, req.Caps.MaxToolCalls)
		return nil, errors.New("stop here")
	}
	post := func() {
		r := httptest.NewRequest(http.MethodPost, "/webhook/x", strings.NewReader("hello"))
		r.Header.Set("Authorization", "Bearer secret")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	post()
	current = turn.BudgetCaps{MaxToolCalls: 5}
	post()
	if len(seen) != 2 || seen[0] != 20 || seen[1] != 5 {
		t.Fatalf("caps seen by successive turns = %v, want [20 5]", seen)
	}
}

func TestAnUnsetBudgetSourceMeansNoCaps(t *testing.T) {
	t.Parallel()
	var source turn.BudgetSource
	if got := source.Caps(); got != (turn.BudgetCaps{}) {
		t.Fatalf("nil source gave %+v", got)
	}
}
