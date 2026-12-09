package signalcli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/singleton"
)

func newTestSupervisor(t *testing.T, sp *fakeSpawner, maxBackoff time.Duration) *Supervisor {
	t.Helper()
	dir, err := PrepareDataDir(filepath.Join(t.TempDir(), "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSupervisor(SupervisorConfig{
		DataDir:           dir,
		Account:           testAccount,
		Spawn:             sp.spawn,
		MaxRestartBackoff: maxBackoff,
		Log:               discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNewSupervisorRefusesAMissingOrMalformedAccount(t *testing.T) {
	t.Parallel()
	sp := &fakeSpawner{}
	for _, acct := range []string{"", "447700900123", "+0447700900123", "+44 7700 900123", "+12345", "+1234567890123456", "--help"} {
		if _, err := NewSupervisor(SupervisorConfig{DataDir: "/x", Account: acct, Spawn: sp.spawn}); err == nil {
			t.Errorf("account %q accepted", acct)
		}
	}
}

// Decision D9: the control channel is the child's stdin and stdout.
// Nothing ever asks signal-cli for a socket, a TCP port or HTTP.
func TestSupervisorStartsJSONRPCOnStdioOnly(t *testing.T) {
	t.Parallel()
	s := newTestSupervisor(t, &fakeSpawner{}, 0)
	args := s.Args()
	want := []string{"-d", s.cfg.DataDir, "-a", testAccount, "jsonRpc", "--receive-mode=manual"}
	if !slices.Equal(args, want) {
		t.Fatalf("args = %q, want %q", args, want)
	}
	for _, a := range slices.Concat(args, LinkArgs("/d")) {
		switch a {
		case "daemon", "--socket", "--tcp", "--http", "--dbus", "--dbus-system":
			t.Fatalf("argument %q opens a control transport other than stdio", a)
		}
	}
	if slices.Contains(LinkArgs("/d"), "-a") {
		t.Fatal("linking runs in multi-account mode; -a makes signal-cli refuse startLink")
	}
}

func TestSupervisorRestartsWithCappedExponentialBackoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var (
			mu     sync.Mutex
			starts []time.Time
		)
		sp := &fakeSpawner{next: func() *fakeCLI {
			mu.Lock()
			starts = append(starts, time.Now())
			mu.Unlock()
			f := newFakeCLI(nil)
			go f.exit() // dies at once, every time
			return f
		}}
		s := newTestSupervisor(t, sp, 5*time.Second)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx) }()

		time.Sleep(time.Minute)
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v, want context.Canceled", err)
		}
		mu.Lock()
		defer mu.Unlock()
		want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}
		if len(starts) < len(want)+1 {
			t.Fatalf("only %d starts in a minute", len(starts))
		}
		for i, w := range want {
			if gap := starts[i+1].Sub(starts[i]); gap != w {
				t.Errorf("restart %d after %s, want %s", i+1, gap, w)
			}
		}
	})
}

// A child that ran for a while before exiting is not the next step of a
// crash loop: the backoff starts again from the bottom.
func TestBackoffResetsAfterAStableRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var (
			mu     sync.Mutex
			starts []time.Time
		)
		sp := &fakeSpawner{}
		sp.next = func() *fakeCLI {
			mu.Lock()
			n := len(starts)
			starts = append(starts, time.Now())
			mu.Unlock()
			f := newFakeCLI(answerVersion)
			lifetime := time.Duration(0)
			if n == 2 {
				lifetime = 2 * stableRun
			}
			go func() {
				time.Sleep(lifetime)
				f.exit()
			}()
			return f
		}
		s := newTestSupervisor(t, sp, time.Hour)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx) }()
		time.Sleep(4 * stableRun)
		cancel()
		<-done
		mu.Lock()
		defer mu.Unlock()
		if len(starts) < 4 {
			t.Fatalf("only %d starts", len(starts))
		}
		if gap := starts[3].Sub(starts[2]); gap != 2*stableRun+DefaultRestartBackoff {
			t.Fatalf("restart after a stable run waited %s beyond its lifetime, want %s",
				gap-2*stableRun, DefaultRestartBackoff)
		}
	})
}

func TestHealthyOnlyOnceTheChildAnswersItsProbe(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		sp := &fakeSpawner{next: func() *fakeCLI {
			return newFakeCLI(func(f *fakeCLI, req fakeRequest) {
				<-release
				answerVersion(f, req)
			})
		}}
		s := newTestSupervisor(t, sp, 0)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx) }()
		synctest.Wait()
		if s.Healthy() || s.Client() == nil {
			t.Fatalf("healthy=%v client=%v before the first probe was answered", s.Healthy(), s.Client())
		}
		close(release)
		synctest.Wait()
		if !s.Healthy() {
			t.Fatal("not healthy after answering")
		}
		cancel()
		<-done
		if s.Healthy() || s.Client() != nil {
			t.Fatal("still healthy after stopping")
		}
	})
}

// A child that stops answering is wedged: it is stopped and replaced.
func TestFailedProbeRestartsTheChild(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		spawned := 0
		sp := &fakeSpawner{}
		sp.next = func() *fakeCLI {
			spawned++ // under the spawner's lock
			first := spawned == 1
			return newFakeCLI(func(f *fakeCLI, req fakeRequest) {
				if first && len(f.methods()) > 1 {
					return // answers its first probe, then nothing
				}
				answerVersion(f, req)
			})
		}
		s := newTestSupervisor(t, sp, 0)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx) }()
		time.Sleep(DefaultHealthInterval + healthTimeout + StopGrace + time.Minute)
		synctest.Wait()
		if n := sp.count(); n != 2 {
			t.Fatalf("%d starts, want the wedged child replaced once", n)
		}
		if !s.Healthy() {
			t.Fatal("replacement not healthy")
		}
		cancel()
		<-done
	})
}

// Stopping closes stdin, which ends signal-cli's JSON-RPC loop; a child
// that ignores that is killed after the grace period.
func TestStopKillsAChildThatIgnoresItsInputClosing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sp := &fakeSpawner{next: func() *fakeCLI {
			f := newFakeCLI(answerVersion)
			f.ignoreEOF = true
			return f
		}}
		s := newTestSupervisor(t, sp, 0)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx) }()
		synctest.Wait()
		stopped := time.Now()
		cancel()
		<-done
		if waited := time.Since(stopped); waited != StopGrace {
			t.Fatalf("stopped after %s, want the %s grace", waited, StopGrace)
		}
		select {
		case <-sp.fake(0).killed:
		default:
			t.Fatal("wedged child not killed")
		}
	})
}

// A child that stops reading its input wedges the probe in a blocked
// write. The probe still fails at its timeout and the child is replaced.
func TestAChildThatStopsReadingIsReplaced(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		spawned := 0
		sp := &fakeSpawner{}
		sp.next = func() *fakeCLI {
			spawned++ // under the spawner's lock
			f := newFakeCLI(answerVersion)
			if spawned == 1 {
				f.readLimit = 1 // answers the startup probe, then reads nothing
			}
			return f
		}
		s := newTestSupervisor(t, sp, 0)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx) }()
		synctest.Wait()
		if !s.Healthy() {
			t.Fatal("not healthy after the startup probe")
		}
		time.Sleep(DefaultHealthInterval + healthTimeout)
		synctest.Wait()
		if s.Healthy() {
			t.Fatal("still healthy with a probe stuck past its timeout")
		}
		time.Sleep(StopGrace + DefaultRestartBackoff)
		synctest.Wait()
		select {
		case <-sp.fake(0).killed:
		default:
			t.Fatal("the child that stopped reading was not killed")
		}
		if n := sp.count(); n != 2 || !s.Healthy() {
			t.Fatalf("starts=%d healthy=%v, want the child replaced", n, s.Healthy())
		}
		cancel()
		<-done
	})
}

// Losing the lease, or shutting down, while a probe is stuck behind a
// blocked write still stops the child, within the grace period.
func TestStopReachesAChildThatStopsReading(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sp := &fakeSpawner{next: func() *fakeCLI {
			f := newFakeCLI(answerVersion)
			f.readLimit = 1
			return f
		}}
		s := newTestSupervisor(t, sp, 0)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx) }()
		time.Sleep(DefaultHealthInterval + time.Second) // the second probe is blocked
		synctest.Wait()
		stopped := time.Now()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v, want context.Canceled", err)
		}
		if waited := time.Since(stopped); waited > StopGrace {
			t.Fatalf("stopping took %s, longer than the %s grace", waited, StopGrace)
		}
		select {
		case <-sp.fake(0).killed:
		default:
			t.Fatal("child not killed")
		}
	})
}

// Decision D6: the child runs only while this node holds the channel's
// lease. Losing it stops the child cleanly and starts nothing until the
// lease is back.
func TestLosingTheLeaseStopsTheChild(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const ttl = 30 * time.Second
		lessor := &testLessor{}
		gate := singleton.NewLeaseGate("singleton/signal", lessor, ttl, discard)
		sp := &fakeSpawner{next: func() *fakeCLI { return newFakeCLI(answerVersion) }}
		s := newTestSupervisor(t, sp, 0)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go gate.Run(ctx)
		runDone := make(chan error, 1)
		go func() { runDone <- singleton.Run(ctx, gate, "singleton/signal", discard, s.Run) }()
		synctest.Wait()
		if sp.count() != 1 || !s.Healthy() {
			t.Fatalf("starts=%d healthy=%v with the lease held", sp.count(), s.Healthy())
		}

		lessor.set(errors.New("held by node-b"), singleton.ErrLeaseLost)
		time.Sleep(ttl)
		synctest.Wait()
		f := sp.fake(0)
		select {
		case <-f.exited:
		default:
			t.Fatal("child still running after the lease was lost")
		}
		select {
		case <-f.killed:
			t.Fatal("child was killed; closing its input should have been enough")
		default:
		}
		if s.Healthy() || s.Client() != nil {
			t.Fatal("still reports a running child")
		}
		time.Sleep(10 * ttl)
		synctest.Wait()
		if n := sp.count(); n != 1 {
			t.Fatalf("%d starts while another node holds the lease", n)
		}

		lessor.set(nil, nil)
		time.Sleep(ttl)
		synctest.Wait()
		if n := sp.count(); n != 2 || !s.Healthy() {
			t.Fatalf("starts=%d healthy=%v after the lease came back", n, s.Healthy())
		}
		cancel()
		<-runDone
	})
}

func TestUnsafeDataDirEndsRunBeforeStarting(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "signal")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sp := &fakeSpawner{next: func() *fakeCLI { return newFakeCLI(answerVersion) }}
	s, err := NewSupervisor(SupervisorConfig{DataDir: dir, Account: testAccount, Spawn: sp.spawn, Log: discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Run(t.Context()); err == nil {
		t.Fatal("ran with a group- and world-readable key directory")
	}
	if sp.count() != 0 {
		t.Fatal("signal-cli started anyway")
	}
}

// The data directory is checked again before every start. One whose
// path was redirected since the last start is refused, not followed.
func TestARedirectedDataDirEndsRunBeforeTheNextStart(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(root, "state")
	dir, err := PrepareDataDir(filepath.Join(parent, "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(root, "elsewhere")
	if _, err := PrepareDataDir(filepath.Join(elsewhere, "signal"), nil); err != nil {
		t.Fatal(err)
	}
	sp := &fakeSpawner{}
	sp.next = func() *fakeCLI {
		f := newFakeCLI(answerVersion)
		go func() {
			// Swap the directory above the data directory, then exit.
			if err := os.Rename(parent, parent+".old"); err != nil {
				t.Error(err)
			}
			if err := os.Symlink(elsewhere, parent); err != nil {
				t.Error(err)
			}
			f.exit()
		}()
		return f
	}
	s, err := NewSupervisor(SupervisorConfig{DataDir: dir, Account: testAccount, Spawn: sp.spawn, RestartBackoff: time.Millisecond, Log: discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "now resolves to") {
		t.Fatalf("Run = %v, want the redirected directory refused", err)
	}
	if n := sp.count(); n != 1 {
		t.Fatalf("%d starts, want none after the directory moved", n)
	}
}

// A tool policy reloaded while signal-cli runs can leave a tool
// unconfined. The preflight runs after every probe, and a failure stops
// the child and ends Run, rather than waiting for a restart.
func TestAFailingPreflightStopsTheRunningChild(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var (
			mu     sync.Mutex
			broken error
		)
		sp := &fakeSpawner{next: func() *fakeCLI { return newFakeCLI(answerVersion) }}
		dir, err := PrepareDataDir(filepath.Join(t.TempDir(), "signal"), nil)
		if err != nil {
			t.Fatal(err)
		}
		s, err := NewSupervisor(SupervisorConfig{
			DataDir: dir, Account: testAccount, Spawn: sp.spawn, Log: discard,
			Preflight: func() error {
				mu.Lock()
				defer mu.Unlock()
				return broken
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- s.Run(t.Context()) }()
		synctest.Wait()
		if !s.Healthy() {
			t.Fatal("not healthy with the preflight passing")
		}
		reloaded := errors.New("shell_command runs without Landlock")
		mu.Lock()
		broken = reloaded
		mu.Unlock()
		changed := time.Now()
		if err := <-done; !errors.Is(err, reloaded) {
			t.Fatalf("Run = %v, want the preflight's error", err)
		}
		if took := time.Since(changed); took > DefaultHealthInterval {
			t.Fatalf("child ran %s after the preflight failed, want at most one probe interval", took)
		}
		select {
		case <-sp.fake(0).exited:
		default:
			t.Fatal("child still running")
		}
		if n := sp.count(); n != 1 {
			t.Fatalf("%d starts, want none after the preflight failed", n)
		}
	})
}

type testLessor struct {
	mu        sync.Mutex
	acquire   error
	heartbeat error
}

func (l *testLessor) set(acquire, heartbeat error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.acquire, l.heartbeat = acquire, heartbeat
}

func (l *testLessor) Acquire(context.Context, string) (singleton.Lease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.acquire != nil {
		return nil, l.acquire
	}
	return testLease{l}, nil
}

type testLease struct{ l *testLessor }

func (t testLease) Heartbeat(context.Context) error {
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	return t.l.heartbeat
}

func (testLease) Release(context.Context) {}

// Serve starts once the child has answered its first probe, gets that
// child's client, and receives what signal-cli delivers.
func TestServeReceivesOnceTheChildIsHealthy(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sp := &fakeSpawner{next: func() *fakeCLI {
			return newFakeCLI(func(f *fakeCLI, req fakeRequest) {
				switch req.Method {
				case methodSubscribeReceive:
					f.reply(req, `0`)
					f.write(receiveFrame(testAccount, textEnvelope("hello")))
				default:
					answerVersion(f, req)
				}
			})
		}}
		s := newTestSupervisor(t, sp, 0)
		var (
			mu       sync.Mutex
			healthy  bool
			received []string
		)
		s.cfg.Serve = func(ctx context.Context, c *Client) error {
			mu.Lock()
			healthy = s.Healthy() && s.Client() == c
			mu.Unlock()
			if err := c.Subscribe(ctx); err != nil {
				return err
			}
			for env := range c.Events() {
				mu.Lock()
				received = append(received, env.DataMessage.Message)
				mu.Unlock()
			}
			return nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx) }()
		synctest.Wait()
		mu.Lock()
		if !healthy {
			t.Error("Serve started before the child answered its probe, or with another client")
		}
		if !slices.Equal(received, []string{"hello"}) {
			t.Errorf("received %q", received)
		}
		mu.Unlock()
		cancel()
		<-done
		if got := sp.fake(0).methods(); !slices.Contains(got, methodSubscribeReceive) {
			t.Fatalf("stdin saw %q", got)
		}
	})
}

// A child nothing receives from is no use: when Serve gives up, the
// child is stopped and a new one started, which Serve gets in turn.
func TestServeGivingUpRestartsTheChild(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sp := &fakeSpawner{next: func() *fakeCLI { return newFakeCLI(answerVersion) }}
		s := newTestSupervisor(t, sp, time.Second)
		var mu sync.Mutex
		serves := 0
		s.cfg.Serve = func(context.Context, *Client) error {
			mu.Lock()
			defer mu.Unlock()
			serves++
			return errors.New("subscribe refused")
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx) }()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		cancel()
		<-done
		mu.Lock()
		defer mu.Unlock()
		if n := sp.count(); n < 3 || serves != n {
			t.Fatalf("%d starts and %d serves; each child should be served once and replaced", n, serves)
		}
	})
}
