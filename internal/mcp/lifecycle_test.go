package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/tools"
)

type exchangeTransport struct {
	sent   chan Request
	frames chan []byte
}

func (tr *exchangeTransport) Send(ctx context.Context, frame []byte) error {
	var req Request
	if err := json.Unmarshal(frame, &req); err != nil {
		return err
	}
	select {
	case tr.sent <- req:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (tr *exchangeTransport) Recv(ctx context.Context) ([]byte, error) {
	select {
	case frame := <-tr.frames:
		return frame, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (tr *exchangeTransport) Close() error { return nil }

func TestConcurrentCallToolsKeepTheirResponses(t *testing.T) {
	tr := &exchangeTransport{sent: make(chan Request, 2), frames: make(chan []byte, 2)}
	c, err := NewClient(Config{Transport: tr})
	if err != nil {
		t.Fatal(err)
	}
	c.initialized = true
	var wg sync.WaitGroup
	for _, name := range []string{"first", "second"} {
		wg.Go(func() {
			res, err := c.CallTool(t.Context(), name, nil)
			if err != nil {
				t.Error(err)
				return
			}
			if len(res.Content) != 1 || res.Content[0].Text != name {
				t.Errorf("%s received %+v", name, res)
			}
		})
	}
	first := <-tr.sent
	pending := []Request{first}
	select {
	case second := <-tr.sent:
		t.Error("sent a second request before receiving the first response")
		pending = append(pending, second)
	case <-time.After(20 * time.Millisecond):
	}
	for i := range 2 {
		var req Request
		if i < len(pending) {
			req = pending[i]
		} else {
			req = <-tr.sent
		}
		var params CallToolParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			t.Fatal(err)
		}
		result := fmt.Sprintf(`{"content":[{"type":"text","text":%q}]}`, params.Name)
		frame, err := json.Marshal(Response{ID: req.ID, Result: json.RawMessage(result)})
		if err != nil {
			t.Fatal(err)
		}
		tr.frames <- frame
	}
	wg.Wait()
}

func TestCallToolSkipsLateAndIDLessFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := &exchangeTransport{sent: make(chan Request, 2), frames: make(chan []byte, 4)}
		c, err := NewClient(Config{Transport: tr})
		if err != nil {
			t.Fatal(err)
		}
		c.initialized = true
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := c.CallTool(ctx, "late", nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline: %v", err)
		}
		tr.frames <- []byte(`{"id":1,"error":{"code":-1,"message":"late failure"}}`)
		tr.frames <- []byte(`{"method":"notifications/tools/list_changed"}`)
		tr.frames <- []byte(`{"id":2,"result":{"content":[{"type":"text","text":"current"}]}}`)
		res, err := c.CallTool(t.Context(), "current", nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Content) != 1 || res.Content[0].Text != "current" {
			t.Fatalf("response: %+v", res)
		}
	})
}

func TestStdioCallToolHonoursCancellation(t *testing.T) {
	tr, err := NewStdioTransport(exec.Command("sh", "-c", `printf 'ready\n'; cat >/dev/null`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tr.Close() }()
	if _, err := tr.Recv(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	c, err := NewClient(Config{Transport: tr})
	if err != nil {
		t.Fatal(err)
	}
	c.initialized = true
	done := make(chan error, 1)
	go func() { _, err := c.CallTool(ctx, "hung", nil); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("CallTool: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("CallTool ignored its deadline")
	}
}

func TestStdioCloseBoundsUncooperativeServer(t *testing.T) {
	tr, err := NewStdioTransport(exec.Command("sh", "-c", `printf 'ready\n'; read -r line; exec sleep 60`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Recv(t.Context()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- tr.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		_ = tr.cmd.Process.Kill() // Reap the fixture even when Close is broken.
		<-done
		t.Fatal("Close waited for a server that ignores stdin EOF")
	}
	if tr.cmd.ProcessState == nil {
		t.Fatal("server was not reaped")
	}
}

const lifetimeServerScript = `while IFS= read -r frame; do
case "$frame" in
 *initialize*) printf '{"id":1,"result":{"serverInfo":{"name":"fixture"}}}\n' ;;
 *tools/list*) printf '{"id":2,"result":{"tools":[{"name":"ping"}]}}\n' ;;
 *) printf '{"id":3,"result":{"content":[{"type":"text","text":"pong"}]}}\n' ;;
esac
done`

func TestAddedServerSurvivesTurnCancellation(t *testing.T) {
	l := NewLoader(LoaderConfig{})
	defer func() { _ = l.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	if err := l.AddServer(ctx, "fixture", tools.MCPServerSpec{Command: "sh", Args: []string{"-c", lifetimeServerScript}}); err != nil {
		t.Fatal(err)
	}
	tr, ok := l.servers["fixture"].client.transport.(*StdioTransport)
	if !ok {
		t.Fatal("added server does not use stdio")
	}
	cancel()
	// Allow the operating system process cancellation watcher to run.
	time.Sleep(50 * time.Millisecond)
	res, err := l.Invoke(t.Context(), compute.SkillInvokeRequest{Name: "fixture.ping"})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Stdout) != "pong" {
		t.Fatalf("response: %s", res.Stdout)
	}
	if err := l.RemoveServer(t.Context(), "fixture"); err != nil {
		t.Fatal(err)
	}
	if tr.cmd.ProcessState == nil {
		t.Fatal("removed server was not reaped")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestSSEIdleBeyondEgressTimeoutKeepsPOSTTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer func() { _ = reader.Close() }()
		defer func() { _ = writer.Close() }()
		streamDone := make(chan struct{})
		defer close(streamDone)
		roundTrip := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet {
				go func() {
					select {
					case <-req.Context().Done():
						_ = writer.CloseWithError(req.Context().Err())
					case <-streamDone:
					}
				}()
				return &http.Response{StatusCode: http.StatusOK, Body: reader, Header: make(http.Header)}, nil
			}
			<-req.Context().Done()
			return nil, req.Context().Err()
		})
		client := &http.Client{Timeout: egress.DefaultTimeout, Transport: roundTrip}
		go func() { _, _ = io.WriteString(writer, "event: endpoint\ndata: /messages\n\n") }()
		tr, err := NewSSETransport(t.Context(), SSEConfig{Client: client, URL: "https://mcp.test/sse"})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tr.Close() }()
		time.Sleep(egress.DefaultTimeout + time.Second)
		synctest.Wait()
		go func() { _, _ = io.WriteString(writer, "event: message\ndata: alive\n\n") }()
		frame, err := tr.Recv(t.Context())
		if err != nil || string(frame) != "alive" {
			t.Fatalf("idle stream: %q, %v", frame, err)
		}
		start := time.Now()
		if err := tr.Send(t.Context(), []byte(`{}`)); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("POST timeout: %v", err)
		}
		if elapsed := time.Since(start); elapsed != egress.DefaultTimeout {
			t.Fatalf("POST timeout took %v", elapsed)
		}
		if client.Timeout != egress.DefaultTimeout {
			t.Fatal("shared client timeout changed")
		}
	})
}

func TestStdioCloseBoundsInheritedStderr(t *testing.T) {
	cmd := exec.Command("sh", "-c", `sleep 60 >&2 & echo $!; cat >/dev/null`)
	cmd.Stderr = io.Discard
	tr, err := NewStdioTransport(cmd)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := tr.Recv(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(frame)))
	if err != nil {
		t.Fatal(err)
	}
	descendant, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = descendant.Kill() }() // The fixture deliberately keeps its parent's stderr open.
	done := make(chan error, 1)
	go func() { done <- tr.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		_ = descendant.Kill() // Release the inherited pipe if WaitDelay is missing.
		<-done
		t.Fatal("Close waited for inherited stderr")
	}
}
