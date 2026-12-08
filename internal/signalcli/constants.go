package signalcli

import "time"

const (
	// MaxFrameBytes caps one line from signal-cli. Attachments arrive as
	// file references, not inline data, so a legitimate frame is a few
	// kilobytes; the cap only bounds what a hostile child can make the
	// node buffer.
	MaxFrameBytes = 1 << 20

	// eventBuffer is how many decoded envelopes wait for the consumer.
	// When it is full the reader stops reading, which leaves the rest in
	// signal-cli's pipe rather than dropping them.
	eventBuffer = 64

	// DefaultCallTimeout bounds a call whose context has no deadline.
	DefaultCallTimeout = 30 * time.Second

	// DefaultRestartBackoff is the first wait after signal-cli exits; it
	// doubles on each consecutive failure up to the configured maximum.
	DefaultRestartBackoff = time.Second
	// DefaultMaxRestartBackoff caps the wait between restarts.
	DefaultMaxRestartBackoff = 5 * time.Minute
	// stableRun is how long a child must stay up before its exit counts
	// as a fresh failure rather than the next in a crash loop.
	stableRun = time.Minute

	// DefaultHealthInterval is how often a running child is probed.
	DefaultHealthInterval = 30 * time.Second
	// startupTimeout bounds the first probe, which waits for the JVM to
	// start; on a Pi-class host that takes tens of seconds.
	startupTimeout = 2 * time.Minute
	// healthTimeout bounds one probe; a child that cannot answer a local
	// call in this time is wedged and is restarted.
	healthTimeout = 10 * time.Second

	// StopGrace is how long the child gets to exit after its stdin
	// closes before it is killed.
	StopGrace = 10 * time.Second

	// maxStderrLine caps one logged line of signal-cli's stderr.
	maxStderrLine = 4096

	// stderrLinesPerMinute caps how much of signal-cli's stderr is logged.
	stderrLinesPerMinute = 30
)
