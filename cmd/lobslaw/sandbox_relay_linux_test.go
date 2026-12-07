//go:build linux

package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/sandbox/sandboxtest"
)

const (
	relayRole      = "skill/relay-test"
	relayOtherRole = "skill/relay-other"
)

// relayFixture is an egress proxy on a Unix socket and an upstream on
// this host's own address, which an isolated namespace cannot route to.
type relayFixture struct {
	socket, proxyURL string
	allowed, denied  string // http URLs
	allowedTLS       string // https URL, reached by CONNECT
}

func hostAddress(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil && !ip.IP.IsLoopback() {
			return ip.IP.String()
		}
	}
	t.Skip("no non-loopback IPv4 address to serve the allowed host on")
	return ""
}

func serveOn(t *testing.T, addr string, tls bool) string {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(addr, "0"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("reached"))
	}))
	srv.Listener = ln
	if tls {
		srv.StartTLS()
	} else {
		srv.Start()
	}
	t.Cleanup(srv.Close)
	return srv.URL
}

func newRelayFixture(t *testing.T) relayFixture {
	t.Helper()
	host := hostAddress(t)
	socket := filepath.Join(t.TempDir(), "egress.sock")
	prov, err := egress.NewSmokescreenProvider(egress.SmokescreenConfig{
		ACL:                egress.Rules{Roles: map[string][]string{relayRole: {host}, relayOtherRole: {host}}},
		AllowPrivateRanges: true,
		AllowRanges:        []string{host + "/32", "127.0.0.0/8"},
		UDSPath:            socket,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prov.Stop(context.Background()) })
	return relayFixture{
		socket:     socket,
		proxyURL:   prov.SubprocessUDSProxyURL(relayRole),
		allowed:    serveOn(t, host, false),
		allowedTLS: serveOn(t, host, true),
		// Loopback is outside the role's ACL.
		denied: serveOn(t, "127.0.0.1", false),
	}
}

func isolatedPolicy(pid bool) *sandbox.Policy {
	return &sandbox.Policy{
		Namespaces:    sandbox.NamespaceSet{User: true, PID: pid, Network: true},
		NetworkFilter: true,
		NoNewPrivs:    true,
		Seccomp:       sandbox.DefaultSeccompPolicy,
	}
}

// runIsolated runs script under p with the issued proxy environment.
func runIsolated(t *testing.T, bin string, p *sandbox.Policy, proxyURL, script string) (sandbox.EnforcementReport, string, error) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = append([]string{"PATH=/usr/sbin:/usr/bin:/bin"}, egress.SubprocessProxyEnv(proxyURL)...)
	conf, err := sandbox.Apply(cmd, p)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Path = bin
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	return conf.Report(), out.String(), runErr
}

func requireTools(t *testing.T, names ...string) {
	t.Helper()
	sandboxtest.RequireCapableUserNS(t)
	for _, n := range names {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("%s is not installed", n)
		}
	}
	if _, err := os.Stat("/usr/sbin/nft"); err != nil {
		t.Skip("nft is not installed")
	}
}

// An isolated tool reaches its allowed host only through the relay, and
// smokescreen still decides: other hosts and other roles are refused,
// and a connection that skips the proxy has nowhere to go.
func TestIsolatedToolReachesItsAllowedHostThroughTheRelay(t *testing.T) {
	requireTools(t, "curl", "python3")
	fx := newRelayFixture(t)
	bin := buildHelperBinary(t)
	// Swaps only the user name, keeping this tool's secret.
	asOther := fmt.Sprintf(`"$(printf %%s "$http_proxy" | sed 's#//[^:]*:#//%s:#')"`, strings.ReplaceAll(relayOtherRole, "/", "%2F"))
	script := strings.Join([]string{
		`code() { curl -s -m 10 -o /dev/null -w '%{http_code}' "$@"; echo; }`,
		`echo "curl-allowed=$(code ` + fx.allowed + `)"`,
		`echo "curl-connect=$(code -k ` + fx.allowedTLS + `)"`,
		`echo "curl-denied=$(code ` + fx.denied + `)"`,
		`echo "curl-other-role=$(code -x ` + asOther + ` ` + fx.allowed + `)"`,
		`echo "curl-direct=$(code --noproxy '*' -m 3 ` + fx.allowed + `)"`,
		`python3 -c 'import requests,sys; r=requests.get(sys.argv[1], timeout=10); print("python=%d %s" % (r.status_code, r.text))' ` + fx.allowed,
		`env | grep -q 'unix://' && echo LEAK-UNIX-URL`,
		`echo "node=$NODE_USE_ENV_PROXY"`,
	}, "\n")
	rep, out, err := runIsolated(t, bin, isolatedPolicy(true), fx.proxyURL, script)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	for _, want := range []string{
		"curl-allowed=200", "curl-connect=200", "python=200 reached",
		"curl-denied=407", "curl-other-role=407", "curl-direct=000", "node=1",
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "LEAK") {
		t.Errorf("the target still sees the socket URL:\n%s", out)
	}
	if !rep.Relay || !rep.NetFilter || !rep.CapsDropped || rep.Error != "" || !strings.Contains(rep.String(), "relay") {
		t.Errorf("report = %s (%+v), want relay, netfilter and caps_dropped", rep, rep)
	}
}

// fetchScript is a Python skill that uses only the standard library:
// urllib reads HTTP_PROXY and HTTPS_PROXY, as any such skill would.
const fetchScript = `
import ssl, sys, urllib.request as u
ctx = ssl._create_unverified_context()
def get(label, url, direct=False):
    handlers = [u.ProxyHandler({})] if direct else []
    try:
        r = u.build_opener(*handlers, u.HTTPSHandler(context=ctx)).open(url, timeout=10)
        print("%s=reached %d %s" % (label, r.status, r.read().decode()))
    except Exception as e:
        print("%s=refused %s" % (label, str(e).replace("\n", " ")))
get("allowed", sys.argv[1])
get("allowed-tls", sys.argv[2])
get("denied", sys.argv[3])
get("direct", sys.argv[1], direct=True)
`

// An isolated Python skill reaches its allowed host only through the
// relay, using nothing but the standard library, and is refused any other.
func TestIsolatedPythonSkillReachesItsAllowedHostThroughTheRelay(t *testing.T) {
	requireTools(t, "python3")
	fx := newRelayFixture(t)
	bin := buildHelperBinary(t)
	script := `exec python3 -c "$FETCH" ` + strings.Join([]string{fx.allowed, fx.allowedTLS, fx.denied}, " ")
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = append([]string{"PATH=/usr/sbin:/usr/bin:/bin", "FETCH=" + fetchScript}, egress.SubprocessProxyEnv(fx.proxyURL)...)
	conf, err := sandbox.Apply(cmd, isolatedPolicy(true))
	if err != nil {
		t.Fatal(err)
	}
	cmd.Path = bin
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		t.Fatalf("run: %v\n%s", err, buf.String())
	}
	out, rep := buf.String(), conf.Report()
	for _, want := range []string{"allowed=reached 200 reached\n", "allowed-tls=reached 200 reached\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	for _, label := range []string{"denied=refused", "direct=refused"} {
		if !strings.Contains(out, label) {
			t.Errorf("want %q in:\n%s", label, out)
		}
	}
	if strings.Contains(out, "denied=reached") || strings.Contains(out, "direct=reached") {
		t.Errorf("SECURITY: a disallowed or direct connection got through:\n%s", out)
	}
	if !rep.Relay || !rep.NetFilter || rep.Error != "" {
		t.Errorf("report = %s, want relay and netfilter", rep)
	}
}

// relaysServing lists live relay processes serving socket.
func relaysServing(socket string) []string {
	var pids []string
	matches, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, m := range matches {
		raw, err := os.ReadFile(m)
		if err == nil && bytes.Contains(raw, []byte(sandbox.RelaySubcommand+"\x00"+socket)) {
			pids = append(pids, filepath.Base(filepath.Dir(m)))
		}
	}
	return pids
}

// The relay must not outlive its tool, with or without a PID namespace;
// without one only Pdeathsig ends it. While it runs it holds no
// capability on any thread, under NoNewPrivs and seccomp.
func TestTheRelayEndsWithItsTool(t *testing.T) {
	requireTools(t)
	bin := buildHelperBinary(t)
	for _, pid := range []bool{true, false} {
		t.Run(fmt.Sprintf("pid namespace %v", pid), func(t *testing.T) {
			fx := newRelayFixture(t)
			// The last sight before the tool ends, which is after the relay confined itself.
			var during []string
			var status string
			finished := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					if pids := relaysServing(fx.socket); len(pids) > 0 {
						during, status = pids, threadStatuses(pids[0])
					}
					select {
					case <-finished:
						return
					case <-time.After(50 * time.Millisecond):
					}
				}
			}()
			rep, out, err := runIsolated(t, bin, isolatedPolicy(pid), fx.proxyURL, "sleep 1")
			close(finished)
			<-done
			if err != nil || !rep.Relay {
				t.Fatalf("run = %v, report = %s\n%s", err, rep, out)
			}
			if len(during) == 0 {
				t.Fatal("never saw the relay running, so its end proves nothing")
			}
			checkRelayConfined(t, status)
			var left []string
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if left = relaysServing(fx.socket); len(left) == 0 {
					return
				}
			}
			t.Errorf("relay pids %v outlived the tool", left)
		})
	}
}

// threadStatuses joins /proc/<pid>/task/*/status, one per thread.
func threadStatuses(pid string) string {
	var all strings.Builder
	matches, _ := filepath.Glob("/proc/" + pid + "/task/*/status")
	for _, m := range matches {
		raw, _ := os.ReadFile(m)
		all.Write(raw)
	}
	return all.String()
}

func checkRelayConfined(t *testing.T, statuses string) {
	t.Helper()
	threads := strings.Count(statuses, "\nCapEff:")
	if threads == 0 {
		t.Fatal("read no relay thread status")
	}
	for _, line := range []string{
		"CapInh:\t0000000000000000", "CapPrm:\t0000000000000000", "CapEff:\t0000000000000000",
		"CapBnd:\t0000000000000000", "CapAmb:\t0000000000000000", "NoNewPrivs:\t1", "Seccomp:\t2",
	} {
		if got := strings.Count(statuses, "\n"+line+"\n"); got != threads {
			t.Errorf("SECURITY: %q on %d of %d relay threads", line, got, threads)
		}
	}
}
