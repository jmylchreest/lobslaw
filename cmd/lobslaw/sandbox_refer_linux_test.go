//go:build linux

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// Package caches (npm's cacache, uv) link and rename between their own
// directories; without Landlock's refer right that is EXDEV. Refer stays
// inside the write grant: nothing links out to a read-only directory.
func TestWriteMountsLinkAndRenameAcrossTheirDirectories(t *testing.T) {
	if sandbox.Probe().LandlockABIVersion < 2 {
		t.Skip("refer needs Landlock ABI 2")
	}
	bin := buildHelperBinary(t)
	rw, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ro, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := sandbox.Policy{NoNewPrivs: true, Mounts: []sandbox.PolicyMount{
		{Path: rw, Read: true, Write: true},
		{Path: ro, Read: true},
	}}
	p, err := base.WithPresets("system-libs", "devices")
	if err != nil {
		t.Fatal(err)
	}
	script := `cd "$1" && mkdir a b && echo x > a/f &&
r() { "$@" 2>/dev/null && echo ok || echo denied; }
echo "link=$(r ln a/f b/f) rename=$(r mv a/f b/g) out=$(r ln b/g "$2/f")"`
	cmd := exec.Command("/bin/sh", "-c", script, "sh", rw, ro)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	conf, err := sandbox.Apply(cmd, &p)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Path = bin
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	rep := conf.Report()
	if runErr != nil || rep.LandlockABI == 0 {
		t.Fatalf("run = %v, report = %s\n%s", runErr, rep, out.String())
	}
	if got := strings.TrimSpace(out.String()); got != "link=ok rename=ok out=denied" {
		t.Errorf("confined process: %q", got)
	}
	if _, err := os.Stat(filepath.Join(ro, "f")); err == nil {
		t.Error("SECURITY: a file was linked into a read-only directory")
	}
}
