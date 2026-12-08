//go:build linux

package tools

import (
	"bufio"
	"context"
	"encoding/json"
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
	// Outside every shell grant, as the node requires of the real one.
	dataDir, err := os.MkdirTemp("/var/tmp", "signal-")
	if err != nil {
		t.Skipf("no directory outside the shell's grants: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	keys := filepath.Join(dataDir, "identity")
	if err := os.WriteFile(keys, []byte("identity-key-material"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The supervised child: reads JSON-RPC lines on stdin.
	child := exec.Command("/bin/cat")
	stdin, err := child.StdinPipe()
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
	lines := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	childInput := "/proc/" + strconv.Itoa(child.Process.Pid) + "/fd/0"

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

type shellResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
}
