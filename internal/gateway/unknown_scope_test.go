package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUnknownUserRejectionScopes(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"denied", "deny", "none", "reject"} {
		for _, scope := range []string{word, " \t" + strings.ToUpper(word) + "\n"} {
			t.Run(scope, func(t *testing.T) {
				t.Parallel()
				runner := &captureRunner{}
				h, err := NewTelegramHandler(TelegramConfig{BotToken: "token", WebhookSecret: tgTestSecret, UnknownUserScope: scope}, runner)
				if err != nil {
					t.Fatal(err)
				}
				for _, from := range []*tgUser{nil, {ID: 999}} {
					if _, ok := h.resolveScope(from); ok {
						t.Fatal("unmapped Telegram user admitted")
					}
				}
				update := `{"update_id":1,"message":{"message_id":1,"from":{"id":999},"chat":{"id":999,"type":"private"},"text":"hello"}}`
				if rec := postUpdate(t, h, tgTestSecret, update); rec.Code != http.StatusOK {
					t.Fatalf("Telegram acknowledgement: %d", rec.Code)
				}
				if runner.lastRequest().Message != "" {
					t.Fatal("unmapped Telegram user started a turn")
				}
				srv := NewServer(RESTConfig{DefaultScope: scope, JWTValidator: webAuthValidator(t)}, runner)
				for _, token := range []string{"", "Bearer invalid"} {
					req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"hello"}`))
					req.Header.Set("Authorization", token)
					w := httptest.NewRecorder()
					srv.handleMessages(w, req)
					if w.Code != http.StatusUnauthorized {
						t.Fatalf("anonymous REST status: %d", w.Code)
					}
				}
				req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"hello"}`))
				req.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice", nil))
				if claims, err := srv.authenticate(req, false); err != nil || claims.UserID != "alice" {
					t.Fatalf("authenticated REST claims=%v err=%v", claims, err)
				}
			})
		}
	}
}
