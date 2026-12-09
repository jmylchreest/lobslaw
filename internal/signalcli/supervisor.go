package signalcli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"
)

// Child is one running signal-cli. Stdout must reach EOF when the
// process exits; Wait is called once, after it has.
type Child struct {
	Stdin  io.WriteCloser
	Stdout io.Reader
	Stderr io.Reader // optional; logged line by line
	Wait   func() error
	Kill   func()
}

// Spawner starts signal-cli with args. The production spawner confines
// it in lobslaw's sandbox; tests substitute a fake child.
type Spawner func(ctx context.Context, args []string) (*Child, error)

// SupervisorConfig configures a Supervisor.
type SupervisorConfig struct {
	// DataDir is the data directory as PrepareDataDir returned it.
	DataDir string
	Account string
	// Forbidden are the paths tools are granted; the data directory must
	// lie outside all of them.
	Forbidden []string
	// Preflight, when set, runs before every start and after every
	// health probe, and must return nil: the node uses it to refuse, and
	// to stop signal-cli, while any tool would run unconfined.
	Preflight func() error

	Spawn Spawner

	// Serve, when set, receives for each child once it has answered its
	// first health probe. It returns once c's Events is closed, when the
	// child has gone, or ctx, Run's, has ended; anything it starts may
	// outlive the child but not ctx. A child whose Serve returns while
	// it still runs is stopped and restarted: nothing would be receiving.
	Serve func(ctx context.Context, c *Client) error

	// Zero values take the package defaults.
	RestartBackoff    time.Duration
	MaxRestartBackoff time.Duration
	HealthInterval    time.Duration

	Log *slog.Logger
}

// Supervisor keeps one signal-cli running for an account, restarting it
// with exponential backoff and probing it while it runs.
type Supervisor struct {
	cfg SupervisorConfig
	log *slog.Logger

	mu      sync.Mutex
	client  *Client
	healthy bool
}

// NewSupervisor validates cfg and builds a Supervisor. Nothing starts
// until Run.
func NewSupervisor(cfg SupervisorConfig) (*Supervisor, error) {
	if cfg.Account == "" {
		return nil, errors.New("signal: no account configured; run `lobslaw signal link`, then set the linked number as the channel's account")
	}
	if !validAccount(cfg.Account) {
		return nil, fmt.Errorf("signal: account %q is not an E.164 number such as +447700900123", cfg.Account)
	}
	if cfg.Spawn == nil {
		return nil, errors.New("signal: no spawner")
	}
	if cfg.RestartBackoff <= 0 {
		cfg.RestartBackoff = DefaultRestartBackoff
	}
	if cfg.MaxRestartBackoff <= 0 {
		cfg.MaxRestartBackoff = DefaultMaxRestartBackoff
	}
	cfg.MaxRestartBackoff = max(cfg.MaxRestartBackoff, cfg.RestartBackoff)
	if cfg.HealthInterval <= 0 {
		cfg.HealthInterval = DefaultHealthInterval
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Supervisor{cfg: cfg, log: cfg.Log}, nil
}

// Args is signal-cli's command line for the account: JSON-RPC on stdin
// and stdout, and no receiving until a subscribeReceive asks for it, so
// messages wait on Signal's server while nothing here can handle them.
// The account stays in argv, readable in /proc by local users: -a is the
// only way to run one account's JSON-RPC, and the number is not secret.
func (s *Supervisor) Args() []string {
	return []string{"-d", s.cfg.DataDir, "-a", s.cfg.Account, "jsonRpc", "--receive-mode=manual"}
}

// Client is the running child's client, or nil between children.
func (s *Supervisor) Client() *Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client
}

// Healthy reports whether a child is running and answered its last probe.
func (s *Supervisor) Healthy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.healthy
}

// Run keeps signal-cli running until ctx ends, then stops it and
// returns ctx's error. Losing the cluster lease is ctx ending. A failed
// preflight or data directory check before any start ends Run at once:
// restarting cannot fix either.
func (s *Supervisor) Run(ctx context.Context) error {
	backoff := s.cfg.RestartBackoff
	for {
		if err := s.check(); err != nil {
			return err
		}
		started := time.Now()
		err := s.runOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A child stopped by a failed preflight ends Run now, not after
		// a backoff spent waiting to refuse the restart.
		if cerr := s.check(); cerr != nil {
			return cerr
		}
		if time.Since(started) >= stableRun {
			backoff = s.cfg.RestartBackoff
		}
		s.log.Warn("signal-cli exited; restarting", "err", err, "backoff", backoff)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff = min(backoff*2, s.cfg.MaxRestartBackoff)
	}
}

// check runs the preflight and the data directory's checks again before
// every start: tool policies, the directory, or a directory above it may
// have changed since the last.
func (s *Supervisor) check() error {
	if s.cfg.Preflight != nil {
		if err := s.cfg.Preflight(); err != nil {
			return err
		}
	}
	dir, err := PrepareDataDir(s.cfg.DataDir, s.cfg.Forbidden)
	if err != nil {
		return err
	}
	if dir != s.cfg.DataDir {
		return fmt.Errorf("signal data directory %q now resolves to %q; a directory on its path was replaced", s.cfg.DataDir, dir)
	}
	return nil
}

// runOnce starts one child and returns when it has exited and been
// reaped, whether it died, failed its probe or ctx ended.
func (s *Supervisor) runOnce(ctx context.Context) error {
	child, err := s.cfg.Spawn(ctx, s.Args())
	if err != nil {
		return fmt.Errorf("start signal-cli: %w", err)
	}
	if child.Stderr != nil {
		go logStderr(child.Stderr, s.log)
	}
	c := newClient(child.Stdout, child.Stdin, daemonMethods, s.cfg.Account, s.log)
	s.setClient(c)
	defer s.setClient(nil)

	var serving <-chan error
	reason := s.watch(ctx, c, &serving)
	if reason != nil {
		s.stop(child, c)
	}
	<-c.Done()
	if serving != nil {
		// Events is closed by now, so Serve is returning.
		<-serving
	}
	c.Abandon()
	_ = child.Stdin.Close()
	waitErr := child.Wait()
	if reason != nil {
		return reason
	}
	if waitErr != nil {
		return waitErr
	}
	return c.Err()
}

// watch probes c until it ends by itself (nil) or must be stopped (the
// reason). The first probe waits out the JVM's start; the child is not
// healthy until it has answered, and Serve starts once it has, its
// result channel left in serving.
func (s *Supervisor) watch(ctx context.Context, c *Client, serving *<-chan error) error {
	timeout := startupTimeout
	for {
		pctx, cancel := context.WithTimeout(ctx, timeout)
		err := c.Call(pctx, methodVersion, nil, nil)
		cancel()
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, ErrClosed):
			return nil
		case err != nil:
			return fmt.Errorf("signal-cli failed its health probe: %w", err)
		}
		// Tool policies reload while the child runs; one that leaves a
		// tool unconfined must stop it, not wait for a restart.
		if s.cfg.Preflight != nil {
			if err := s.cfg.Preflight(); err != nil {
				return err
			}
		}
		s.setHealthy(true)
		timeout = healthTimeout
		if s.cfg.Serve != nil && *serving == nil {
			done := make(chan error, 1)
			go func() { done <- s.cfg.Serve(ctx, c) }()
			*serving = done
		}

		timer := time.NewTimer(s.cfg.HealthInterval)
		select {
		case <-c.Done():
			timer.Stop()
			return nil
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case err := <-*serving:
			timer.Stop()
			*serving = nil
			switch {
			case c.Err() != nil:
				// The connection ended, which closed Events.
				return nil
			case ctx.Err() != nil:
				return ctx.Err()
			case err == nil:
				err = errors.New("the receiver returned")
			}
			return fmt.Errorf("signal-cli: receiving stopped: %w", err)
		case <-timer.C:
		}
	}
}

// stop closes stdin, which ends signal-cli's JSON-RPC loop, and kills it
// if it has not exited after StopGrace.
func (s *Supervisor) stop(child *Child, c *Client) {
	s.setHealthy(false)
	c.Abandon()
	_ = child.Stdin.Close()
	timer := time.NewTimer(StopGrace)
	defer timer.Stop()
	select {
	case <-c.Done():
	case <-timer.C:
		s.log.Warn("signal-cli did not exit after its input closed; killing it", "grace", StopGrace)
		child.Kill()
	}
}

func (s *Supervisor) setClient(c *Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.client, s.healthy = c, false
}

func (s *Supervisor) setHealthy(h bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		s.healthy = h
	}
}

// logStderr logs signal-cli's diagnostics, one capped line at a time,
// at most stderrLinesPerMinute a minute, with phone numbers masked.
func logStderr(r io.Reader, log *slog.Logger) {
	br := bufio.NewReaderSize(r, maxStderrLine)
	limit := logLimit{limit: stderrLinesPerMinute, window: time.Minute}
	for {
		line, err := br.ReadSlice('\n')
		if len(line) > 0 {
			if ok, dropped := limit.allow(); ok {
				log.Info("signal-cli", "stderr", redactNumbers(trimNewline(line)), "suppressed", dropped)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return
		}
	}
}

func trimNewline(b []byte) []byte {
	if n := len(b); n > 0 && b[n-1] == '\n' {
		return b[:n-1]
	}
	return b
}

// validAccount accepts an E.164 number: a plus and 7 to 15 digits, the
// first not zero.
func validAccount(s string) bool {
	if len(s) < minE164Len || len(s) > maxE164Len || s[0] != '+' || s[1] == '0' {
		return false
	}
	for _, r := range s[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// E.164 allows up to 15 digits; 7 is the shortest national plan in use.
const (
	minE164Len = 1 + 7
	maxE164Len = 1 + 15
)
