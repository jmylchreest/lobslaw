package signalcli

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

const testLinkURI = "sgnl://linkdevice?uuid=Zm9vYmFy&pub_key=QmFzZTY0S2V5"

func linkingFake(uri string) func(*fakeCLI, fakeRequest) {
	return func(f *fakeCLI, req fakeRequest) {
		switch req.Method {
		case methodStartLink:
			b, _ := json.Marshal(map[string]string{"deviceLinkUri": uri})
			f.reply(req, string(b))
		case methodFinishLink:
			var p struct {
				DeviceLinkURI string `json:"deviceLinkUri"`
				DeviceName    string `json:"deviceName"`
			}
			if json.Unmarshal(req.Params, &p) != nil || p.DeviceLinkURI != uri || p.DeviceName != "lobslaw" {
				f.write(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"error":{"code":-32602,"message":"bad params"}}`)
				return
			}
			f.reply(req, `{"number":"`+testAccount+`","aci":"`+testACI+`"}`)
		}
	}
}

func TestLinkShowsTheURIAndReportsTheLinkedNumber(t *testing.T) {
	t.Parallel()
	sp := &fakeSpawner{next: func() *fakeCLI { return newFakeCLI(linkingFake(testLinkURI)) }}
	var shown string
	linked, err := Link(t.Context(), sp.spawn, "/data/signal", "lobslaw", testAccount, discard, func(uri string) { shown = uri })
	if err != nil {
		t.Fatal(err)
	}
	if shown != testLinkURI {
		t.Fatalf("showed %q", shown)
	}
	if linked.Number != testAccount || linked.ACI != testACI {
		t.Fatalf("linked %+v", linked)
	}
	if !slices.Equal(sp.args[0], LinkArgs("/data/signal")) {
		t.Fatalf("args %q", sp.args[0])
	}
	f := sp.fake(0)
	<-f.exited
	if got := f.methods(); !slices.Equal(got, []string{methodStartLink, methodFinishLink}) {
		t.Fatalf("stdin saw %q", got)
	}
}

// The URI is printed to a terminal and drawn as a QR code, so anything
// but the shape signal-cli issues is refused before it is shown.
func TestLinkRefusesAnythingButADeviceLinkURI(t *testing.T) {
	t.Parallel()
	for _, uri := range []string{
		"https://example.com/phish",
		"sgnl://linkdevice?uuid=x\x1b]0;owned\x07",
		"sgnl://linkdevice?uuid=x pub_key=y",
		"sgnl://linkdevice?" + string(make([]byte, maxLinkURILen)),
	} {
		sp := &fakeSpawner{next: func() *fakeCLI { return newFakeCLI(linkingFake(uri)) }}
		shown := false
		if _, err := Link(t.Context(), sp.spawn, "/d", "lobslaw", "", discard, func(string) { shown = true }); err == nil || shown {
			t.Errorf("uri %q: err=%v shown=%v", uri, err, shown)
		}
	}
}

func TestFinishLinkRefusesABadDeviceName(t *testing.T) {
	t.Parallel()
	f := newFakeCLI(linkingFake(testLinkURI))
	child := f.start()
	c := NewLinkClient(child.Stdout, child.Stdin, discard)
	defer func() { _ = child.Stdin.Close(); <-c.Done() }()
	for _, name := range []string{"", "evil\u202ename", "line\nbreak", string(make([]byte, maxDeviceNameLen+1))} {
		if _, err := c.FinishLink(context.Background(), testLinkURI, name); err == nil {
			t.Errorf("device name %q accepted", name)
		}
	}
	if len(f.methods()) != 0 {
		t.Fatal("a refused name still reached signal-cli")
	}
}

// Anyone who sees the code can scan it first. A link that ends on any
// number but the channel's account is reported as wrong, not adopted.
func TestLinkRefusesAnotherAccount(t *testing.T) {
	t.Parallel()
	sp := &fakeSpawner{next: func() *fakeCLI { return newFakeCLI(linkingFake(testLinkURI)) }}
	_, err := Link(t.Context(), sp.spawn, "/d", "lobslaw", "+447700900999", discard, func(string) {})
	if !errors.Is(err, ErrWrongAccount) || !strings.Contains(err.Error(), "Linked devices") {
		t.Fatalf("err = %v, want the wrong account reported with how to unlink it", err)
	}
}

// A link cut short after the code was shown may still have been accepted
// on the phone; the error says where to look.
func TestInterruptedLinkSaysToCheckThePhone(t *testing.T) {
	t.Parallel()
	sp := &fakeSpawner{next: func() *fakeCLI {
		return newFakeCLI(func(f *fakeCLI, req fakeRequest) {
			if req.Method == methodStartLink {
				linkingFake(testLinkURI)(f, req)
			} // finishLink: no answer until ctx ends
		})
	}}
	ctx, cancel := context.WithCancel(t.Context())
	_, err := Link(ctx, sp.spawn, "/d", "lobslaw", testAccount, discard, func(string) { cancel() })
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "Linked devices") {
		t.Fatalf("err = %v, want the interruption with where to check", err)
	}
}
