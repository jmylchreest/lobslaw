//go:build linux

package sandbox

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestEgressSocketProxyFindsTheIssuedURL(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		env  []string
		want string
	}{
		"https first":   {[]string{"HTTP_PROXY=unix:///b.sock?role=r", "HTTPS_PROXY=unix:///a.sock?role=r"}, "/a.sock"},
		"lower case":    {[]string{"https_proxy=unix:///a.sock?role=r"}, "/a.sock"},
		"tcp proxy":     {[]string{"HTTPS_PROXY=http://127.0.0.1:1"}, ""},
		"relative path": {[]string{"HTTPS_PROXY=unix://a.sock"}, ""},
		"none":          {[]string{"PATH=/bin"}, ""},
	}
	for name, tc := range cases {
		got := ""
		if u, ok := egressSocketProxy(tc.env); ok {
			got = u.Path
		}
		if got != tc.want {
			t.Errorf("%s: socket = %q, want %q", name, got, tc.want)
		}
	}
}

// Every proxy variable points at the relay, whatever case the parent
// used, and nothing else in the environment changes.
func TestWithProxyEnvReplacesEveryProxyVariable(t *testing.T) {
	t.Parallel()
	env := []string{"PATH=/bin", "HTTPS_PROXY=unix:///s", "http_proxy=unix:///s", "NO_PROXY=example.com", "NODE_USE_ENV_PROXY=0", "HOME=/tmp"}
	got := withProxyEnv(env, "http://r:s@127.0.0.1:9")
	want := []string{
		"PATH=/bin", "HOME=/tmp",
		"HTTPS_PROXY=http://r:s@127.0.0.1:9", "https_proxy=http://r:s@127.0.0.1:9",
		"HTTP_PROXY=http://r:s@127.0.0.1:9", "http_proxy=http://r:s@127.0.0.1:9",
		"NO_PROXY=", "no_proxy=", "NODE_USE_ENV_PROXY=1",
	}
	if !slices.Equal(got, want) {
		t.Errorf("env =\n%q\nwant\n%q", got, want)
	}
	if env[1] != "HTTPS_PROXY=unix:///s" {
		t.Error("the caller's slice was modified")
	}
}

// unixEcho serves a socket that echoes until the client half-closes.
func unixEcho(t testing.TB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "echo.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return path
}

// startTestRelay serves the relay loop unconfined, so the test process
// keeps its own rights.
func startTestRelay(t testing.TB, socket string) (string, func()) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = serveRelay(ln, socket, "")
	}()
	return ln.Addr().String(), func() { _ = ln.Close(); <-stopped }
}

func roundTrip(t testing.TB, addr string, payload []byte) []byte {
	t.Helper()
	c, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write(payload); err != nil {
		t.Fatal(err)
	}
	// The half-close has to cross the relay, or the echo never ends.
	if err := c.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRelayCopiesBothWaysAndPassesHalfClose(t *testing.T) {
	addr, stop := startTestRelay(t, unixEcho(t))
	payload := bytes.Repeat([]byte("relay "), 1<<14)
	for range 4 {
		if got := roundTrip(t, addr, payload); !bytes.Equal(got, payload) {
			t.Fatalf("echo through the relay returned %d bytes, want %d", len(got), len(payload))
		}
	}
	stop()
	var leaks bytes.Buffer
	if err := pprof.Lookup("goroutineleak").WriteTo(&leaks, 1); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(leaks.String(), "relayConn") {
		t.Errorf("relay goroutines leaked:\n%s", leaks.String())
	}
}

func TestRunRelayRefusesARelativeSocket(t *testing.T) {
	t.Parallel()
	if _, err := listenConfined([]string{"egress.sock"}); err == nil {
		t.Error("a relative socket path was accepted")
	}
}

// Per-connection cost of the relay: accept, dial the socket, copy a
// small request and reply both ways.
func BenchmarkRelayConnection(b *testing.B) {
	addr, stop := startTestRelay(b, unixEcho(b))
	defer stop()
	payload := []byte("CONNECT example.com:443 HTTP/1.1\r\n\r\n")
	b.ReportAllocs()
	for b.Loop() {
		roundTrip(b, addr, payload)
	}
}

// A host that refuses pidfd_open, whether a seccomp profile's EPERM or an
// ENOSYS that may not mean an old kernel, still starts the relay, which
// then exits once its tool has gone. Not parallel: it replaces
// package-level seams.
func TestRelayFallsBackToReparentingWhenPidfdIsRefused(t *testing.T) {
	restore := func(open func(int, int) (int, error), getppid func() int, exit func(), poll time.Duration) {
		pidfdOpen, relayGetppid, relayExit, reparentPoll = open, getppid, exit, poll
	}
	t.Cleanup(func() { restore(unix.PidfdOpen, os.Getppid, func() { os.Exit(0) }, time.Second) })
	for _, refusal := range []unix.Errno{unix.EPERM, unix.ENOSYS} {
		t.Run(refusal.Error(), func(t *testing.T) {
			ppid := os.Getppid()
			var polls atomic.Int32
			exited := make(chan struct{})
			restore(
				func(int, int) (int, error) { return -1, refusal },
				func() int {
					if polls.Add(1) > 2 {
						return ppid + 1 // reparented; not 1, which may be ppid in a container
					}
					return ppid
				},
				func() { close(exited) },
				time.Millisecond,
			)
			if err := exitWithParent(); err != nil {
				t.Fatalf("exitWithParent with pidfd_open refused = %v, want the polling fallback", err)
			}
			select {
			case <-exited:
			case <-time.After(5 * time.Second):
				t.Fatal("the relay did not exit after its parent was gone")
			}
			if n := polls.Load(); n < 3 {
				t.Errorf("exited after %d polls, want it to wait for the parent to change", n)
			}
		})
	}
}

// unixServer runs handle for every connection to a fresh Unix socket and
// counts the connections.
func unixServer(t testing.TB, handle func(net.Conn)) (string, *atomic.Int32) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "up.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var conns atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			go func() {
				defer func() { _ = c.Close() }()
				handle(c)
			}()
		}
	}()
	return path, &conns
}

func echoOnce(t *testing.T, c net.Conn, msg string, wait time.Duration) error {
	t.Helper()
	if _, err := c.Write([]byte(msg)); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, len(msg))
	_, err := io.ReadFull(c, buf)
	if err == nil && string(buf) != msg {
		t.Fatalf("echo = %q, want %q", buf, msg)
	}
	return err
}

// Not parallel: these replace the package-level relay bounds.
func TestRelayCapsConnectionsAndAdmitsMoreAsTheyClose(t *testing.T) {
	defer func(n int) { relayMaxConns = n }(relayMaxConns)
	relayMaxConns = 1
	socket, upstream := unixServer(t, func(c net.Conn) { _, _ = io.Copy(c, c) })
	addr, stop := startTestRelay(t, socket)
	defer stop()

	first, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := echoOnce(t, first, "a", 5*time.Second); err != nil {
		t.Fatalf("first connection: %v", err)
	}
	second, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	if err := echoOnce(t, second, "b", 200*time.Millisecond); err == nil {
		t.Fatal("a second connection was relayed past a cap of one")
	}
	if n := upstream.Load(); n != 1 {
		t.Fatalf("upstream connections at the cap = %d, want 1", n)
	}

	_ = first.Close()
	_ = second.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1)
	if _, err := io.ReadFull(second, buf); err != nil || string(buf) != "b" {
		t.Fatalf("after the first closed, the second got %q, %v; want its echo", buf, err)
	}
	_ = second.Close()
}

func TestRelayClosesOnlyConnectionsIdleBothWays(t *testing.T) {
	defer func(d time.Duration) { relayIdleTimeout = d }(relayIdleTimeout)
	relayIdleTimeout = 100 * time.Millisecond
	// The upstream streams a byte every 30ms while the client sends nothing,
	// then answers one more request on the same connection.
	socket, _ := unixServer(t, func(c net.Conn) {
		var b [1]byte
		if _, err := c.Read(b[:]); err != nil || b[0] != 's' {
			return // idle client: say nothing either
		}
		for range 15 {
			if _, err := c.Write([]byte{'.'}); err != nil {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		if _, err := c.Read(b[:]); err == nil {
			_, _ = c.Write(b[:])
		}
	})
	addr, stop := startTestRelay(t, socket)
	defer stop()

	streaming, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = streaming.Close() }()
	if _, err := streaming.Write([]byte{'s'}); err != nil {
		t.Fatal(err)
	}
	_ = streaming.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, 15)
	if _, err := io.ReadFull(streaming, got); err != nil {
		t.Fatalf("a one-way stream was cut off after %q: %v", got, err)
	}
	// The client's own direction was quiet throughout, but must still work.
	if err := echoOnce(t, streaming, "e", 5*time.Second); err != nil {
		t.Fatalf("the client could not send after a long one-way stream: %v", err)
	}

	idle, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idle.Close() }()
	start := time.Now()
	_ = idle.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := idle.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("an idle connection read %d bytes, %v; want the relay to close it", n, err)
	}
	if waited := time.Since(start); waited < relayIdleTimeout {
		t.Errorf("closed after %v, before the idle timeout of %v", waited, relayIdleTimeout)
	}
}

// A peer that stops consuming leaves a copy blocked in a write, not a
// read. The idle limit still has to free that connection's slot. Not
// parallel: it replaces the package-level relay bounds.
func TestRelayFreesASlotHeldByAPeerThatStopsReading(t *testing.T) {
	defer func(n int, d time.Duration) { relayMaxConns, relayIdleTimeout = n, d }(relayMaxConns, relayIdleTimeout)
	relayMaxConns, relayIdleTimeout = 1, 100*time.Millisecond
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	// 'x' first: never read again. Anything else: echo.
	socket, _ := unixServer(t, func(c net.Conn) {
		var b [1]byte
		if _, err := c.Read(b[:]); err != nil {
			return
		}
		if b[0] == 'x' {
			<-done
			return
		}
		if _, err := c.Write(b[:]); err == nil {
			_, _ = io.Copy(c, c)
		}
	})
	addr, stop := startTestRelay(t, socket)
	// A relay still stuck in a write never stops; fail rather than hang.
	defer func() {
		stopped := make(chan struct{})
		go func() { stop(); close(stopped) }()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("the relay did not stop: a connection is still stuck in a write")
		}
	}()

	stalled, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stalled.Close() }()
	go func() {
		chunk := bytes.Repeat([]byte{'x'}, 64<<10)
		for {
			if _, err := stalled.Write(chunk); err != nil {
				return
			}
		}
	}()

	next, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = next.Close() }()
	if err := echoOnce(t, next, "b", 5*time.Second); err != nil {
		t.Fatalf("a slot held by a stalled peer was never freed: %v", err)
	}
}
