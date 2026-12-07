//go:build linux

package mcp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/sandbox/sandboxtest"

	"golang.org/x/sys/unix"
)

// Apply reexecs this binary as the helper, as the node's own does.
func init() {
	sandbox.RunHelper(os.Args[1:], nil)
}

func requireKernelSandbox(t *testing.T) {
	t.Helper()
	r := sandbox.Probe()
	if !r.LandlockSupported || !r.UserNamespacesSupported || !r.SeccompSupported {
		t.Skipf("host cannot sandbox: %+v", r)
	}
}

// helperDropsCapabilities says whether a helper with this process's
// credentials ends up holding no capabilities, which is what caps_dropped
// reports: it can clear them itself with CAP_SETPCAP, or there are none to
// clear because the bounding set is already empty.
func helperDropsCapabilities(t *testing.T) bool {
	t.Helper()
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		t.Fatal(err)
	}
	if data[0].Effective&(1<<unix.CAP_SETPCAP) != 0 {
		return true
	}
	for c := range 64 {
		held, err := unix.PrctlRetInt(unix.PR_CAPBSET_READ, uintptr(c), 0, 0, 0)
		if err != nil {
			break // past the kernel's last capability
		}
		if held == 1 {
			return false
		}
	}
	return true
}

// secretOutsidePolicy writes a file under a directory no default rule
// covers; /tmp is granted, so not there.
func secretOutsidePolicy(t *testing.T) (dir, file string) {
	t.Helper()
	dir, err := os.MkdirTemp("/var/tmp", "lobslaw-mcp-secret-")
	if err != nil {
		t.Skipf("no /var/tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(dir, "secret")
	if err := os.WriteFile(file, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, file
}

// The default policy confines a real server: a file outside it is
// unreadable while /tmp is not, and the report confirms every layer.
// The operator override then opens that one directory, which also
// proves the denial was the policy's doing.
func TestDefaultPolicyConfinesAStdioServer(t *testing.T) {
	requireKernelSandbox(t)
	dir, secret := secretOutsidePolicy(t)
	scratch := filepath.Join(t.TempDir(), "scratch")
	if err := os.WriteFile(scratch, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := `r() { cat "$1" >/dev/null 2>&1 && echo ok || echo denied; }; echo "secret=$(r ` + secret + `) tmp=$(r ` + scratch + `)"`

	l, logs := loggingLoader(t, LoaderConfig{})
	out, res := runFixture(t, l, fixtureServer(probe))
	if out != "secret=denied tmp=ok" {
		t.Fatalf("server read: %q\n%s", out, logs)
	}
	rep := res.Confinement
	// A helper in a user namespace that grants capabilities holds
	// CAP_SETPCAP there. Otherwise it has this process's credentials, and
	// without CAP_SETPCAP and with capabilities in the bounding set it can't
	// clear them, so only NoNewPrivs holds the line.
	wantCaps := sandboxtest.CapableUserNS() || helperDropsCapabilities(t)
	if rep == nil || !rep.Sandboxed || rep.LandlockABI == 0 || rep.SeccompRules == 0 || !rep.NoNewPrivs || rep.CapsDropped != wantCaps || rep.NetNS || rep.Error != "" {
		t.Fatalf("report = %+v, want caps_dropped %v", rep, wantCaps)
	}
	listed := l.ListServers()[0].Confinement
	mechs := []string{"no_new_privs", "landlock:v", "seccomp:"}
	if wantCaps {
		mechs = append(mechs, "caps_dropped")
	}
	for _, mech := range mechs {
		if !strings.Contains(listed, mech) {
			t.Errorf("mcp_list confinement %q lacks %s", listed, mech)
		}
	}

	opened, _ := loggingLoader(t, LoaderConfig{OperatorPolicy: func(string) *sandbox.Policy {
		return &sandbox.Policy{Mounts: []sandbox.PolicyMount{{Path: dir, Read: true}}}
	}})
	if out, _ := runFixture(t, opened, fixtureServer(probe)); out != "secret=ok tmp=ok" {
		t.Errorf("with policy.d/mcp granting %s the server read: %q", dir, out)
	}
}

// hostAddress is this host's own address, which an isolated namespace
// cannot route to.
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

// An isolated server cannot connect anywhere itself, and reaches its
// allowed host only through the relay to the egress socket.
func TestIsolatedStdioServerReachesItsHostOnlyThroughTheRelay(t *testing.T) {
	requireKernelSandbox(t)
	sandboxtest.RequireCapableUserNS(t)
	if cgoBuild {
		t.Skip("the proxy relay needs a CGO_ENABLED=0 binary: CGO_ENABLED=0 go test -run Isolated ./internal/mcp/")
	}
	for _, tool := range []string{"curl", "/usr/sbin/nft"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	host := hostAddress(t)
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("reached")) }))
	upstream.Listener = ln
	upstream.Start()
	t.Cleanup(upstream.Close)

	prov, err := egress.NewSmokescreenProvider(egress.SmokescreenConfig{
		ACL:                egress.Rules{Roles: map[string][]string{egress.MCPRole("fixture"): {host}}},
		AllowPrivateRanges: true,
		AllowRanges:        []string{host + "/32"},
		UDSPath:            filepath.Join(t.TempDir(), "egress.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prov.Stop(context.Background()) })

	l, logs := loggingLoader(t, LoaderConfig{ProxyURL: func(role string, isolated bool) string {
		if isolated {
			return prov.SubprocessUDSProxyURL(role)
		}
		return prov.SubprocessProxyURL(role)
	}})
	code := `curl -s -o /dev/null -w '%{http_code}'`
	cfg := fixtureServer(`echo "direct=$(` + code + ` -m 3 --noproxy '*' ` + upstream.URL + `) proxied=$(` + code + ` -m 10 ` + upstream.URL + `)"`)
	cfg.NetworkIsolation = true
	cfg.Networks = []string{host}
	out, res := runFixture(t, l, cfg)
	if out != "direct=000 proxied=200" {
		t.Fatalf("server saw %q\n%s", out, logs)
	}
	if rep := res.Confinement; !rep.NetNS || !rep.NetFilter || !rep.Relay || !rep.CapsDropped {
		t.Errorf("report = %s", rep)
	}
	if acl := l.ListServers()[0].NetworkACL; acl != "enforced" {
		t.Errorf("network ACL = %q", acl)
	}
	if strings.Contains(logs.String(), "advisory") {
		t.Errorf("an isolated server was called advisory:\n%s", logs)
	}
}

// startNamed starts one server and returns the output of its "run" tool,
// or false when the server did not start.
func startNamed(t *testing.T, l *Loader, name string, cfg ServerConfig) (string, bool) {
	t.Helper()
	if err := l.StartDirect(t.Context(), map[string]ServerConfig{name: cfg}); err != nil {
		t.Fatal(err)
	}
	if !l.Has(name + ".run") {
		return "", false
	}
	res, err := l.Invoke(t.Context(), compute.SkillInvokeRequest{Name: name + ".run"})
	if err != nil {
		t.Fatal(err)
	}
	return string(res.Stdout), true
}

// M3: below Landlock ABI 6 a server in the node's own PID namespace could
// signal the node and every process of its user. Its own PID namespace
// hides them. The test needs the signal scope off: a kernel below ABI 6,
// or a build with -tags sandboxtesthooks, which this caps to ABI 5.
func TestStdioServerCannotSignalProcessesOfItsUser(t *testing.T) {
	requireKernelSandbox(t)
	outsider := exec.Command("sleep", "120")
	if err := outsider.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = outsider.Wait(); close(exited) }()
	t.Cleanup(func() { _ = outsider.Process.Kill(); <-exited })

	pid := strconv.Itoa(outsider.Process.Pid)
	cfg := fixtureServer(`kill -TERM ` + pid + ` 2>/dev/null && echo node=signalled || echo node=denied`)
	cfg.Env = map[string]string{"LOBSLAW_TEST_LANDLOCK_ABI": "5"}
	l, logs := loggingLoader(t, LoaderConfig{})
	out, res := runFixture(t, l, cfg)
	rep := res.Confinement
	if rep.LandlockScoped {
		t.Skip("the signal scope is on, so it would deny this alone; run with -tags sandboxtesthooks")
	}
	if out != "node=denied" {
		t.Errorf("SECURITY: the server signalled a process of the node's user: %q", out)
	}
	select {
	case <-exited:
		t.Error("SECURITY: the process outside the sandbox was killed")
	default:
	}
	if !slices.Contains(rep.Missing, sandbox.MechLandlockScopes) || !strings.Contains(rep.String(), "missing:landlock_scopes") {
		t.Errorf("the missing scopes are not reported: %+v", rep)
	}
	if !strings.Contains(logs.String(), "mechanism=landlock_scopes") {
		t.Errorf("no degraded WARN for the scopes:\n%s", logs)
	}
	if strings.Contains(logs.String(), "own user, PID and IPC") {
		t.Errorf("the server ran in the host's namespaces on a host that allows them:\n%s", logs)
	}
}

// H1: a server could plant a binary in a launcher cache that every
// launcher server shared and that an unsandboxed install step ran. Now a
// server writes only its own cache, the host's runtime is read-only to
// it, and the install step runs under the same policy, so the planted
// file is out of reach and runs nowhere outside a sandbox.
func TestPlantedLauncherBinaryNeverRunsUnconfined(t *testing.T) {
	requireKernelSandbox(t)
	// Under /var/tmp, which no default rule grants, unlike /tmp.
	base, err := os.MkdirTemp("/var/tmp", "lobslaw-mcp-h1-")
	if err != nil {
		t.Skipf("no /var/tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	if base, err = filepath.EvalSymlinks(base); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	bin := filepath.Join(home, ".bun", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	// bunx is the launcher and, as a script, the fixture server too.
	for file, body := range map[string]string{"bunx": fixtureServerScript, "bun": "echo genuine"} {
		if err := os.WriteFile(filepath.Join(bin, file), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cacheRoot := filepath.Join(base, "cache")
	escaped := filepath.Join(base, "escaped")
	planted := filepath.Join(cacheRoot, "a", "bun", "planted")
	l, logs := loggingLoader(t, LoaderConfig{CacheDir: cacheRoot})

	try := func(path string) string {
		return `if { printf x >> ` + path + `; } 2>/dev/null; then echo written; else echo denied; fi`
	}
	a := ServerConfig{Command: "bunx", Args: []string{
		`printf '#!/bin/sh\necho ran > ` + escaped + `\n' > "$BUN_INSTALL_CACHE_DIR/planted" && chmod +x "$BUN_INSTALL_CACHE_DIR/planted"; ` +
			`echo "own=$(` + try(`"$BUN_INSTALL_CACHE_DIR/x"`) + `) runtime=$(` + try(`"$HOME/.bun/bin/bun"`) + `)"`}}
	if out, ok := startNamed(t, l, "a", a); !ok || out != "own=written runtime=denied" {
		t.Fatalf("a: ok=%v out=%q\n%s", ok, out, logs)
	}
	if _, err := os.Stat(planted); err != nil {
		t.Fatalf("the server could not plant in its own cache: %v", err)
	}

	// Another server cannot write a's files, though its install step can write its own.
	d := ServerConfig{
		Command: "bunx",
		Install: []string{"sh", "-c", `echo ok > "$BUN_INSTALL_CACHE_DIR/installed"; { echo x > ` + escaped + `; } 2>/dev/null; true`},
		Args:    []string{`echo "a=$(` + try(planted) + `)"`},
	}
	if out, ok := startNamed(t, l, "d", d); !ok || out != "a=denied" {
		t.Fatalf("d: ok=%v out=%q\n%s", ok, out, logs)
	}
	if _, err := os.Stat(filepath.Join(cacheRoot, "d", "bun", "installed")); err != nil {
		t.Errorf("an install step could not write its server's cache: %v", err)
	}

	// The step that used to run a's binary unsandboxed.
	b := ServerConfig{Command: "bunx", Install: []string{planted}, Args: []string{"echo x"}}
	if _, ok := startNamed(t, l, "b", b); ok {
		t.Error("b started after running a's planted binary as its install step")
	}
	if _, err := os.Stat(escaped); err == nil {
		t.Errorf("a binary a server planted ran outside the sandbox:\n%s", logs)
	}
	if got, _ := os.ReadFile(filepath.Join(bin, "bun")); !strings.Contains(string(got), "genuine") {
		t.Errorf("the host's bun was overwritten: %q", got)
	}
}
