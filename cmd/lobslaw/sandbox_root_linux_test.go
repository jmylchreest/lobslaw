//go:build linux

package main

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/sandbox/sandboxtest"
)

// rootPolicy is a tool's usual shape: its own user and process
// namespaces, the system libraries to run a shell, /dev/null, and the
// given grants.
func rootPolicy(grants ...sandbox.PolicyMount) *sandbox.Policy {
	p := &sandbox.Policy{
		NoNewPrivs: true,
		Namespaces: sandbox.NamespaceSet{User: true, PID: true, IPC: true, UTS: true},
	}
	for _, dir := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64"} {
		p.Mounts = append(p.Mounts, sandbox.PolicyMount{Path: dir, Read: true, Exec: true})
	}
	p.Mounts = append(p.Mounts, sandbox.PolicyMount{Path: "/dev/null", Read: true, Write: true})
	p.Mounts = append(p.Mounts, grants...)
	return p
}

// runConfinedIn runs argv confined by p with dir as its working directory.
func runConfinedIn(t *testing.T, bin, dir string, p *sandbox.Policy, env []string, argv ...string) (sandbox.EnforcementReport, string) {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=/usr/sbin:/usr/bin:/bin"}, env...)
	conf, err := sandbox.Apply(cmd, p)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Path = bin
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	rep := conf.Report()
	if runErr != nil {
		t.Fatalf("run: %v\n%s", runErr, out.String())
	}
	return rep, out.String()
}

// hostSecret is a file in a directory no grant covers, somewhere other
// than /tmp, which tools are routinely given.
func hostSecret(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/var/tmp", "lobslaw-root-secret-")
	if err != nil {
		t.Skipf("no /var/tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	file := filepath.Join(dir, "secret")
	if err := os.WriteFile(file, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func probeScript(secret, rw, ro string) string {
	return `
t() { test -e "$1" && echo "$2=visible" || echo "$2=absent"; }
t /etc/passwd etc
t ` + secret + ` secret
t ` + filepath.Dir(secret) + ` secretdir
cat ` + ro + `/file >/dev/null 2>&1 && echo ro-read=ok || echo ro-read=denied
echo x > ` + ro + `/new 2>/dev/null && echo ro-write=yes || echo ro-write=no
echo x > ` + rw + `/new 2>/dev/null && echo rw-write=ok || echo rw-write=denied
touch /stray 2>/dev/null && echo root-write=yes || echo root-write=no
echo "cwd=$(pwd)"
`
}

func wantLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(out, l+"\n") {
			t.Errorf("missing %q in:\n%s", l, out)
		}
	}
}

func grantDirs(t *testing.T) (rw, ro string) {
	t.Helper()
	rw, ro = t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(ro, "file"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	return rw, ro
}

// With Landlock switched off, the private root alone hides what was
// not granted and keeps read-only grants read-only.
func TestPrivateRootHidesWhatIsNotGranted(t *testing.T) {
	sandboxtest.RequireMountNS(t)
	bin := buildHelperBinary(t, "sandboxtesthooks")
	secret := hostSecret(t)
	rw, ro := grantDirs(t)
	p := rootPolicy(sandbox.PolicyMount{Path: rw, Read: true, Write: true}, sandbox.PolicyMount{Path: ro, Read: true})

	rep, out := runConfinedIn(t, bin, rw, p, []string{"LOBSLAW_TEST_LANDLOCK_OFF=1"}, "/bin/sh", "-c", probeScript(secret, rw, ro))
	wantLines(t, out, "etc=absent", "secret=absent", "secretdir=absent", "ro-read=ok", "ro-write=no", "rw-write=ok", "root-write=no", "cwd="+rw)
	if !rep.PrivateRoot || rep.LandlockABI != 0 || !strings.Contains(rep.String(), "private_root") {
		t.Errorf("report = %+v (%s), want a private root and no Landlock", rep, rep)
	}
}

// Both layers together: the same view, with Landlock as the second.
func TestPrivateRootUnderLandlock(t *testing.T) {
	sandboxtest.RequireMountNS(t)
	if !landlockSupported(t) {
		t.Skip("kernel has no Landlock")
	}
	bin := buildHelperBinary(t)
	secret := hostSecret(t)
	rw, ro := grantDirs(t)
	p := rootPolicy(sandbox.PolicyMount{Path: rw, Read: true, Write: true}, sandbox.PolicyMount{Path: ro, Read: true})

	rep, out := runConfinedIn(t, bin, rw, p, nil, "/bin/sh", "-c", probeScript(secret, rw, ro))
	wantLines(t, out, "etc=absent", "secret=absent", "secretdir=absent", "ro-read=ok", "ro-write=no", "rw-write=ok", "root-write=no", "cwd="+rw)
	if !rep.PrivateRoot || rep.LandlockABI == 0 || len(rep.Missing) != 0 {
		t.Errorf("report = %+v (%s), want a private root under Landlock", rep, rep)
	}
}

// A grant that is a symlink appears at its own path, holding what it
// points at, as Landlock's rule on it already allows.
func TestPrivateRootFollowsAGrantedSymlink(t *testing.T) {
	sandboxtest.RequireMountNS(t)
	bin := buildHelperBinary(t)
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("via-link"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	p := rootPolicy(sandbox.PolicyMount{Path: link, Read: true})

	rep, out := runConfinedIn(t, bin, "/", p, nil, "/bin/cat", link)
	if out != "via-link" || !rep.PrivateRoot {
		t.Errorf("through the link: %q, report %+v", out, rep)
	}
}

// A policy with no paths has nothing to build a root from, so it keeps
// the host's tree, as before.
func TestNoPathsNoPrivateRoot(t *testing.T) {
	sandboxtest.RequireMountNS(t)
	bin := buildHelperBinary(t)
	p := &sandbox.Policy{NoNewPrivs: true, Namespaces: sandbox.NamespaceSet{User: true, PID: true}}

	rep, out := runConfinedIn(t, bin, "/", p, nil, "/bin/sh", "-c", `test -e /etc/passwd && echo etc=visible`)
	if !strings.Contains(out, "etc=visible") || rep.PrivateRoot {
		t.Errorf("out %q, report %+v; a paths-free policy must keep the host tree", out, rep)
	}
}

// A grant inside another keeps its own access, and one reached through a
// symlink inside another grant is mounted where the link leads.
func TestPrivateRootNestsGrants(t *testing.T) {
	sandboxtest.RequireMountNS(t)
	bin := buildHelperBinary(t, "sandboxtesthooks")
	parent, outside := t.TempDir(), t.TempDir()
	inner := filepath.Join(parent, "inner")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(parent, "link")); err != nil {
		t.Fatal(err)
	}
	p := rootPolicy(
		sandbox.PolicyMount{Path: parent, Read: true},
		sandbox.PolicyMount{Path: inner, Read: true, Write: true},
		sandbox.PolicyMount{Path: filepath.Join(parent, "link"), Read: true, Write: true},
	)

	rep, out := runConfinedIn(t, bin, "/", p, []string{"LOBSLAW_TEST_LANDLOCK_OFF=1"}, "/bin/sh", "-c", `
echo x > `+parent+`/new 2>/dev/null && echo parent-write=yes || echo parent-write=no
echo x > `+inner+`/new 2>/dev/null && echo inner-write=ok || echo inner-write=denied
echo x > `+parent+`/link/new 2>/dev/null && echo link-write=ok || echo link-write=denied
`)
	wantLines(t, out, "parent-write=no", "inner-write=ok", "link-write=ok")
	if !rep.PrivateRoot {
		t.Errorf("report = %+v, want a private root", rep)
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); err != nil {
		t.Errorf("write through the link did not reach its target: %v", err)
	}
}

// A policy built from presets holds canonical paths, as a stdio MCP
// server's does. The names its tools use still resolve: /lib on a
// merged-/usr host, and any other host symlink that leads into the root.
func TestPrivateRootRunsAPresetPolicy(t *testing.T) {
	sandboxtest.RequireMountNS(t)
	bin := buildHelperBinary(t)
	sh, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	// Outside every grant, so only links the root recreates are there.
	dir, secret := filepath.Dir(hostSecret(t)), hostSecret(t)
	scratch := filepath.Join(t.TempDir(), "scratch")
	if err := os.Mkdir(filepath.Join(dir, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "real", "file"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scratch, []byte("tmp"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"alias": "real", "stray": filepath.Dir(secret)} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	base := sandbox.SubprocessPolicy{ExecDirs: []string{filepath.Dir(sh)}}.Build()
	base.Mounts = append(base.Mounts, sandbox.PolicyMount{Path: filepath.Join(dir, "real"), Read: true})
	p, err := base.WithPresets("system-libs", "system-certs", "dns", "tmp", "devices")
	if err != nil {
		t.Fatal(err)
	}

	rep, out := runConfinedIn(t, bin, "/", &p, nil, sh, "-c", `
cat `+dir+`/alias/file && echo alias=ok
cat `+scratch+` && echo scratch=ok
test -L `+dir+`/stray && echo stray=visible || echo stray=absent
echo x >/dev/null && echo devnull=ok
`)
	wantLines(t, out, "okalias=ok", "tmpscratch=ok", "stray=absent", "devnull=ok")
	if !rep.PrivateRoot {
		t.Errorf("report = %+v, want a private root", rep)
	}
}

// Landlock can't stop a connect to a Unix socket at a path; the private
// root can, by leaving the socket out. A socket in a granted directory
// still answers.
func TestPrivateRootHidesUngrantedSockets(t *testing.T) {
	sandboxtest.RequireMountNS(t)
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to connect with")
	}
	python, err = filepath.EvalSymlinks(python)
	if err != nil {
		t.Fatal(err)
	}
	bin := buildHelperBinary(t)
	granted := t.TempDir()
	outside := filepath.Dir(hostSecret(t))
	for _, dir := range []string{granted, outside} {
		l, err := net.Listen("unix", filepath.Join(dir, "sock"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
	}
	p := rootPolicy(sandbox.PolicyMount{Path: granted, Read: true, Write: true})
	p.Mounts = append(p.Mounts, sandbox.PolicyMount{Path: filepath.Dir(python), Read: true, Exec: true})

	connect := `import socket, sys
for name, path in (("granted", sys.argv[1]), ("outside", sys.argv[2])):
    s = socket.socket(socket.AF_UNIX)
    try:
        s.connect(path)
        print(name + "=connected")
    except OSError:
        print(name + "=refused")
`
	rep, out := runConfinedIn(t, bin, "/", p, nil, python, "-c", connect, filepath.Join(granted, "sock"), filepath.Join(outside, "sock"))
	wantLines(t, out, "granted=connected", "outside=refused")
	if !rep.PrivateRoot || rep.LandlockABI == 0 && landlockSupported(t) {
		t.Errorf("report = %+v (%s), want a private root under Landlock", rep, rep)
	}
}

// A tool granted /dev/shm gets a tmpfs of its own there. It sees none of
// the host's shared memory, and what it writes stays out of the host's,
// so a tool shares no shm_open names with the node, other tools or a
// sandboxed daemon such as signal-cli.
func TestPrivateRootGivesAToolItsOwnSharedMemory(t *testing.T) {
	sandboxtest.RequireMountNS(t)
	bin := buildHelperBinary(t)
	hostFile, err := os.CreateTemp("/dev/shm", "lobslaw-host-")
	if err != nil {
		t.Skipf("no writable /dev/shm on this host: %v", err)
	}
	_ = hostFile.Close()
	t.Cleanup(func() { _ = os.Remove(hostFile.Name()) })
	toolFile := filepath.Join("/dev/shm", filepath.Base(hostFile.Name())+"-tool")
	t.Cleanup(func() { _ = os.Remove(toolFile) })

	p := rootPolicy(sandbox.PolicyMount{Path: "/dev/shm", Read: true, Write: true})
	rep, out := runConfinedIn(t, bin, "/", p, nil, "/bin/sh", "-c", `
test -e `+hostFile.Name()+` && echo host-shm=visible || echo host-shm=absent
echo x > `+toolFile+` && echo shm-write=ok || echo shm-write=denied
`)
	wantLines(t, out, "host-shm=absent", "shm-write=ok")
	if _, err := os.Stat(toolFile); err == nil {
		t.Error("the tool's shared memory reached the host's /dev/shm")
	}
	if !rep.PrivateRoot {
		t.Errorf("report = %+v, want a private root", rep)
	}
}

// A grant inside /dev/shm names a host object the tool is meant to share.
// Beside the devices preset's grant of /dev/shm itself, it stays bound,
// rather than hidden under a fresh tmpfs, and the tool keeps the host's
// /dev/shm as a whole.
func TestPrivateRootKeepsAGrantInsideSharedMemory(t *testing.T) {
	sandboxtest.RequireMountNS(t)
	bin := buildHelperBinary(t)
	shared, err := os.CreateTemp("/dev/shm", "lobslaw-shared-")
	if err != nil {
		t.Skipf("no writable /dev/shm on this host: %v", err)
	}
	if _, err := shared.WriteString("host-object"); err != nil {
		t.Fatal(err)
	}
	_ = shared.Close()
	t.Cleanup(func() { _ = os.Remove(shared.Name()) })

	p := rootPolicy(
		sandbox.PolicyMount{Path: "/dev/shm", Read: true, Write: true},
		sandbox.PolicyMount{Path: shared.Name(), Read: true},
	)
	rep, out := runConfinedIn(t, bin, "/", p, nil, "/bin/sh", "-c", `
cat `+shared.Name()+` && echo && echo shared=readable || echo shared=hidden
`)
	wantLines(t, out, "host-object", "shared=readable")
	if !rep.PrivateRoot {
		t.Errorf("report = %+v, want a private root", rep)
	}
}
