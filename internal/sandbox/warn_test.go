package sandbox

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestWarnDegradedOncePerToolAndMechanism(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	var once OnceWarner
	rep := EnforcementReport{Sandboxed: true, Missing: []string{MechLandlock, MechSeccomp}}

	warnDegraded(&once, log, "git", rep)
	warnDegraded(&once, log, "git", rep)
	warnDegraded(&once, log, "curl", EnforcementReport{Sandboxed: true, Missing: []string{MechLandlock}})
	warnDegraded(&once, log, "ls", EnforcementReport{Sandboxed: true})

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 WARNs (git landlock, git seccomp, curl landlock), got %d:\n%s", len(lines), buf.String())
	}
	for i, want := range []string{"tool=git mechanism=landlock", "tool=git mechanism=seccomp", "tool=curl mechanism=landlock"} {
		if !strings.Contains(lines[i], "level=WARN") || !strings.Contains(lines[i], want) {
			t.Errorf("line %d = %q, want WARN with %q", i, lines[i], want)
		}
	}
}
