package signalcli

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestRedactNumbersMasksEveryE164Number(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Envelope from: +447700900999 (device: 1) to +447700900123": "Envelope from: +[number] (device: 1) to +[number]",
		"WARN Unregistered user +15551234567":                       "WARN Unregistered user +[number]",
		"retry in +5s, 12345678 bytes, +123456":                     "retry in +5s, 12345678 bytes, +123456",
		"+":                                                         "+",
	} {
		if got := redactNumbers([]byte(in)); got != want {
			t.Errorf("redactNumbers(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStderrIsMaskedAndRateLimited(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	in := strings.Repeat("message from +447700900999\n", stderrLinesPerMinute+5)
	logStderr(strings.NewReader(in), log)
	out := buf.String()
	if strings.Contains(out, "447700900999") {
		t.Fatalf("a phone number reached the log:\n%s", out)
	}
	if n := strings.Count(out, "\n"); n != stderrLinesPerMinute {
		t.Fatalf("%d lines logged in a minute, want %d", n, stderrLinesPerMinute)
	}
}

func TestLogLimitReportsWhatItDropped(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l := logLimit{limit: 1, window: time.Minute}
		if ok, _ := l.allow(); !ok {
			t.Fatal("first line refused")
		}
		for range 3 {
			if ok, _ := l.allow(); ok {
				t.Fatal("line over the limit allowed")
			}
		}
		time.Sleep(time.Minute)
		if ok, dropped := l.allow(); !ok || dropped != 3 {
			t.Fatalf("next window: ok=%v dropped=%d, want true 3", ok, dropped)
		}
	})
}
