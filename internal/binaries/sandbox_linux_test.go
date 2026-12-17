//go:build linux

package binaries

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// The sandbox reexecs the test binary as its helper, as the node binary does.
func init() {
	sandbox.RunHelper(os.Args[1:], nil)
}

// confinedDirs makes a prefix under /tmp and a "data" dir under /var/tmp, which the policy never lists.
func confinedDirs(t *testing.T) (prefix, data string) {
	t.Helper()
	data, err := os.MkdirTemp("/var/tmp", "lw-data-")
	if err != nil {
		t.Skipf("no writable /var/tmp for the outside-the-policy dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(data) })
	prefix = filepath.Join(t.TempDir(), "prefix")
	if err := os.Mkdir(prefix, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "memory.key"), []byte("topsecret"), 0o600); err != nil {
		t.Fatal(err)
	}
	return prefix, data
}

func requireLandlock(t *testing.T, err error, out string) {
	t.Helper()
	if err != nil && strings.Contains(err.Error(), "landlock is required") {
		t.Skipf("kernel cannot enforce Landlock here: %v", err)
	}
	_ = out
}

func TestSandboxRunnerConfinesInstallers(t *testing.T) {
	prefix, data := confinedDirs(t)
	r := sandboxRunner{prefix: prefix}
	env := installEnv(prefix, nil)
	ctx := context.Background()

	out, err := r.Run(ctx, "/bin/sh", []string{"-c", "echo ok > " + prefix + "/f && cat " + prefix + "/f"}, env)
	requireLandlock(t, err, out)
	if err != nil || !strings.Contains(out, "ok") {
		t.Fatalf("write inside prefix: out=%q err=%v", out, err)
	}

	for _, script := range []string{"cat " + data + "/memory.key", "cat /proc/" + strconv.Itoa(os.Getpid()) + "/environ >/dev/null"} {
		if out, err := (ShellRunner{}).Run(ctx, "/bin/sh", []string{"-c", script}, env); err != nil {
			t.Fatalf("control %q fails even unsandboxed: %v (%s)", script, err, out)
		}
	}

	for name, script := range map[string]string{
		"write outside prefix": "echo x > " + data + "/new",
		"read data dir":        "cat " + data + "/memory.key",
		"read node environ":    "cat /proc/" + strconv.Itoa(os.Getpid()) + "/environ",
		"write to home":        "echo x > /root/.x",
	} {
		t.Run(name, func(t *testing.T) {
			out, err := r.Run(ctx, "/bin/sh", []string{"-c", script}, env)
			if err == nil {
				t.Fatalf("command succeeded under the policy, output %q", out)
			}
			if strings.Contains(out, "topsecret") {
				t.Fatalf("secret leaked: %q", out)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(data, "new")); err == nil {
		t.Error("file was created outside the prefix")
	}
}

func TestSandboxRunnerEnvHasNoSecrets(t *testing.T) {
	setSecrets(t)
	prefix, _ := confinedDirs(t)
	out, err := sandboxRunner{prefix: prefix}.Run(context.Background(), "/usr/bin/env", nil, installEnv(prefix, nil))
	requireLandlock(t, err, out)
	if err != nil {
		t.Fatalf("env: %v (%s)", err, out)
	}
	for _, n := range secretNames {
		if strings.Contains(out, n) {
			t.Errorf("%s visible inside the sandbox", n)
		}
	}
	if strings.Contains(out, "LOBSLAW_SANDBOX") && strings.Contains(out, "POLICY") {
		t.Logf("note: helper policy variable visible in child env")
	}
}
