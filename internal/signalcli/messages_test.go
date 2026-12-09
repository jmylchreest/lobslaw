package signalcli

import (
	"testing"
)

// Each call is written as signal-cli's JSON-RPC names it: camelCase
// members, the recipient as a list where the command takes several.
func TestMessageCallsWriteSignalCLIsParameters(t *testing.T) {
	t.Parallel()
	c, f := newDaemonClient(t, func(f *fakeCLI, req fakeRequest) {
		switch req.Method {
		case methodSubscribeReceive:
			f.reply(req, `0`)
		case methodSend:
			f.reply(req, `{"timestamp":1765200000500,"results":[{"recipientAddress":{"uuid":"`+testACI+`"},"type":"SUCCESS"}]}`)
		default:
			f.reply(req, `{}`)
		}
	})
	ctx := t.Context()
	if err := c.Subscribe(ctx); err != nil {
		t.Fatal(err)
	}
	if ts, err := c.Send(ctx, testACI, "hello"); err != nil || ts != 1765200000500 {
		t.Fatalf("send = %d, %v", ts, err)
	}
	if err := c.SendTyping(ctx, testACI); err != nil {
		t.Fatal(err)
	}
	if err := c.SendReceipt(ctx, testACI, 1765200000000); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`{"jsonrpc":"2.0","id":1,"method":"subscribeReceive"}`,
		`{"jsonrpc":"2.0","id":2,"method":"send","params":{"recipient":["` + testACI + `"],"message":"hello"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"sendTyping","params":{"recipient":["` + testACI + `"]}}`,
		`{"jsonrpc":"2.0","id":4,"method":"sendReceipt","params":{"recipient":"` + testACI + `","targetTimestamp":[1765200000000],"type":"read"}}`,
	}
	got := f.rawLines()
	if len(got) != len(want) {
		t.Fatalf("wrote %d lines, want %d: %q", len(got), len(want), got)
	}
	for i := range want {
		if string(got[i]) != want[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i, got[i], want[i])
		}
	}
}

// A send signal-cli answers with a failure for its recipient did not
// reach them, and says so.
func TestSendReportsARecipientFailure(t *testing.T) {
	t.Parallel()
	c, _ := newDaemonClient(t, func(f *fakeCLI, req fakeRequest) {
		f.reply(req, `{"timestamp":1,"results":[{"recipientAddress":{"uuid":"`+testACI+`"},"type":"UNREGISTERED_FAILURE"}]}`)
	})
	if _, err := c.Send(t.Context(), testACI, "hello"); err == nil {
		t.Fatal("a send that failed for its recipient reported success")
	}
}

// Only an ACI or a number is ever written as a recipient, so nothing
// signal-cli would read as an option or a group id reaches it.
func TestMessageCallsRefuseAnythingButAnACIOrANumber(t *testing.T) {
	t.Parallel()
	c, f := newDaemonClient(t, answerVersion)
	ctx := t.Context()
	for _, r := range []string{"", "--help", "-a", "6D3C1A2B-0F4E-4C5D-9A8B-7C6D5E4F3A2B", "group.dGVzdA==", "447700900999", "+44 7700 900999"} {
		if _, err := c.Send(ctx, r, "hi"); err == nil {
			t.Errorf("Send to %q accepted", r)
		}
		if err := c.SendTyping(ctx, r); err == nil {
			t.Errorf("SendTyping to %q accepted", r)
		}
		if err := c.SendReceipt(ctx, r, 1); err == nil {
			t.Errorf("SendReceipt to %q accepted", r)
		}
	}
	if _, err := c.Send(ctx, testACI, ""); err == nil {
		t.Error("an empty message accepted")
	}
	if err := c.SendReceipt(ctx, testACI, 0); err == nil {
		t.Error("a receipt with no timestamp accepted")
	}
	if got := f.methods(); len(got) != 0 {
		t.Fatalf("stdin saw %q", got)
	}
}
