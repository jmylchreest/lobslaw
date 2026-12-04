package gateway

import (
	"context"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestGitHubCommand(t *testing.T) {
	calls := 0
	h := &TelegramHandler{cfg: TelegramConfig{GitHub: func(_ context.Context, c *types.Claims, operation string, _ func(string)) (string, error) {
		calls++
		if c.UserID != "alice" || (operation != "status" && operation != "connect" && operation != "disconnect") {
			t.Fatal("wrong management request")
		}
		return "private result", nil
	}}, commands: NewCommandSet(fakeAuthz{allow: true}, discardLogger())}
	h.registerGitHubCommand()
	request := CommandRequest{Name: "github", Args: "connect", Shared: true, Claims: &types.Claims{UserID: "alice"}, Session: SessionRef{ChannelID: "1"}}
	if out := h.commands.Dispatch(t.Context(), request); !strings.Contains(out, "direct message") {
		t.Fatal(out)
	}
	if calls != 0 {
		t.Fatal("shared command accessed account")
	}
	request.Shared = false
	for _, args := range []string{"", "status", "connect", "disconnect"} {
		request.Args = args
		if out := h.commands.Dispatch(t.Context(), request); out != "private result" {
			t.Fatal(out)
		}
	}
	if calls != 4 {
		t.Fatal("private command unavailable")
	}
	for _, args := range []string{"unknown", "connect alice"} {
		request.Args = args
		_ = h.commands.Dispatch(t.Context(), request)
	}
	if calls != 4 {
		t.Fatal("invalid command reached management")
	}
	h.commands.authz = fakeAuthz{allow: false}
	request.Args = "connect"
	if out := h.commands.Dispatch(t.Context(), request); !strings.Contains(out, "not allowed") {
		t.Fatal(out)
	}
	if calls != 4 {
		t.Fatal("command bypassed policy")
	}
	disabled := &TelegramHandler{commands: NewCommandSet(fakeAuthz{allow: true}, discardLogger())}
	disabled.registerGitHubCommand()
	if disabled.commands.Has("github") {
		t.Fatal("disabled connector registered")
	}
}
