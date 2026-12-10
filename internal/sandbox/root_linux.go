//go:build linux

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// rootBase is where the new root is assembled before pivot_root. Any
// directory serves; the tmpfs covers it only in the new namespace.
const rootBase = "/tmp"

// installPrivateRoot gives the target a root holding only its grants: a
// mount namespace of this thread's own, a read-only tmpfs as /, and each
// granted path bind-mounted at its own path, read-only unless granted
// write, noexec unless granted exec, nosuid always. What was not granted
// is not there to stat, connect to or execute, whatever Landlock covers.
//
// It runs after the relay starts, which keeps the original namespace and
// so still reaches the egress socket, and before Landlock, whose rules
// then name the same paths in the new tree. False without error when the
// policy needs none or the kernel refuses the namespace; any failure once
// the namespace exists is an error, so a half-built root never runs.
func installPrivateRoot(p *Policy, env []string) (bool, error) {
	grants := rootGrants(p)
	if len(grants) == 0 {
		return false, nil
	}
	var cwd unix.Stat_t
	if err := unix.Stat(".", &cwd); err != nil {
		return false, fmt.Errorf("stat working directory: %w", err)
	}
	wd, _ := unix.Getwd()
	// Implies CLONE_FS, so the cwd and root change for this thread only;
	// the helper is locked to it through execve.
	if err := unix.Unshare(unix.CLONE_NEWNS); err != nil {
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EINVAL) {
			return false, nil
		}
		return false, fmt.Errorf("unshare mount namespace: %w", err)
	}
	if err := buildRoot(grants, p.Namespaces.PID); err != nil {
		return false, err
	}
	enterWorkingDir(cwd, wd, env)
	return true, nil
}

type rootSource struct {
	rootGrant
	fd   int
	real string // where fd leads on the host
}

func buildRoot(grants []rootGrant, ownPID bool) error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make mounts private: %w", err)
	}
	// Opened in the new namespace, as a bind's source must be, and before
	// the tmpfs covers rootBase, which may hold a grant.
	srcs := make([]rootSource, 0, len(grants))
	defer func() {
		for _, s := range srcs {
			_ = unix.Close(s.fd)
		}
	}()
	shm := ownShm(grants)
	var proc *rootGrant
	if ownPID {
		proc = ownDir(grants, procDir)
	}
	for _, g := range grants {
		if (shm != nil && g.Path == sharedMemoryDir) || (proc != nil && g.Path == procDir) {
			continue
		}
		fd, err := unix.Open(g.Path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) {
			continue // as Landlock's IgnoreIfMissing
		}
		if err != nil {
			return fmt.Errorf("open grant %s: %w", g.Path, err)
		}
		real, err := os.Readlink(fdPath(fd))
		if err != nil {
			_ = unix.Close(fd)
			return fmt.Errorf("resolve grant %s: %w", g.Path, err)
		}
		srcs = append(srcs, rootSource{g, fd, real})
	}
	links := linksIntoRoot(grants)

	if err := unix.Mount("lobslaw-root", rootBase, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0755"); err != nil {
		return fmt.Errorf("mount root tmpfs: %w", err)
	}
	base, err := unix.Open(rootBase, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open root tmpfs: %w", err)
	}
	defer func() { _ = unix.Close(base) }()
	var baseSt unix.Stat_t
	if err := unix.Fstat(base, &baseSt); err != nil {
		return fmt.Errorf("stat root tmpfs: %w", err)
	}
	for _, s := range srcs {
		if err := bindGrant(base, baseSt.Dev, s); err != nil {
			return fmt.Errorf("bind grant %s: %w", s.Path, err)
		}
	}
	for _, l := range links {
		if err := placeLink(base, baseSt.Dev, l); err != nil {
			return fmt.Errorf("link %s: %w", filepath.Join(l.dir, l.name), err)
		}
	}
	if shm != nil {
		if err := mountOwnShm(base, baseSt.Dev, *shm); err != nil {
			return fmt.Errorf("mount %s: %w", sharedMemoryDir, err)
		}
	}
	if proc != nil {
		if err := mountOwnProc(base, baseSt.Dev, *proc); err != nil {
			return fmt.Errorf("mount %s: %w", procDir, err)
		}
	}

	if err := unix.Chdir(rootBase); err != nil {
		return fmt.Errorf("enter root tmpfs: %w", err)
	}
	if err := unix.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}
	// The old root is stacked on the new one; detaching it takes every host mount with it.
	if err := unix.Unmount(".", unix.MNT_DETACH); err != nil {
		return fmt.Errorf("detach old root: %w", err)
	}
	if err := unix.Chdir("/"); err != nil {
		return fmt.Errorf("enter new root: %w", err)
	}
	if err := unix.Mount("", "/", "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, ""); err != nil {
		return fmt.Errorf("make root read-only: %w", err)
	}
	return nil
}

// sharedMemoryDir is POSIX shared memory. A grant of it gets a tmpfs of
// the tool's own, not the host's: shm_open names are global there, so a
// tool would otherwise share them with every other tool, the node and
// any sandboxed daemon such as signal-cli.
const sharedMemoryDir = "/dev/shm"

// ownShm is the /dev/shm grant to give a tmpfs of the tool's own, or nil.
// Only a grant of /dev/shm alone gets one. A grant inside it names a host
// object the tool is meant to share, and a grant of /dev names the host's
// devices; either way the host's /dev/shm is bound as it is, so no
// granted path is hidden under a fresh tmpfs.
func ownShm(grants []rootGrant) *rootGrant { return ownDir(grants, sharedMemoryDir) }

// procDir is the process filesystem. In a PID namespace of the target's
// own, a grant of it alone gets a procfs of that namespace, showing only
// the target's processes; the host's is never bound there. The dynamic
// loader resolves $ORIGIN through /proc/self/exe, and the JVM reads it.
const procDir = "/proc"

// ownDir is the grant of dir alone, with no grant inside or above it, or nil.
func ownDir(grants []rootGrant, dir string) *rootGrant {
	var own *rootGrant
	for i, g := range grants {
		switch {
		case g.Path == dir:
			own = &grants[i]
		case pathWithin(g.Path, dir), pathWithin(dir, g.Path):
			return nil
		}
	}
	return own
}

// mountOwnProc mounts a procfs of this PID namespace at /proc in the root.
func mountOwnProc(base int, baseDev uint64, g rootGrant) error {
	parent, name, err := mountpoint(base, baseDev, g.Path, true)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(parent) }()
	target, err := unix.Openat(parent, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(target) }()
	flags := uintptr(unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC)
	if !g.Write {
		flags |= unix.MS_RDONLY
	}
	return unix.Mount("proc", fdPath(target), "proc", flags, "")
}

// mountOwnShm mounts a fresh tmpfs at /dev/shm in the root, sticky and
// world-writable as the host's is, narrowed to the grant.
func mountOwnShm(base int, baseDev uint64, g rootGrant) error {
	parent, name, err := mountpoint(base, baseDev, g.Path, true)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(parent) }()
	target, err := unix.Openat(parent, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(target) }()
	flags := uintptr(unix.MS_NOSUID | unix.MS_NODEV)
	if !g.Write {
		flags |= unix.MS_RDONLY
	}
	if !g.Exec {
		flags |= unix.MS_NOEXEC
	}
	return unix.Mount("lobslaw-shm", fdPath(target), "tmpfs", flags, "mode=1777")
}

// errCrossesLink marks a mountpoint path that passes through a symlink
// inside an earlier grant.
var errCrossesLink = errors.New("path crosses a symlink")

// bindGrant mounts s at its own path under base, or, when that path
// passes through a symlink in an earlier grant, at the path the symlink
// leads to, so the link resolves to it inside the root too.
func bindGrant(base int, baseDev uint64, s rootSource) error {
	var st unix.Stat_t
	if err := unix.Fstat(s.fd, &st); err != nil {
		return err
	}
	dir := st.Mode&unix.S_IFMT == unix.S_IFDIR
	parent, name, err := mountpoint(base, baseDev, s.Path, dir)
	if errors.Is(err, errCrossesLink) {
		parent, name, err = mountpoint(base, baseDev, s.real, dir)
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(parent) }()

	target, err := unix.Openat(parent, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	// A recursive bind copies every mount below its source, and the root's
	// own tmpfs is one below a grant that holds rootBase, /tmp itself.
	flags := uintptr(unix.MS_BIND | unix.MS_REC)
	if pathWithin(rootBase, s.real) {
		flags = unix.MS_BIND
	}
	err = unix.Mount(fdPath(s.fd), fdPath(target), "", flags, "")
	_ = unix.Close(target)
	if err != nil {
		return err
	}
	// Reopened: the descriptor from before the bind names what it covers.
	root, err := unix.Openat(parent, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(root) }()
	return restrictBind(root, s.rootGrant)
}

// mountpoint walks path under base one component at a time, never
// following a symlink, and makes what is missing on the root's own
// tmpfs: directories, and a final empty file or directory to match the
// grant. It returns the final component's parent and name. Anything
// missing inside an earlier grant is an error rather than made on the
// host's filesystem.
func mountpoint(base int, baseDev uint64, path string, dir bool) (int, string, error) {
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	cur, err := unix.Dup(base)
	if err != nil {
		return -1, "", err
	}
	unix.CloseOnExec(cur)
	ok := false
	defer func() {
		if !ok {
			_ = unix.Close(cur)
		}
	}()
	onTmpfs := func(fd int) bool {
		var st unix.Stat_t
		return unix.Fstat(fd, &st) == nil && st.Dev == baseDev
	}

	for _, comp := range parts[:len(parts)-1] {
		next, err := unix.Openat(cur, comp, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) && onTmpfs(cur) {
			if err = unix.Mkdirat(cur, comp, 0o755); err == nil {
				next, err = unix.Openat(cur, comp, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			}
		}
		if err != nil {
			return -1, "", err
		}
		var st unix.Stat_t
		if err := unix.Fstat(next, &st); err != nil {
			_ = unix.Close(next)
			return -1, "", err
		}
		_ = unix.Close(cur)
		cur = next
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
		case unix.S_IFLNK:
			return -1, "", errCrossesLink
		default:
			return -1, "", unix.ENOTDIR
		}
	}

	name := parts[len(parts)-1]
	var st unix.Stat_t
	err = unix.Fstatat(cur, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	switch {
	case err == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK:
		return -1, "", errCrossesLink
	case errors.Is(err, unix.ENOENT) && onTmpfs(cur):
		if dir {
			err = unix.Mkdirat(cur, name, 0o755)
		} else {
			err = unix.Mknodat(cur, name, unix.S_IFREG|0o644, 0)
		}
	}
	if err != nil {
		return -1, "", err
	}
	ok = true
	return cur, name, nil
}

// restrictBind narrows a fresh bind to its grant, on every mount it
// carries where the kernel can (5.12), else on its top mount.
func restrictBind(root int, g rootGrant) error {
	attr := uint64(unix.MOUNT_ATTR_NOSUID)
	if !g.Write {
		attr |= unix.MOUNT_ATTR_RDONLY
	}
	if !g.Exec {
		attr |= unix.MOUNT_ATTR_NOEXEC
	}
	err := unix.MountSetattr(root, "", unix.AT_EMPTY_PATH|unix.AT_RECURSIVE, &unix.MountAttr{Attr_set: attr})
	if !errors.Is(err, unix.ENOSYS) {
		return err
	}

	// A remount must restate the flags the host locked on the source,
	// or the kernel refuses it. Never nodev: /dev/null is a grant.
	var sfs unix.Statfs_t
	if err := unix.Fstatfs(root, &sfs); err != nil {
		return err
	}
	flags := uintptr(unix.MS_BIND | unix.MS_REMOUNT | unix.MS_NOSUID)
	for st, ms := range map[int64]uintptr{
		unix.ST_RDONLY: unix.MS_RDONLY, unix.ST_NODEV: unix.MS_NODEV, unix.ST_NOEXEC: unix.MS_NOEXEC,
		unix.ST_NOATIME: unix.MS_NOATIME, unix.ST_NODIRATIME: unix.MS_NODIRATIME, unix.ST_RELATIME: unix.MS_RELATIME,
	} {
		if sfs.Flags&st != 0 {
			flags |= ms
		}
	}
	if !g.Write {
		flags |= unix.MS_RDONLY
	}
	if !g.Exec {
		flags |= unix.MS_NOEXEC
	}
	return unix.Mount("", fdPath(root), "", flags, "")
}

// enterWorkingDir returns to the directory the helper started in, by
// $PWD or its real path wd, whichever names it in the new root; else it
// stays at /. Compared by inode, which a bind keeps.
func enterWorkingDir(was unix.Stat_t, wd string, env []string) {
	var tries []string
	for _, kv := range env {
		if pwd, ok := strings.CutPrefix(kv, "PWD="); ok {
			tries = append(tries, pwd)
		}
	}
	tries = append(tries, wd)
	for _, dir := range tries {
		var st unix.Stat_t
		if strings.HasPrefix(dir, "/") && unix.Stat(dir, &st) == nil && st.Dev == was.Dev && st.Ino == was.Ino && unix.Chdir(dir) == nil {
			return
		}
	}
}

// hostLink is a symlink the host has in a directory the root makes.
type hostLink struct{ dir, name, target string }

// linksIntoRoot lists the host's symlinks in each directory above a
// grant that lead into the root. Grants are canonical paths, so without
// these the names tools use would be missing: /lib on a merged-/usr
// host, whose binaries all name their loader through it, or
// /etc/resolv.conf where systemd-resolved owns it. A link leading
// anywhere else is left out, so it says nothing about the host.
func linksIntoRoot(grants []rootGrant) []hostLink {
	dirs := map[string]bool{"/": true}
	var within []string
	for _, g := range grants {
		for d := filepath.Dir(g.Path); d != "/"; d = filepath.Dir(d) {
			dirs[d] = true
		}
		within = append(within, g.Path)
		if real, err := filepath.EvalSymlinks(g.Path); err == nil && real != g.Path {
			within = append(within, real)
		}
	}
	inRoot := func(path string) bool {
		for _, w := range within {
			if pathWithin(path, w) || pathWithin(w, path) {
				return true
			}
		}
		return false
	}
	var out []hostLink
	for dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.Type()&fs.ModeSymlink == 0 {
				continue
			}
			path := filepath.Join(dir, e.Name())
			target, err := os.Readlink(path)
			if err != nil {
				continue
			}
			if real, err := filepath.EvalSymlinks(path); err == nil && inRoot(real) {
				out = append(out, hostLink{dir, e.Name(), target})
			}
		}
	}
	return out
}

// placeLink recreates l in the root, where its directory is one the root
// made and the name is still free. A directory inside a grant already
// holds the host's own entries.
func placeLink(base int, baseDev uint64, l hostLink) error {
	dir, err := unix.Dup(base)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dir) }()
	for comp := range strings.SplitSeq(strings.TrimPrefix(l.dir, "/"), "/") {
		if comp == "" {
			continue
		}
		next, err := unix.Openat(dir, comp, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil // not in the root: nothing above it was granted
		}
		_ = unix.Close(dir)
		dir = next
	}
	var st unix.Stat_t
	if err := unix.Fstat(dir, &st); err != nil || st.Dev != baseDev {
		return err
	}
	if unix.Fstatat(dir, l.name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil {
		return nil
	}
	return unix.Symlinkat(l.target, dir, l.name)
}

// rootProbeEnv marks the probe's own child, so a binary that does not
// dispatch RootProbeSubcommand can never probe again from inside it.
const rootProbeEnv = "LOBSLAW_SANDBOX_ROOT_PROBE"

// PrivateRootWorks reports whether this host can build a private root,
// by building one in a disposable child: a user namespace mapped as a
// tool's is, then the helper's own mount namespace, tmpfs, binds,
// mount_setattr and pivot_root. The sysctls behind
// UserNamespacesSupported cannot vouch for those; a container's seccomp
// profile or an LSM can refuse any step. Answered once per process. The
// binary must dispatch RootProbeSubcommand, as lobslaw's main does.
var PrivateRootWorks = sync.OnceValue(func() bool {
	if os.Getenv(rootProbeEnv) != "" || !userNamespacesAvailable() {
		return false
	}
	dir, err := rootProbeDir()
	if err != nil {
		return false
	}
	defer func() { _ = os.Remove(dir) }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/proc/self/exe", RootProbeSubcommand, dir)
	cmd.Env = []string{rootProbeEnv + "=1"}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:                 syscall.CLONE_NEWUSER,
		UidMappings:                []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings:                []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
		GidMappingsEnableSetgroups: false,
		Pdeathsig:                  syscall.SIGKILL,
	}
	return cmd.Run() == nil
})

// rootProbeDir makes the directory the probe's child grants: one of the
// probe's own, not the install's, since a binary at /lobslaw would grant
// /, which gets no private root. Absolute and real, whatever $TMPDIR is.
func rootProbeDir() (string, error) {
	// Resolved before the directory is made, so the path handed on names
	// it: cleaning a $TMPDIR of "link/.." by text would name another.
	parent, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", err
	}
	if parent, err = filepath.Abs(parent); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, "lobslaw-root-probe-")
}

// rootProbePolicy is what the probe builds a root from: a device file
// and the probe's own directory, as a tool's policy holds.
func rootProbePolicy(dir string) *Policy {
	return &Policy{Namespaces: NamespaceSet{User: true}, Mounts: []PolicyMount{
		{Path: "/dev/null", Read: true, Write: true},
		{Path: dir, Read: true, Write: true},
	}}
}

// runRootProbe is the probe's child: it builds a root from
// rootProbePolicy and exits 0 once inside it.
func runRootProbe(args []string) error {
	runtime.LockOSThread()
	if len(args) != 1 || !filepath.IsAbs(args[0]) {
		return fmt.Errorf("want one absolute directory, got %q", args)
	}
	// A missing grant is skipped, which would leave only /dev/null to bind.
	if st, err := os.Stat(args[0]); err != nil || !st.IsDir() {
		return fmt.Errorf("probe directory %q is not there", args[0])
	}
	applied, err := installPrivateRoot(rootProbePolicy(args[0]), nil)
	if err != nil {
		return err
	}
	if !applied {
		return errors.New("the kernel refused a mount namespace")
	}
	os.Exit(0)
	return nil
}

func fdPath(fd int) string { return "/proc/self/fd/" + strconv.Itoa(fd) }
