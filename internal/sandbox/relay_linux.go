//go:build linux

package sandbox

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/landlock-lsm/go-landlock/landlock"
	"golang.org/x/sys/unix"

	"github.com/jmylchreest/lobslaw/internal/egress"
)

// relayStartTimeout bounds how long the helper waits for the relay to
// confine itself and listen; a relay that never answers fails the tool.
const relayStartTimeout = 5 * time.Second

// proxyEnvKeys are read in this order for the egress socket URL.
var proxyEnvKeys = []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"}

// loopbackUp raises lo in the new network namespace, which starts down,
// so the relay and the target can meet on 127.0.0.1.
func loopbackUp() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("socket: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return fmt.Errorf("read lo flags: %w", err)
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP)
	if err := unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr); err != nil {
		return fmt.Errorf("raise lo: %w", err)
	}
	return nil
}

// egressSocketProxy finds the unix:// proxy URL the parent issued, as
// SubprocessUDSProxyURL writes it.
func egressSocketProxy(env []string) (*url.URL, bool) {
	for _, key := range proxyEnvKeys {
		for _, kv := range slices.Backward(env) {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k != key {
				continue
			}
			u, err := url.Parse(v)
			if err != nil || u.Scheme != "unix" || !filepath.IsAbs(u.Path) {
				break
			}
			return u, true
		}
	}
	return nil, false
}

// startRelay starts the relay when env routes through the egress socket
// and returns env pointed at it. The target keeps its own role
// credentials: they authenticate that role and no other. A JVM target
// gets none: the relay adds them, and a JVM reads no proxy variable.
func startRelay(env []string) ([]string, bool, error) {
	socket, ok := egressSocketProxy(env)
	if !ok {
		return env, false, nil
	}
	q := socket.Query()
	role, secret := q.Get("role"), q.Get("secret")
	if role == "" || secret == "" {
		return nil, false, errors.New("egress socket URL carries no role credentials")
	}
	jvm := q.Get(RelayJVMParam) == "1"
	var auth string
	if jvm {
		auth = proxyAuthorization(role, secret)
	}
	port, err := spawnRelay(socket.Path, auth)
	if err != nil {
		return nil, false, err
	}
	if jvm {
		return withJVMProxy(withoutProxyEnv(env), port), true, nil
	}
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), User: url.UserPassword(role, secret)}
	return withProxyEnv(env, proxy.String()), true, nil
}

// proxyAuthorization is the header value smokescreen expects for role.
func proxyAuthorization(role, secret string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(role+":"+secret))
}

// jvmToolOptions is read by every HotSpot JVM at start, whatever script
// launches it.
const jvmToolOptions = "JAVA_TOOL_OPTIONS"

// withJVMProxy points the JVM's proxy properties at the relay, after any
// options the parent set. The JVM's default ProxySelector reads them, and
// so does any library that asks it.
func withJVMProxy(env []string, port int) []string {
	p := strconv.Itoa(port)
	props := "-Dhttps.proxyHost=127.0.0.1 -Dhttps.proxyPort=" + p + " -Dhttp.proxyHost=127.0.0.1 -Dhttp.proxyPort=" + p
	out := slices.Clone(env)
	for i, kv := range slices.Backward(out) {
		if v, ok := strings.CutPrefix(kv, jvmToolOptions+"="); ok {
			out[i] = jvmToolOptions + "=" + strings.TrimSpace(v+" "+props)
			return out
		}
	}
	return append(out, jvmToolOptions+"="+props)
}

// withProxyEnv replaces every proxy variable in env with the relay's.
func withProxyEnv(env []string, proxyURL string) []string {
	return append(withoutProxyEnv(env), proxyEnvSet(proxyURL)...)
}

// withoutProxyEnv drops every proxy variable from env.
func withoutProxyEnv(env []string) []string {
	set := proxyEnvSet("x")
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(set, func(s string) bool { return strings.HasPrefix(s, k+"=") })
	})
}

func proxyEnvSet(proxyURL string) []string {
	return append(egress.SubprocessProxyEnv(proxyURL), "NODE_USE_ENV_PROXY=1")
}

// spawnRelay execs `/proc/self/exe sandbox-relay <socket>` and waits for
// the port it listens on. It runs before the helper's Landlock, which
// would deny exec of this binary, and the relay confines itself.
func spawnRelay(socket, auth string) (int, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer func() { _ = r.Close() }()
	env := []string{}
	if auth != "" {
		// In the environment, which only this uid can read through /proc,
		// not argv, which every local user can. The relay unsetting it
		// does not clear /proc/<pid>/environ. They are the target's own
		// role's credentials, though the target never sees them.
		env = append(env, relayAuthEnv+"="+auth)
	}
	cmd := &exec.Cmd{
		Path:   "/proc/self/exe",
		Args:   []string{"lobslaw", RelaySubcommand, socket},
		Env:    env,
		Stdout: w,
		// Fires when this locked thread ends: as the target after execve, or on an install error.
		SysProcAttr: &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL},
	}
	err = cmd.Start()
	_ = w.Close()
	if err != nil {
		return 0, fmt.Errorf("start relay: %w", err)
	}
	if err := r.SetReadDeadline(time.Now().Add(relayStartTimeout)); err != nil {
		return 0, err
	}
	line, err := bufio.NewReader(io.LimitReader(r, 256)).ReadString('\n')
	if err != nil {
		return 0, fmt.Errorf("relay did not report a port: %w", err)
	}
	line = strings.TrimSuffix(line, "\n")
	if msg, ok := strings.CutPrefix(line, "error: "); ok {
		return 0, fmt.Errorf("relay: %s", msg)
	}
	port, err := strconv.Atoi(line)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("relay reported %q, not a port", line)
	}
	return port, nil
}

// RunRelay is `lobslaw sandbox-relay <socket>`: it listens on loopback
// inside the tool's network namespace and copies bytes to and from the
// egress socket. It parses nothing unless started for a JVM, when it
// reads each request head to add missing credentials; smokescreen checks
// the credentials either way.
// The port, or "error: ...", goes to stdout as one line.
func RunRelay(args []string) error {
	auth := os.Getenv(relayAuthEnv)
	_ = os.Unsetenv(relayAuthEnv)
	ln, err := listenConfined(args)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stdout, "error: %v\n", err)
		return err
	}
	if _, err := fmt.Fprintf(os.Stdout, "%d\n", ln.Addr().(*net.TCPAddr).Port); err != nil {
		return err
	}
	_ = os.Stdout.Close()
	return serveRelay(ln, args[0], auth)
}

// listenConfined binds the relay's port, then confines the relay so
// nothing it does afterwards depends on the helper's policy.
func listenConfined(args []string) (*net.TCPListener, error) {
	if len(args) != 1 || !filepath.IsAbs(args[0]) {
		return nil, errors.New("usage: sandbox-relay /absolute/egress.sock")
	}
	if !noNewPrivsSet() {
		return nil, errors.New("relay started without NoNewPrivs")
	}
	if err := exitWithParent(); err != nil {
		return nil, fmt.Errorf("watch the tool: %w", err)
	}
	// Bound before Landlock, so the relay needs no TCP rights at all.
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	// Every thread, not one: the relay keeps running. ENOTSUP means a cgo
	// build, whose libpsx misreads /proc inside a PID namespace.
	if err := dropCapabilities(syscall.AllThreadsSyscall6); err != nil {
		if errors.Is(err, syscall.ENOTSUP) {
			return nil, errors.New("the proxy relay needs a CGO_ENABLED=0 build, as released")
		}
		return nil, fmt.Errorf("drop capabilities: %w", err)
	}
	// No rules: every filesystem right, TCP bind and connect, signals out
	// and abstract-socket connects out denied (the scopes, from ABI 6).
	// Connecting to a pathname socket is not a Landlock filesystem right.
	if err := landlock.V8.BestEffort().Restrict(); err != nil {
		return nil, fmt.Errorf("landlock: %w", err)
	}
	if _, err := installSeccomp(&Policy{Seccomp: DefaultSeccompPolicy}); err != nil {
		return nil, fmt.Errorf("seccomp: %w", err)
	}
	return ln, nil
}

// Seams for the reparenting fallback, replaced in tests.
var (
	pidfdOpen    = unix.PidfdOpen
	relayGetppid = os.Getppid
	relayExit    = func() { os.Exit(0) }
	reparentPoll = time.Second
)

// exitWithParent ends the relay when the tool that started it exits.
// Pdeathsig alone is not enough: the tool's Landlock signal scope stops
// it reaching the relay, which sits in a domain of its own.
func exitWithParent() error {
	ppid := os.Getppid()
	fd, err := pidfdOpen(ppid, 0)
	if err != nil {
		// An old kernel answers ENOSYS, and a host seccomp profile can
		// answer ENOSYS or EPERM without running the call, so neither says
		// Pdeathsig will arrive. Polling for reparenting is slower, but it
		// works wherever the relay can start.
		go exitWhenReparented(ppid)
		return nil
	}
	// Reparented before the open: the tool is already gone.
	if os.Getppid() != ppid {
		os.Exit(0)
	}
	go func() {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		for {
			if _, err := unix.Poll(fds, -1); !errors.Is(err, unix.EINTR) {
				os.Exit(0)
			}
		}
	}()
	return nil
}

// exitWhenReparented ends the relay once it no longer has ppid as its
// parent, that is once the tool has exited.
func exitWhenReparented(ppid int) {
	tick := time.NewTicker(reparentPoll)
	defer tick.Stop()
	for range tick.C {
		if relayGetppid() != ppid {
			relayExit()
			return
		}
	}
}

// Relay bounds; variables so tests can shrink them.
var (
	// relayMaxConns caps the connections one relay holds open, each with
	// its own upstream socket. Further clients wait in the listen backlog.
	relayMaxConns = 64
	// relayIdleTimeout closes a connection with no bytes in either direction.
	relayIdleTimeout = 5 * time.Minute
)

func serveRelay(ln *net.TCPListener, socket, auth string) error {
	addr := &net.UnixAddr{Name: socket, Net: "unix"}
	slots, idle := make(chan struct{}, relayMaxConns), relayIdleTimeout
	for {
		// Taken before accepting, so a client over the cap costs nothing
		// here and nothing upstream until a slot frees.
		slots <- struct{}{}
		c, err := ln.AcceptTCP()
		if err != nil {
			return fmt.Errorf("accept: %w", err)
		}
		go func() {
			defer func() { <-slots }()
			relayConn(c, addr, idle, auth)
		}()
	}
}

// relayConn copies one connection in both directions, passing each
// half-close on so a client's request body ends where it should.
func relayConn(c *net.TCPConn, addr *net.UnixAddr, idle time.Duration, auth string) {
	defer func() { _ = c.Close() }()
	u, err := net.DialUnix("unix", nil, addr)
	if err != nil {
		return
	}
	defer func() { _ = u.Close() }()
	var src io.Reader = c
	if auth != "" {
		_ = c.SetReadDeadline(time.Now().Add(relayHeadTimeout))
		br, err := forwardHead(c, u, auth)
		if err != nil {
			return
		}
		src = br
	}
	// Progress either way, a read or a write, keeps both sides open, so a
	// one-way download is not idle. With no progress anywhere, a copy
	// stuck reading or stuck writing to a peer that stopped consuming
	// times out, and the slot frees.
	touch := func() {
		deadline := time.Now().Add(idle)
		_ = c.SetDeadline(deadline)
		_ = u.SetDeadline(deadline)
	}
	touch()
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = io.Copy(touchingWriter{u, touch}, touchingReader{src, touch})
		_ = u.CloseWrite()
	})
	wg.Go(func() {
		_, _ = io.Copy(touchingWriter{c, touch}, touchingReader{u, touch})
		_ = c.CloseWrite()
	})
	wg.Wait()
}

// touchingReader calls touch after every read that returned data.
type touchingReader struct {
	r     io.Reader
	touch func()
}

func (t touchingReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.touch()
	}
	return n, err
}

// touchingWriter calls touch after every write that moved data.
type touchingWriter struct {
	w     io.Writer
	touch func()
}

func (t touchingWriter) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	if n > 0 {
		t.touch()
	}
	return n, err
}

// Bounds on the request head a JVM-mode relay reads before forwarding.
var (
	relayHeadMax     = 8 << 10
	relayHeadTimeout = 30 * time.Second
)

// relayAuthEnv carries a JVM-mode relay's Proxy-Authorization value.
const relayAuthEnv = "LOBSLAW_RELAY_PROXY_AUTH"

var errRelayHead = errors.New("request head too long or malformed")

// forwardHead copies c's first request head to u, adding auth to a
// CONNECT that carries no Proxy-Authorization of its own. Every other
// head passes unchanged, so a target that sends credentials, or a plain
// HTTP request, is relayed exactly as before. It returns the reader the
// rest of c must be copied from, which may hold bytes already read.
func forwardHead(c io.Reader, u io.Writer, auth string) (*bufio.Reader, error) {
	br := bufio.NewReaderSize(c, relayHeadMax)
	var head []byte
	connect, hasAuth := false, false
	for first := true; ; first = false {
		line, err := br.ReadSlice('\n')
		if err != nil || len(head)+len(line) > relayHeadMax {
			return nil, errRelayHead
		}
		if first {
			connect = bytes.HasPrefix(line, []byte("CONNECT "))
		}
		if bytes.Equal(line, []byte("\r\n")) || bytes.Equal(line, []byte("\n")) {
			if connect && !hasAuth {
				head = append(head, "Proxy-Authorization: "+auth+"\r\n"...)
			}
			head = append(head, line...)
			break
		}
		if name, _, ok := bytes.Cut(line, []byte(":")); ok && strings.EqualFold(string(bytes.TrimSpace(name)), "Proxy-Authorization") {
			hasAuth = true
		}
		head = append(head, line...)
	}
	if _, err := u.Write(head); err != nil {
		return nil, err
	}
	return br, nil
}
