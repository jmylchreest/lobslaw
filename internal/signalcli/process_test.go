//go:build linux

package signalcli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/sandbox/sandboxtest"
)

// fakeEgressSocket stands in for smokescreen's Unix socket: it records
// each request head and accepts the tunnel.
func fakeEgressSocket(t *testing.T) (string, <-chan string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "egress")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "egress.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	heads := make(chan string, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				var head strings.Builder
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					head.WriteString(line)
					if line == "\r\n" {
						break
					}
				}
				heads <- head.String()
				_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
			}()
		}
	}()
	q := url.Values{"role": {"gateway/signal"}, "secret": {"s3cret"}}
	return "unix://" + path + "?" + q.Encode(), heads
}

// The supervisor runs a real child through ExecSpawner, as the node
// does. On Linux the child is confined: it writes its data directory and
// nothing else it can reach, has no route out, and its JVM-style CONNECT
// reaches the egress socket carrying the role's credentials.
func TestSupervisedProcessIsConfinedAndSpeaksJSONRPC(t *testing.T) {
	sandboxtest.RequireCapableUserNS(t)
	if cgoBuild {
		t.Skip("the proxy relay needs a CGO_ENABLED=0 binary, as released: CGO_ENABLED=0 go test -run TestSupervisedProcess ./internal/signalcli/")
	}
	root := t.TempDir()
	dataDir, err := PrepareDataDir(filepath.Join(root, "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	canary := filepath.Join(t.TempDir(), "canary")
	if err := os.WriteFile(canary, []byte("tool data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "canary-path"), []byte(canary), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "test-pid"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	proxyURL, heads := fakeEgressSocket(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Registered as the node does: signal-cli's own policy still grants
	// what no other policy may.
	install, err := ResolveInstall(self)
	if err != nil {
		t.Fatal(err)
	}
	protection, err := Protect(install, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer protection.Release()
	spawn, err := ExecSpawner(SpawnConfig{Install: install, DataDir: dataDir, ProxyURL: proxyURL, Protection: protection, Log: discard})
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSupervisor(SupervisorConfig{DataDir: dataDir, Account: testAccount, Spawn: spawn, Log: discard})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != context.Canceled {
			t.Errorf("Run = %v", err)
		}
	}()

	deadline := time.Now().Add(30 * time.Second)
	for !s.Healthy() {
		if time.Now().After(deadline) {
			t.Fatal("child never answered its health probe")
		}
		time.Sleep(50 * time.Millisecond)
	}
	c := s.Client()
	if err := c.Call(ctx, methodSubscribeReceive, nil, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case env := <-c.Events():
		if env.DataMessage == nil || env.DataMessage.Message != "from the fake" {
			t.Fatalf("envelope %+v", env)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no envelope")
	}

	raw, err := os.ReadFile(filepath.Join(dataDir, "observation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var obs fakeObservation
	if err := json.Unmarshal(raw, &obs); err != nil {
		t.Fatal(err)
	}
	if !obs.DataDirWrite {
		t.Error("child could not write its data directory")
	}
	checkChildEnv(t, obs.Env)
	if obs.CanaryRead {
		t.Error("child read a file outside its grants")
	}
	if obs.DirectDial {
		t.Error("child reached the network directly")
	}
	checkChildProc(t, obs, self)
	if obs.ProxyResponse != "HTTP/1.1 200 Connection established" {
		t.Errorf("CONNECT through the JVM proxy options: %q %s", obs.ProxyResponse, obs.ProxyErr)
	}
	select {
	case head := <-heads:
		if !strings.HasPrefix(head, "CONNECT chat.signal.org:443 ") || !strings.Contains(head, "\r\nProxy-Authorization: "+proxyAuthorizationForTest+"\r\n") {
			t.Errorf("egress socket saw\n%q", head)
		}
	default:
		t.Error("nothing reached the egress socket")
	}
}

// checkChildProc wants a /proc of the child's own: its executable
// resolves, as Java's launcher needs, and no other process shows through.
func checkChildProc(t *testing.T, obs fakeObservation, self string) {
	t.Helper()
	if obs.Executable != self {
		t.Errorf("/proc/self/exe = %q, want %q", obs.Executable, self)
	}
	if obs.SawHostProcess {
		t.Error("child's /proc shows the host's processes")
	}
	if obs.ReadEnviron {
		t.Error("child read another process's environment")
	}
}

// checkChildEnv refuses the node's own variables and any proxy variable:
// the relay holds the role's secret, and a JVM has no use for it.
func checkChildEnv(t *testing.T, env []string) {
	t.Helper()
	for _, kv := range env {
		if strings.HasPrefix(kv, "LOBSLAW_") && !strings.HasPrefix(kv, "LOBSLAW_SANDBOX") ||
			strings.Contains(kv, "s3cret") || strings.Contains(strings.ToLower(kv), "_proxy=") {
			t.Errorf("child environment carries %s", kv)
		}
	}
}

// base64("gateway/signal:s3cret"), what the relay must add.
const proxyAuthorizationForTest = "Basic Z2F0ZXdheS9zaWduYWw6czNjcmV0"
