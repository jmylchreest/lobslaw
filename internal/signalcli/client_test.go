package signalcli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestCallMatchesRepliesByIDOutOfOrder(t *testing.T) {
	t.Parallel()
	held := make(chan fakeRequest, 2)
	c, f := newDaemonClient(t, func(f *fakeCLI, req fakeRequest) {
		held <- req
		if len(held) == 2 {
			// signal-cli runs each request on its own thread, so replies
			// can come back in any order.
			first, second := <-held, <-held
			f.reply(second, `{"timestamp":2}`)
			f.reply(first, `{"timestamp":1}`)
		}
	})
	type result struct {
		ts  int64
		err error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			var out struct {
				Timestamp int64 `json:"timestamp"`
			}
			err := c.Call(t.Context(), methodSend, map[string]any{"recipient": "+447700900999", "message": "hi"}, &out)
			results <- result{out.Timestamp, err}
		}()
	}
	seen := map[int64]bool{}
	for range 2 {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		seen[r.ts] = true
	}
	if !seen[1] || !seen[2] {
		t.Fatalf("results %v; each call should get its own reply", seen)
	}
	for _, line := range f.rawLines() {
		if strings.ContainsRune(string(line), '\n') || !strings.HasPrefix(string(line), `{"jsonrpc":"2.0","id":`) {
			t.Errorf("request not one JSON-RPC object on one line: %s", line)
		}
	}
}

// A method outside the set is refused before a byte is written, so a
// disallowed method can never reach signal-cli's stdin.
func TestMethodsOutsideTheAllowlistNeverReachStdin(t *testing.T) {
	t.Parallel()
	c, f := newDaemonClient(t, answerVersion)
	for _, m := range []string{"startLink", "finishLink", "addDevice", "removeDevice", "updateAccount", "register", "unregister", "listIdentities", "trust", "subscribeCallEvents", "", "SEND"} {
		if err := c.Call(t.Context(), m, nil, nil); !errors.Is(err, ErrMethodNotAllowed) {
			t.Errorf("daemon client %q: err = %v, want ErrMethodNotAllowed", m, err)
		}
	}
	if err := c.Call(t.Context(), methodVersion, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.methods(); len(got) != 1 || got[0] != methodVersion {
		t.Fatalf("stdin saw %q; only the allowed call should have been written", got)
	}

	lf := newFakeCLI(answerVersion)
	child := lf.start()
	lc := NewLinkClient(child.Stdout, child.Stdin, discard)
	defer func() { _ = child.Stdin.Close(); <-lc.Done() }()
	for _, m := range []string{methodSend, methodSubscribeReceive, methodSendTyping, methodSendReceipt, methodVersion} {
		if err := lc.Call(t.Context(), m, nil, nil); !errors.Is(err, ErrMethodNotAllowed) {
			t.Errorf("link client %q: err = %v, want ErrMethodNotAllowed", m, err)
		}
	}
	if got := lf.methods(); len(got) != 0 {
		t.Fatalf("link client wrote %q", got)
	}
}

// Params are always one object, so a call can never be written as a
// batch or as positional arguments.
func TestParamsMustBeAnObject(t *testing.T) {
	t.Parallel()
	c, f := newDaemonClient(t, answerVersion)
	for _, p := range []any{[]any{map[string]any{"method": "addDevice"}}, "x", 7, json.RawMessage(`[1]`)} {
		if err := c.Call(t.Context(), methodSend, p, nil); err == nil {
			t.Errorf("params %v accepted", p)
		}
	}
	if got := f.methods(); len(got) != 0 {
		t.Fatalf("stdin saw %q", got)
	}
}

// Frames that are not a well-formed reply to a pending call are dropped
// and counted, and the client keeps working.
func TestBadFramesAreDroppedAndCounted(t *testing.T) {
	t.Parallel()
	var bad []string
	cases := []struct {
		name, frame string
		malformed   bool
	}{
		{"not json", `hello`, true},
		{"batch", `[{"jsonrpc":"2.0","id":1,"result":{}}]`, true},
		{"unknown member", `{"jsonrpc":"2.0","id":1,"result":{},"extra":1}`, true},
		{"wrong version", `{"jsonrpc":"1.0","id":1,"result":{}}`, true},
		{"string id", `{"jsonrpc":"2.0","id":"1","result":{}}`, true},
		{"fractional id", `{"jsonrpc":"2.0","id":1.5,"result":{}}`, true},
		{"result and error", `{"jsonrpc":"2.0","id":1,"result":{},"error":{"code":1,"message":"x"}}`, true},
		{"neither", `{"jsonrpc":"2.0","id":1}`, true},
		{"trailing data", `{"jsonrpc":"2.0","id":1,"result":{}} {}`, true},
		{"no method no id", `{"jsonrpc":"2.0"}`, true},
		{"request from child", `{"jsonrpc":"2.0","id":5,"method":"send","params":{}}`, false},
		{"unknown notification", `{"jsonrpc":"2.0","method":"callEvent","params":{}}`, false},
	}
	for _, tc := range cases {
		bad = append(bad, tc.frame)
	}
	c, _ := newDaemonClient(t, func(f *fakeCLI, req fakeRequest) {
		for _, line := range bad {
			f.write(line)
		}
		f.reply(req, `{"version":"0.14.11"}`)
	})
	if err := c.Call(t.Context(), methodVersion, nil, nil); err != nil {
		t.Fatalf("a good reply after bad frames failed: %v", err)
	}
	var malformed, unexpected uint64
	for _, tc := range cases {
		if tc.malformed {
			malformed++
		} else {
			unexpected++
		}
	}
	st := c.Stats()
	if st.Malformed != malformed || st.Unexpected != unexpected {
		t.Fatalf("stats %+v, want %d malformed and %d unexpected", st, malformed, unexpected)
	}
}

func TestReplyToNoPendingCallIsDropped(t *testing.T) {
	t.Parallel()
	c, _ := newDaemonClient(t, func(f *fakeCLI, req fakeRequest) {
		f.write(`{"jsonrpc":"2.0","id":999,"result":{"version":"forged"}}`)
		f.reply(req, `{"version":"0.14.11"}`)
	})
	var out struct{ Version string }
	if err := c.Call(t.Context(), methodVersion, nil, &out); err != nil {
		t.Fatal(err)
	}
	if out.Version != "0.14.11" {
		t.Fatalf("version %q: the call took a reply that was not its own", out.Version)
	}
	if st := c.Stats(); st.Unmatched != 1 {
		t.Fatalf("stats %+v, want 1 unmatched", st)
	}
}

// An oversized line is skipped to its newline without buffering it, and
// the frame after it is read normally.
func TestOversizedFrameIsSkipped(t *testing.T) {
	t.Parallel()
	huge := `{"jsonrpc":"2.0","method":"receive","params":{"pad":"` + strings.Repeat("a", 3*MaxFrameBytes) + `"}}`
	c, _ := newDaemonClient(t, func(f *fakeCLI, req fakeRequest) {
		f.write(huge)
		f.reply(req, `{"version":"0.14.11"}`)
	})
	if err := c.Call(t.Context(), methodVersion, nil, nil); err != nil {
		t.Fatal(err)
	}
	if st := c.Stats(); st.Oversized != 1 || st.Malformed != 0 {
		t.Fatalf("stats %+v, want exactly 1 oversized", st)
	}
}

func TestRPCErrorIsReturned(t *testing.T) {
	t.Parallel()
	c, _ := newDaemonClient(t, func(f *fakeCLI, req fakeRequest) {
		f.write(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"error":{"code":-5,"message":"rate limited"}}`)
	})
	var rpcErr *RPCError
	if err := c.Call(t.Context(), methodSend, map[string]any{}, nil); !errors.As(err, &rpcErr) || rpcErr.Code != -5 {
		t.Fatalf("err = %v, want the RPC error", err)
	}
}

func TestReceivedEnvelopesAreValidatedBeforeDelivery(t *testing.T) {
	t.Parallel()
	frames := []string{
		receiveFrame(testAccount, textEnvelope("hello")),
		// Not ours.
		receiveFrame("+447700900000", textEnvelope("other account")),
		// on-start shape: params is the result itself, which manual mode never sends.
		`{"jsonrpc":"2.0","method":"receive","params":{"account":"` + testAccount + `","envelope":` + textEnvelope("x") + `}}`,
		// No ACI to attribute it to.
		receiveFrame(testAccount, `{"sourceNumber":"+447700900999","timestamp":1}`),
		// Undecryptable.
		`{"jsonrpc":"2.0","method":"receive","params":{"subscription":0,"result":{"account":"` + testAccount + `","envelope":{"sourceUuid":"` + testACI + `","timestamp":1},"exception":{"message":"no session"}}}}`,
		receiveFrame(testAccount, textEnvelope("second")),
	}
	c, _ := newDaemonClient(t, func(f *fakeCLI, req fakeRequest) {
		f.reply(req, `0`)
		for _, fr := range frames {
			f.write(fr)
		}
	})
	if err := c.Call(t.Context(), methodSubscribeReceive, nil, nil); err != nil {
		t.Fatal(err)
	}
	var got []string
	for range 2 {
		select {
		case env := <-c.Events():
			if env.SourceUUID != testACI || env.DataMessage == nil {
				t.Fatalf("envelope %+v", env)
			}
			got = append(got, env.DataMessage.Message)
		case <-time.After(5 * time.Second):
			t.Fatal("no envelope delivered")
		}
	}
	if got[0] != "hello" || got[1] != "second" {
		t.Fatalf("delivered %q", got)
	}
	if st := c.Stats(); st.Malformed != 3 || st.Unexpected != 1 {
		t.Fatalf("stats %+v, want 3 malformed and 1 unexpected", st)
	}
}

// When the child's output ends, calls in flight and later calls fail,
// and Events closes; nothing waits forever.
func TestOutputEndingFailsPendingCalls(t *testing.T) {
	t.Parallel()
	c, f := newDaemonClient(t, func(f *fakeCLI, _ fakeRequest) {
		f.write(`{"jsonrpc":"2.0","id":1,"res`) // cut short by the exit
		f.exit()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := c.Call(ctx, methodVersion, nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v, want ErrClosed", err)
	}
	if _, open := <-c.Events(); open {
		t.Fatal("Events still open")
	}
	if err := c.Call(ctx, methodVersion, nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("later call err = %v, want ErrClosed", err)
	}
	_ = f
	if st := c.Stats(); st.Malformed != 1 {
		t.Fatalf("stats %+v: a truncated last frame should count as malformed", st)
	}
}

func TestCallHonoursItsContext(t *testing.T) {
	t.Parallel()
	c, _ := newDaemonClient(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if err := c.Call(ctx, methodVersion, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}
}

// A child that stops reading its input fills the pipe. Calls queued
// behind the blocked write still return when their context ends.
func TestCallHonoursItsContextWhileStdinIsBlocked(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFakeCLI(nil)
		f.readLimit = 1
		child := f.start()
		c := newClient(child.Stdout, child.Stdin, daemonMethods, testAccount, discard)
		defer func() {
			f.kill()
			<-c.Done()
		}()
		for i := range 3 {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			start := time.Now()
			err := c.Call(ctx, methodSend, map[string]string{"message": "hi"}, nil)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("call %d: err = %v, want the deadline", i, err)
			}
			if waited := time.Since(start); waited != 100*time.Millisecond {
				t.Fatalf("call %d returned after %s, not at its deadline", i, waited)
			}
		}
	})
}

// A received envelope carries when it was read from signal-cli, so a
// consumer can count the time it then spent waiting in Events.
func TestReceivedEnvelopesCarryWhenTheyWereRead(t *testing.T) {
	t.Parallel()
	c, f := newDaemonClient(t, nil)
	before := time.Now()
	f.write(receiveFrame(testAccount, textEnvelope("hello")))
	env := <-c.Events()
	if env.Received.Before(before) || env.Received.After(time.Now()) {
		t.Fatalf("Received = %v, want the time it was read", env.Received)
	}
}
