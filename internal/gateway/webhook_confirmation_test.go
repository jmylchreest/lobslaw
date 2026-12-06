package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

type webhookConfirmationRunner struct{ turn.Runner }

func (webhookConfirmationRunner) Run(context.Context, turn.Request) (*turn.Response, error) {
	return &turn.Response{NeedsConfirmation: true, ConfirmationReason: "budget exceeded on tool_calls"}, nil
}

func TestWebhookBudgetConfirmationUnavailable(t *testing.T) {
	t.Parallel()
	h, err := NewWebhookHandler(WebhookConfig{Name: "budget", SharedSecret: "secret"}, webhookConfirmationRunner{})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, h.PathPrefix(), strings.NewReader("work"))
	r.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "confirmation_unavailable") || !strings.Contains(w.Body.String(), "cannot resume") || !strings.Contains(w.Body.String(), "budget exceeded on tool_calls") {
		t.Fatalf("silent budget pause: %d %s", w.Code, w.Body)
	}
}
