//go:build linux

package main

import (
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// scopePolicies are the two shapes every reexec'd tool takes: one with
// filesystem rules, and one with none, which had no Landlock at all. The
// rules include the devices: sh opens /dev/null for a background job's stdin.
func scopePolicies(t *testing.T) map[string]*sandbox.Policy {
	t.Helper()
	paths, err := (&sandbox.PolicySpec{Presets: []string{"system-libs", "devices"}, NoNewPrivs: true}).ToPolicy()
	if err != nil {
		t.Fatal(err)
	}
	return map[string]*sandbox.Policy{
		"with paths":    paths,
		"without paths": {NoNewPrivs: true, Seccomp: sandbox.DefaultSeccompPolicy},
	}
}

func requireScopes(t *testing.T) {
	t.Helper()
	if sandbox.Probe().LandlockABIVersion < 6 {
		t.Skip("kernel Landlock ABI < 6 has no scopes")
	}
}

// startOutsider is a process of the test's own user outside any sandbox,
// as lobslaw is to a host-namespace MCP server. exited closes if it dies.
func startOutsider(t *testing.T) (pid int, exited <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("sleep", "120")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
	return cmd.Process.Pid, done
}

func checkScopedReport(t *testing.T, rep sandbox.EnforcementReport) {
	t.Helper()
	if !rep.LandlockScoped || rep.Error != "" || !strings.Contains(rep.String(), "+signal,abstract_unix") {
		t.Errorf("report = %+v (%s), want the scopes applied", rep, rep)
	}
}

// Host namespaces put lobslaw and every process of its user in reach of
// kill(2); the scope leaves the target only its own domain.
func TestScopedTargetCannotSignalOutsideItsDomain(t *testing.T) {
	requireScopes(t)
	bin := buildHelperBinary(t)
	for name, p := range scopePolicies(t) {
		t.Run(name, func(t *testing.T) {
			pid, exited := startOutsider(t)
			script := fmt.Sprintf(`kill -0 %[1]d; echo probe=$?
kill -TERM %[1]d; echo term=$?
sleep 30 & c=$!
kill -TERM $c; wait $c; echo child=$?`, pid)
			rep, out := runConfined(t, bin, p, "/bin/sh", "-c", script)
			if !strings.Contains(out, "probe=1") || !strings.Contains(out, "term=1") || !strings.Contains(out, "not permitted") {
				t.Errorf("SECURITY: the target signalled a process outside its domain:\n%s", out)
			}
			select {
			case <-exited:
				t.Error("SECURITY: the outside process died")
			default:
			}
			if !strings.Contains(out, "child=143") {
				t.Errorf("the target could not signal its own child:\n%s", out)
			}
			checkScopedReport(t, rep)
		})
	}
}

// A domain denies cross-directory links unless a rule grants refer, so
// scoping a policy without paths must not take them away.
func TestScopesWithoutPathsKeepLinksAcrossDirectories(t *testing.T) {
	requireScopes(t)
	bin := buildHelperBinary(t)
	dir := t.TempDir()
	rep, out := runConfined(t, bin, scopePolicies(t)["without paths"], "/bin/sh", "-c",
		`cd "$0" && mkdir a b && echo x > a/f && ln a/f b/f && echo link=ok`, dir)
	if !strings.Contains(out, "link=ok") {
		t.Errorf("a policy without paths lost cross-directory links:\n%s", out)
	}
	checkScopedReport(t, rep)
}

// Abstract sockets have no path for Landlock's filesystem rules, so
// only the scope keeps the target off host services listening on one.
// TCP is not a Landlock right here, so a non-isolated target keeps it.
func TestScopedTargetCannotReachHostAbstractSockets(t *testing.T) {
	requireScopes(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	bin := buildHelperBinary(t)
	for name, p := range scopePolicies(t) {
		t.Run(name, func(t *testing.T) {
			abstract, err := net.ListenUnix("unix", &net.UnixAddr{Name: "@lobslaw-test-" + rand.Text(), Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = abstract.Close() })
			tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: hostIPv4(t)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tcp.Close() })

			script := `import socket, sys
def attempt(label, family, addr):
    s = socket.socket(family)
    try:
        s.connect(addr)
        print(label + "=ok")
    except OSError as e:
        print(label + "=errno%d" % e.errno)
own = socket.socket(socket.AF_UNIX)
own.bind("\0" + sys.argv[1])
own.listen(1)
attempt("own", socket.AF_UNIX, "\0" + sys.argv[1])
attempt("host", socket.AF_UNIX, "\0" + sys.argv[2])
attempt("tcp", socket.AF_INET, (sys.argv[3], int(sys.argv[4])))
`
			tcpAddr := tcp.Addr().(*net.TCPAddr)
			rep, out := runConfined(t, bin, p, "/usr/bin/python3", "-c", script,
				"lobslaw-own-"+rand.Text(), abstract.Addr().String()[1:], tcpAddr.IP.String(), strconv.Itoa(tcpAddr.Port))

			if !strings.Contains(out, "host=errno1\n") {
				t.Errorf("SECURITY: the target reached an abstract socket outside its domain:\n%s", out)
			}
			if !strings.Contains(out, "own=ok\n") {
				t.Errorf("the target could not reach its own abstract socket:\n%s", out)
			}
			if !strings.Contains(out, "tcp=ok\n") {
				t.Errorf("a non-isolated target lost TCP:\n%s", out)
			}
			checkScopedReport(t, rep)
		})
	}
}

// hostIPv4 is the container's own non-loopback address, so the TCP
// check leaves loopback, which Landlock could not tell apart anyway.
func hostIPv4(t *testing.T) net.IP {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil {
			return n.IP
		}
	}
	t.Skip("no non-loopback IPv4 address")
	return nil
}

// Below ABI 6 the scopes are skipped and the filesystem rules still hold.
func TestScopesSkippedBelowABI6KeepFilesystemRules(t *testing.T) {
	requireScopes(t)
	bin := buildHelperBinary(t, "sandboxtesthooks")
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	pid, _ := startOutsider(t)
	p := scopePolicies(t)["with paths"]
	script := fmt.Sprintf(`cat %s; echo read=$?
kill -0 %d; echo probe=$?`, secret, pid)
	rep, out := runConfinedEnv(t, bin, p, []string{"LOBSLAW_TEST_LANDLOCK_ABI=5"}, "/bin/sh", "-c", script)

	if strings.Contains(out, "s3cret") || strings.Contains(out, "read=0") {
		t.Errorf("SECURITY: filesystem rules dropped with the scopes:\n%s", out)
	}
	if !strings.Contains(out, "probe=0") {
		t.Errorf("the scopes applied on an ABI 5 kernel:\n%s", out)
	}
	if rep.LandlockABI != 5 || rep.LandlockScoped || rep.Error != "" {
		t.Errorf("report = %+v, want landlock v5 without scopes", rep)
	}
}
