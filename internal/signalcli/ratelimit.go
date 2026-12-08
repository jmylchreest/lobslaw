package signalcli

import (
	"sync"
	"time"
)

// logLimit lets limit log lines through per window and counts the rest,
// so a child that floods stderr or bad frames cannot flood the node's log.
type logLimit struct {
	limit  int
	window time.Duration

	mu      sync.Mutex
	start   time.Time
	used    int
	dropped int
}

// allow reports whether to log a line now and, when it does, how many
// were dropped since the last one it let through.
func (l *logLimit) allow() (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now(); now.Sub(l.start) >= l.window {
		l.start, l.used = now, 0
	}
	if l.used >= l.limit {
		l.dropped++
		return false, 0
	}
	l.used++
	dropped := l.dropped
	l.dropped = 0
	return true, dropped
}

// redactNumbers masks each run of a plus and seven or more digits, the
// shape of an E.164 number: signal-cli's diagnostics name the bot and
// the people writing to it.
func redactNumbers(b []byte) string {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		if b[i] == '+' {
			j := i + 1
			for j < len(b) && b[j] >= '0' && b[j] <= '9' {
				j++
			}
			if j-i-1 >= minE164Len-1 {
				out = append(out, "+[number]"...)
				i = j
				continue
			}
		}
		out = append(out, b[i])
		i++
	}
	return string(out)
}
