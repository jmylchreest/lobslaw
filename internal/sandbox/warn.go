package sandbox

import (
	"log/slog"
	"sync"
)

// OnceWarner logs each key at WARN at most once in its lifetime. A
// package-level one gives once per process: a host without Landlock
// would otherwise log on every tool call.
type OnceWarner struct{ seen sync.Map }

// Warn logs msg unless key has been seen, and reports whether it logged.
func (o *OnceWarner) Warn(log *slog.Logger, key, msg string, args ...any) bool {
	if _, seen := o.seen.LoadOrStore(key, struct{}{}); seen {
		return false
	}
	log.Warn(msg, args...)
	return true
}

var degradedWarnings OnceWarner

// WarnDegraded logs once per process for each (tool, mechanism) the
// tool's policy asked for and the report does not show as applied.
func WarnDegraded(log *slog.Logger, tool string, rep EnforcementReport) {
	warnDegraded(&degradedWarnings, log, tool, rep)
}

func warnDegraded(o *OnceWarner, log *slog.Logger, tool string, rep EnforcementReport) {
	for _, mech := range rep.Missing {
		args := []any{"tool", tool, "mechanism", mech}
		if rep.Error != "" {
			args = append(args, "err", rep.Error)
		}
		o.Warn(log, tool+"\x00"+mech, "sandbox: tool ran with less confinement than its policy asks for", args...)
	}
}
