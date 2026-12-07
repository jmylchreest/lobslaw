//go:build linux

package execretry

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// ETXTBSY is how these force a retry, and only Linux reports it.

// Each repeat attempt runs a fresh command, and per-attempt state such
// as a sandbox report pipe must be rebuilt on it, not on the original.
func TestRunWithPreparesEveryRetry(t *testing.T) {
	t.Parallel()
	busy := writeBusyBinary(t)
	cmd := exec.Command(busy.Name())
	// As the sandbox rewrite leaves it: argv[0] is not a PATH name.
	cmd.Args[0] = "lobslaw-not-on-path"
	var seen []*exec.Cmd
	err := RunWith(context.Background(), cmd, func(c *exec.Cmd) error {
		seen = append(seen, c)
		if len(seen) == 2 {
			// The writer goes, so the third attempt can exec.
			_ = busy.Close()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RunWith = %v", err)
	}
	if len(seen) != 2 || seen[0] == cmd || seen[1] == seen[0] {
		t.Errorf("beforeRetry saw %d commands, want 2 distinct fresh ones", len(seen))
	}
}

func TestRunWithStopsWhenPreparationFails(t *testing.T) {
	t.Parallel()
	busy := writeBusyBinary(t)
	want := errors.New("no pipe")
	calls := 0
	err := RunWith(context.Background(), exec.Command(busy.Name()), func(*exec.Cmd) error {
		calls++
		return want
	})
	if !errors.Is(err, want) || calls != 1 {
		t.Errorf("RunWith = %v after %d calls, want %v after 1", err, calls, want)
	}
}

// writeBusyBinary copies /bin/true and keeps it open for writing, which
// is what makes execve fail with ETXTBSY.
func writeBusyBinary(t *testing.T) *os.File {
	t.Helper()
	truePath, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true binary")
	}
	data, err := os.ReadFile(truePath)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(t.TempDir(), "busy"), os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}
