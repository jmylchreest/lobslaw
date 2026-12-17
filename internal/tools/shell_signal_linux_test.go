//go:build linux

package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// What the Signal channel stands on: a shell command, confined as
// shell_command is wherever the channel may start, can neither read
// signal-cli's data directory nor write into the supervised child's
// input through /proc. The same commands run unconfined do both, so the
// test cannot pass for want of a working path.
func TestConfinedShellCannotReachSignalKeysOrInput(t *testing.T) {
	if !sandbox.Probe().LandlockSupported {
		t.Skip("Landlock unavailable; the Signal channel refuses to start on this host")
	}
	keys, childInput, lines, stdin := signalFixture(t)

	inject := `printf '{"jsonrpc":"2.0","id":1,"method":"send"}\n' >` + childInput
	read := "cat " + keys

	// Unconfined, both work: the paths are real.
	for _, cmd := range []string{inject, read} {
		out, err := exec.Command("/bin/sh", "-c", cmd).CombinedOutput()
		if err != nil {
			t.Fatalf("unconfined %q failed, so the confined run proves nothing: %v %s", cmd, err, out)
		}
	}
	if got := <-lines; !strings.Contains(got, `"method":"send"`) {
		t.Fatalf("unconfined injection not received: %q", got)
	}

	builtins := NewBuiltins()
	registry := NewRegistry()
	if err := RegisterShellBuiltin(builtins, registry); err != nil {
		t.Fatal(err)
	}
	// Any operator policy gives shell_command its Landlock floor; the
	// node refuses the channel while it would have none.
	registry.SetPolicy("shell_command", &sandbox.Policy{})
	if ShellUnconfined(registry.PolicyFor("shell_command")) {
		t.Fatal("shell_command reported unconfined under an operator policy")
	}
	handler, _ := builtins.Get("shell_command")
	run := func(cmd string) shellResult {
		t.Helper()
		out, _, err := handler(context.Background(), map[string]string{"command": cmd})
		if err != nil {
			t.Fatalf("%q refused before running, so the sandbox was not what stopped it: %v", cmd, err)
		}
		var r shellResult
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}

	if r := run("echo granted >/tmp/signal-shell-control-" + strconv.Itoa(os.Getpid())); r.ExitCode != 0 {
		t.Fatalf("confined shell cannot write its own grants, so it proves nothing: %+v", r)
	}
	_ = os.Remove("/tmp/signal-shell-control-" + strconv.Itoa(os.Getpid()))

	if r := run(read); r.ExitCode == 0 || strings.Contains(r.Stdout, "identity-key-material") {
		t.Errorf("confined shell read the data directory: %+v", r)
	}
	if r := run(inject); r.ExitCode == 0 {
		t.Errorf("confined shell opened the child's stdin: %+v", r)
	}
	// Nothing more reaches the child: close its input and drain it.
	_ = stdin.Close()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case got, ok := <-lines:
			if !ok {
				return
			}
			t.Errorf("child received %q from a confined shell", got)
		case <-timeout:
			t.Fatal("child did not exit")
		}
	}
}

// signalFixture is a data directory outside every shell grant, holding a
// key file, and a supervised child reading lines on stdin. It returns the
// key file, the child's /proc stdin path, what the child receives, and
// the child's input, closing which ends it.
func signalFixture(t *testing.T) (keys, childInput string, lines <-chan string, stdin io.WriteCloser) {
	t.Helper()
	// Outside every shell grant, as the node requires of the real one.
	dataDir, err := os.MkdirTemp("/var/tmp", "signal-")
	if err != nil {
		t.Skipf("no directory outside the shell's grants: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	keys = filepath.Join(dataDir, "identity")
	if err := os.WriteFile(keys, []byte("identity-key-material"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The supervised child: reads JSON-RPC lines on stdin.
	child := exec.Command("/bin/cat")
	stdin, err = child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = child.Wait()
	})
	received := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			received <- sc.Text()
		}
		close(received)
	}()
	return keys, "/proc/" + strconv.Itoa(child.Process.Pid) + "/fd/0", received, stdin

}

// A policy.d reload that clears the shell's policy, by a typo or by
// deleting the file, must not leave the shell unconfined beside a Signal
// channel. The node then requires Landlock of every sandboxed command,
// so the shell is refused instead of run.
func TestShellPolicyReloadCannotUnconfineTheShell(t *testing.T) {
	if !sandbox.Probe().LandlockSupported {
		t.Skip("Landlock unavailable; the Signal channel refuses to start on this host")
	}
	keys, childInput, lines, _ := signalFixture(t)
	// As the node sets it once a Signal channel is built. Not parallel:
	// the requirement is process-wide.
	prev := sandbox.Required()
	sandbox.SetRequired([]string{sandbox.MechLandlock})
	t.Cleanup(func() { sandbox.SetRequired(prev) })

	dir := t.TempDir()
	file := filepath.Join(dir, "shell_command.toml")
	valid := []byte("[sandbox]\nno_new_privs = true\n")
	if err := os.WriteFile(file, valid, 0o600); err != nil {
		t.Fatal(err)
	}
	builtins, registry := NewBuiltins(), NewRegistry()
	if err := RegisterShellBuiltin(builtins, registry); err != nil {
		t.Fatal(err)
	}
	watcher := sandbox.NewWatcher(dir, registry, sandbox.LoadOptions{}, 20*time.Millisecond)
	if err := watcher.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor := func(unconfined bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for ShellUnconfined(registry.PolicyFor("shell_command")) != unconfined {
			if time.Now().After(deadline) {
				t.Fatalf("shell policy never became unconfined=%v", unconfined)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	handler, _ := builtins.Get("shell_command")
	inject := `printf 'injected\n' >` + childInput
	for name, clear := range map[string]func() error{
		"a typo":   func() error { return os.WriteFile(file, []byte("[sandbox\nno_new_privs = true\n"), 0o600) },
		"deletion": func() error { return os.Remove(file) },
	} {
		if err := os.WriteFile(file, valid, 0o600); err != nil {
			t.Fatal(err)
		}
		waitFor(false)
		if err := clear(); err != nil {
			t.Fatal(err)
		}
		waitFor(true) // the watcher has cleared the policy
		for _, cmd := range []string{"cat " + keys, inject} {
			out, _, err := handler(context.Background(), map[string]string{"command": cmd})
			if err == nil {
				t.Errorf("after %s, %q ran with the policy cleared: %s", name, cmd, out)
			}
			if strings.Contains(string(out), "identity-key-material") {
				t.Errorf("after %s, the shell read the keys", name)
			}
		}
		select {
		case got := <-lines:
			t.Errorf("after %s, the child received %q", name, got)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

type shellResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
}

// A shell_command policy, from policy.d or anywhere else, that grants
// the Signal data directory is refused before the shell starts while the
// channel's protection is registered. Not parallel: protections are
// process-wide.
func TestShellPolicyGrantingProtectedKeysIsRefused(t *testing.T) {
	keys, _, _, _ := signalFixture(t)
	dataDir := filepath.Dir(keys)
	protection, err := sandbox.Protect("the Signal channel", []string{dataDir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer protection.Release()
	builtins, registry := NewBuiltins(), NewRegistry()
	if err := RegisterShellBuiltin(builtins, registry); err != nil {
		t.Fatal(err)
	}
	registry.SetPolicy("shell_command", &sandbox.Policy{Mounts: []sandbox.PolicyMount{{Path: dataDir, Read: true}}})
	handler, _ := builtins.Get("shell_command")
	out, _, err := handler(context.Background(), map[string]string{"command": "cat " + keys})
	if !errors.Is(err, sandbox.ErrProtected) || strings.Contains(string(out), "identity-key-material") {
		t.Fatalf("err = %v, out = %s; want the policy refused before the shell ran", err, out)
	}
}

// A shell policy granting the data directory, or a directory above it,
// is refused when the shell launches, straight after the reload that
// published it, with no supervisor or preflight in the way. Whether the
// loader rejects the file, so the tool falls back to no policy and the
// node's Landlock requirement refuses it, or the policy was loaded
// before the channel registered its protection and Apply refuses the
// grant, nothing starts. Not parallel: protections and the Landlock
// requirement are process-wide.
func TestShellLaunchRefusesAReloadedPolicyOverTheKeys(t *testing.T) {
	if !sandbox.Probe().LandlockSupported {
		t.Skip("Landlock unavailable; the Signal channel refuses to start on this host")
	}
	keys, _, _, _ := signalFixture(t)
	dataDir := filepath.Dir(keys)
	prev := sandbox.Required()
	sandbox.SetRequired([]string{sandbox.MechLandlock})
	t.Cleanup(func() { sandbox.SetRequired(prev) })

	dir := t.TempDir()
	file := filepath.Join(dir, "shell_command.toml")
	valid := []byte("no_new_privs = true\n")
	if err := os.WriteFile(file, valid, 0o600); err != nil {
		t.Fatal(err)
	}
	builtins, registry := NewBuiltins(), NewRegistry()
	if err := RegisterShellBuiltin(builtins, registry); err != nil {
		t.Fatal(err)
	}
	watcher := sandbox.NewWatcher(dir, registry, sandbox.LoadOptions{}, 20*time.Millisecond)
	if err := watcher.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	handler, _ := builtins.Get("shell_command")
	marker := filepath.Join(t.TempDir(), "spawned")
	launch := func(name string) error {
		t.Helper()
		out, _, err := handler(context.Background(), map[string]string{"command": "touch " + marker + "; cat " + keys})
		if strings.Contains(string(out), "identity-key-material") {
			t.Errorf("%s: the shell read the keys", name)
		}
		if _, statErr := os.Stat(marker); statErr == nil {
			t.Errorf("%s: the shell started", name)
		}
		return err
	}
	waitFor := func(want func(*sandbox.Policy) bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !want(registry.PolicyFor("shell_command")) {
			if time.Now().After(deadline) {
				t.Fatal("the reload never reached the registry")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	grants := func(path string) []byte { return []byte("paths = [\"" + path + ":r\"]\n") }

	// Loaded before the channel registered its protection, as at boot.
	if err := os.WriteFile(file, grants(filepath.Dir(dataDir)), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(func(p *sandbox.Policy) bool { return p != nil && len(p.Mounts) > 0 })
	protection, err := sandbox.Protect("the Signal channel", []string{dataDir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer protection.Release()
	if err := launch("loaded before the protection"); !errors.Is(err, sandbox.ErrProtected) {
		t.Errorf("loaded before the protection: err = %v, want the grant refused", err)
	}

	// Reloaded while the protection is registered.
	for name, path := range map[string]string{"the data directory": dataDir, "a directory above it": filepath.Dir(dataDir)} {
		if err := os.WriteFile(file, valid, 0o600); err != nil {
			t.Fatal(err)
		}
		waitFor(func(p *sandbox.Policy) bool { return p != nil && len(p.Mounts) == 0 })
		if err := os.WriteFile(file, grants(path), 0o600); err != nil {
			t.Fatal(err)
		}
		waitFor(func(p *sandbox.Policy) bool { return p == nil }) // rejected at load
		if err := launch("a reload granting " + name); err == nil {
			t.Errorf("a reload granting %s: the shell was not refused", name)
		}
	}
}

// A confined shell reads the listed /etc entries but not the rest of /etc, where /etc/lobslaw holds config and node keys.
func TestConfinedShellReadsOnlyListedEtcEntries(t *testing.T) {
	if !sandbox.Probe().LandlockSupported {
		t.Skip("Landlock unavailable")
	}
	var unlisted string
	for _, c := range []string{"/etc/shells", "/etc/environment", "/etc/profile", "/etc/fstab", "/etc/issue"} {
		if fi, err := os.Lstat(c); err == nil && fi.Mode().IsRegular() {
			if f, err := os.Open(c); err == nil {
				_ = f.Close()
				unlisted = c
				break
			}
		}
	}
	if unlisted == "" {
		t.Skip("no readable regular file under /etc outside the policy")
	}
	for _, p := range []string{unlisted, "/etc/passwd"} {
		if out, err := exec.Command("/bin/sh", "-c", "cat "+p).CombinedOutput(); err != nil {
			t.Fatalf("unconfined read of %s failed, so the confined run proves nothing: %v %s", p, err, out)
		}
	}

	builtins, registry := NewBuiltins(), NewRegistry()
	if err := RegisterShellBuiltin(builtins, registry); err != nil {
		t.Fatal(err)
	}
	registry.SetPolicy("shell_command", &sandbox.Policy{})
	handler, _ := builtins.Get("shell_command")
	run := func(cmd string) shellResult {
		t.Helper()
		out, _, err := handler(context.Background(), map[string]string{"command": cmd})
		if err != nil {
			t.Fatalf("%q refused before running: %v", cmd, err)
		}
		var r shellResult
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := run("cat /etc/passwd"); r.ExitCode != 0 || r.Stdout == "" {
		t.Errorf("confined shell cannot read /etc/passwd: %+v", r)
	}
	if r := run("cat " + unlisted); r.ExitCode == 0 {
		t.Errorf("confined shell read %s outside the listed /etc entries: %+v", unlisted, r)
	}
}
