package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/binaries"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/storage"
)

// joinPATH builds a PATH= value: the supplied prefix dirs followed by
// whatever the parent process inherited. Skill subprocesses see the
// prefix entries first so installed binaries resolve before any host
// duplicates.
func joinPATH(prefixes []string) string {
	parts := append([]string(nil), prefixes...)
	if existing := os.Getenv("PATH"); existing != "" {
		parts = append(parts, existing)
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

// InvokeRequest is what the agent (or test) hands to the invoker.
// SkillName resolves via the Registry; Params is JSON-marshalled
// and piped to the subprocess on stdin.
type InvokeRequest struct {
	SkillName string
	Params    map[string]any
	Timeout   time.Duration
}

// InvokeResult is the subprocess outcome. Stdout is returned raw
// so callers can JSON-decode into a shape of their choosing;
// Stderr is captured for diagnostic surfacing.
type InvokeResult struct {
	ExitCode    int
	Stdout      []byte
	Stderr      []byte
	Duration    time.Duration
	Confinement sandbox.EnforcementReport
}

// RunSpec bundles everything the runner needs for one invocation.
// A struct rather than a long argument list so extending the
// contract (adding cgroup quotas, rlimits, etc.) doesn't cascade
// through every test fake.
type RunSpec struct {
	Argv   []string
	Env    []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Policy *sandbox.Policy
}

// RunResult is a finished subprocess: its exit code and what the
// sandbox actually applied to it.
type RunResult struct {
	ExitCode    int
	Confinement sandbox.EnforcementReport
}

// SubprocessRunner abstracts exec.Cmd creation so tests can
// substitute a fake that records argv / env / stdin / policy
// without actually spawning python/bash. Production uses CmdBuilder.
type SubprocessRunner interface {
	Run(ctx context.Context, spec RunSpec) (RunResult, error)
}

// CmdBuilder is the production runner — builds an exec.Cmd,
// wires stdio, applies the sandbox policy, and returns the exit
// code.
type CmdBuilder struct{}

// Run spawns the subprocess and waits. Non-zero exit is NOT an
// error — the int exit code is the signal; err is reserved for
// spawn failures (binary missing, permission denied, sandbox
// install error).
func (CmdBuilder) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	if len(spec.Argv) == 0 {
		return RunResult{ExitCode: -1}, errors.New("skills: empty argv")
	}
	cmd := exec.CommandContext(ctx, spec.Argv[0], spec.Argv[1:]...)
	cmd.Env = spec.Env
	cmd.Stdin = spec.Stdin
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr

	conf, err := sandbox.Apply(cmd, spec.Policy)
	if err != nil {
		return RunResult{ExitCode: -1}, fmt.Errorf("skills: sandbox apply: %w", err)
	}
	err = cmd.Run()
	res := RunResult{Confinement: conf.Report()}
	// An invocation error, not output: the skill never ran.
	if rerr := res.Confinement.Err(); rerr != nil {
		res.ExitCode = -1
		return res, fmt.Errorf("skills: sandbox: %w", rerr)
	}
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			res.ExitCode = ee.ExitCode()
			return res, nil
		}
		res.ExitCode = -1
		return res, err
	}
	return res, nil
}

// MountResolver returns the per-label rwx mode + resolved root for
// the active storage mounts. The skill invoker uses this to enforce
// "skill can't claim more than mount grants" at boot. Defining the
// shape here as an interface keeps internal/skills free of the
// internal/compute dependency that would otherwise be a cycle.
type MountResolver interface {
	ModeForLabel(label string) (root string, read, write, exec bool, ok bool)
}

// Invoker owns the registry + storage manager + runner. The agent
// (and tests) call Invoke; the invoker looks up the skill, resolves
// storage labels to paths, builds argv, and dispatches the
// subprocess under the injected runner.
type Invoker struct {
	reg     *Registry
	storage *storage.Manager
	mounts  MountResolver
	runner  SubprocessRunner

	proxyURL     func(role string, networkIsolation bool) string
	credentials  CredentialIssuer
	binaryLookup func(name string) (string, error)
	binaryPath   []string

	defaultTimeout time.Duration
}

// CredentialIssuer is the subset of memory.CredentialService the
// invoker needs to issue tokens at skill-launch time. Interface so
// tests can substitute a stub without depending on the raft stack.
type CredentialIssuer interface {
	IssueForSkillByManifest(ctx context.Context, skill, provider, subject string) (accessToken string, scopes []string, expiresAt time.Time, err error)
}

// InvokerConfig bundles the dependencies. Storage is optional —
// when nil the invoker refuses to launch a skill that declares
// any storage access (fail-loud rather than fail-silent on a
// deployment that forgot to wire the storage manager).
type InvokerConfig struct {
	Registry       *Registry
	Storage        *storage.Manager
	Mounts         MountResolver    // optional; required when manifest declares storage
	Runner         SubprocessRunner // default: CmdBuilder{}
	DefaultTimeout time.Duration    // default: 30s

	// ProxyURL returns the HTTPS_PROXY URL the subprocess should use
	// for outbound HTTP. Wired to the egress provider's
	// SubprocessProxyURL in production. networkIsolation=true means
	// the skill manifest set NetworkIsolation: the subprocess will
	// run in its own netns and can't reach TCP loopback, so the
	// implementation must return a UDS form (or "" if unsupported).
	// Nil disables proxy injection — only safe when no smokescreen
	// is running.
	ProxyURL func(role string, networkIsolation bool) string

	// Credentials, when non-nil, lets the invoker resolve manifest
	// credentials: declarations to access tokens injected via env.
	// Nil → manifest credentials trigger an error at invocation
	// time; deployments without an OAuth setup simply don't declare
	// credentials in skill manifests.
	Credentials CredentialIssuer

	// BinaryInstallPrefix is the operator's binary install prefix
	// (typically /lobslaw/usr). Prepended to PATH during the
	// requires_binary pre-spawn check, AND injected into the skill
	// subprocess's PATH so installed binaries resolve at exec.
	// Empty means "no prefix" — the runtime LookPath uses the
	// inherited PATH only.
	BinaryInstallPrefix string

	// BinaryLookup overrides exec.LookPath for tests. Production
	// leaves this nil and gets the default LookPath against the
	// invoker's effective PATH (BinaryInstallPrefix/bin + os PATH).
	BinaryLookup func(name string) (string, error)
}

// NewInvoker constructs an invoker.
func NewInvoker(cfg InvokerConfig) (*Invoker, error) {
	if cfg.Registry == nil {
		return nil, errors.New("skills.Invoker: Registry required")
	}
	if cfg.Runner == nil {
		cfg.Runner = CmdBuilder{}
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = DefaultInvocationTimeout
	}
	inv := &Invoker{
		reg:            cfg.Registry,
		storage:        cfg.Storage,
		mounts:         cfg.Mounts,
		runner:         cfg.Runner,
		proxyURL:       cfg.ProxyURL,
		credentials:    cfg.Credentials,
		defaultTimeout: cfg.DefaultTimeout,
	}
	if cfg.BinaryInstallPrefix != "" {
		inv.binaryPath = []string{cfg.BinaryInstallPrefix + "/bin"}
	}
	inv.binaryLookup = cfg.BinaryLookup
	if inv.binaryLookup == nil {
		prefix := cfg.BinaryInstallPrefix
		inv.binaryLookup = func(name string) (string, error) {
			return binaries.LookPath(name, prefix)
		}
	}
	return inv, nil
}

// Invoke runs a skill under a per-invocation sandbox policy: Landlock
// rules composed from manifest.storage plus the runtime exec
// allowance, seccomp and namespaces. See buildPolicy for the
// composition and sandbox.Apply for what enforces it.
func (i *Invoker) Invoke(ctx context.Context, req InvokeRequest) (*InvokeResult, error) {
	skill, err := i.reg.Get(req.SkillName)
	if err != nil {
		return nil, err
	}

	// A prose skill has nothing to run. Refused here, at the top,
	// rather than falling through to "unsupported runtime" from the
	// interpreter lookup — that error reads as a misconfiguration, and
	// this is not one. The caller asked the wrong question about a
	// perfectly good skill, and the answer says so.
	if !skill.Manifest.Runtime.Executable() {
		return nil, fmt.Errorf("%w: %q is a prose skill — read its body, there is nothing to invoke",
			ErrNotExecutable, skill.Name())
	}

	for _, s := range skill.Manifest.Storage {
		if i.storage == nil {
			return nil, fmt.Errorf("skills: skill %q declares storage access but no Manager configured", skill.Name())
		}
		if _, err := i.storage.Resolve(s.Label); err != nil {
			return nil, fmt.Errorf("skills: skill %q: resolve storage %q: %w", skill.Name(), s.Label, err)
		}
	}

	// Re-check the handler against the digest verified at parse time.
	// Registration and invocation are separated by however long the
	// node has been up, and the registry holds a path, not content —
	// so everything proved at load is a statement about a file that
	// may since have been rewritten. Hashing here does not make the
	// window zero (something could swap the file between this read
	// and the exec below), but it reduces it from hours to
	// microseconds, and it catches the realistic case: a handler
	// edited or replaced on disk after the node started.
	if skill.HandlerSHA256 != "" {
		actual, err := fileDigest(skill.HandlerPath)
		if err != nil {
			return nil, fmt.Errorf("skills: skill %q: re-hash handler before exec: %w", skill.Name(), err)
		}
		if !strings.EqualFold(actual, skill.HandlerSHA256) {
			return nil, fmt.Errorf("skills: skill %q: handler %q changed since it was registered "+
				"(expected %s, found %s); refusing to execute",
				skill.Name(), skill.HandlerPath, skill.HandlerSHA256, actual)
		}
	}

	// The same window argument as the handler, one level out: a skill
	// driven by an adjacent rules document is as changeable as one
	// driven by its code, and re-hashing at exec catches the file
	// edited after the node started.
	for path, want := range skill.ReferenceSHA256 {
		full := filepath.Join(skill.ManifestDir, filepath.Clean(path))
		actual, err := fileDigest(full)
		if err != nil {
			return nil, fmt.Errorf("skills: skill %q: re-hash reference %q before exec: %w",
				skill.Name(), path, err)
		}
		if !strings.EqualFold(actual, want) {
			return nil, fmt.Errorf("skills: skill %q: reference %q changed since it was registered "+
				"(expected %s, found %s); refusing to execute",
				skill.Name(), path, want, actual)
		}
	}

	for _, name := range skill.Manifest.RequiresBinary {
		if _, err := i.binaryLookup(name); err != nil {
			return nil, fmt.Errorf("skills: skill %q: required binary %q not on PATH — install it via clawhub_install <skill> (the skill bundle's clawdbot.install array satisfies host bin requirements automatically), or pre-install on the host: %w", skill.Name(), name, err)
		}
	}

	argv, err := buildArgv(skill)
	if err != nil {
		return nil, err
	}
	env := buildEnv(skill, i.storage)
	if len(i.binaryPath) > 0 {
		env = append(env, "PATH="+joinPATH(i.binaryPath))
	}
	if len(skill.Manifest.Credentials) > 0 {
		credEnv, err := i.injectCredentials(ctx, skill)
		if err != nil {
			return nil, err
		}
		env = append(env, credEnv...)
	}
	if i.proxyURL != nil {
		role := "skill/" + skill.Name()
		proxy := i.proxyURL(role, skill.Manifest.NetworkIsolation)
		// Both lower-case and upper-case forms — different HTTP
		// libraries honour different casings (curl reads lower,
		// Go reads either, Python's requests reads upper). NO_PROXY
		// is empty so the subprocess can't bypass the proxy by
		// hardcoding a no-proxy hostname.
		env = append(env,
			"HTTPS_PROXY="+proxy,
			"https_proxy="+proxy,
			"HTTP_PROXY="+proxy,
			"http_proxy="+proxy,
			"NO_PROXY=",
			"no_proxy=",
		)
	}
	policy, err := buildPolicy(skill, argv[0], i.storage, i.mounts)
	if err != nil {
		return nil, err
	}

	stdinBytes, err := json.Marshal(req.Params)
	if err != nil {
		return nil, fmt.Errorf("skills: marshal params: %w", err)
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = i.defaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stdout := &cappedBuffer{cap: maxInvocationStdoutBytes}
	stderr := &cappedBuffer{cap: maxInvocationStderrBytes}

	started := time.Now()
	run, err := i.runner.Run(runCtx, RunSpec{
		Argv:   argv,
		Env:    env,
		Stdin:  bytesReader(stdinBytes),
		Stdout: stdout,
		Stderr: stderr,
		Policy: policy,
	})
	dur := time.Since(started)
	if err != nil {
		return nil, fmt.Errorf("skills: run %q: %w", skill.Name(), err)
	}
	return &InvokeResult{
		ExitCode:    run.ExitCode,
		Stdout:      stdout.Bytes(),
		Stderr:      stderr.Bytes(),
		Duration:    dur,
		Confinement: run.Confinement,
	}, nil
}

// buildPolicy composes a per-invocation sandbox.Policy from the
// manifest. Rules:
//
//   - NoNewPrivs + default seccomp via Normalise once any
//     enforcement is requested (Landlock paths, at minimum).
//   - Namespaces: user + pid + ipc + uts (mount and network NOT
//     enabled yet — mount namespace would require a pivot_root
//     dance that's out of scope; network is policy-level, handled
//     separately when we wire egress rules).
//   - AllowedPaths: the manifest directory (so the interpreter can
//     read the handler script), /tmp (skill runtime scratch), and
//     one entry per declared storage access resolved via the
//     Manager. ReadOnlyPaths lists everything except write-mode
//     storage entries.
//   - Runtime interpreter path is admitted via AllowedPaths so
//     the subprocess can load libraries next to the binary (e.g.
//     Python's sys.path from /usr/lib/python3*).
//
// Returns nil when the skill declares no sandboxing signals AND
// there's no storage access — equivalent to "run as tools do with
// no policy." In practice we always produce a non-nil policy
// because we always want NoNewPrivs + default seccomp for skills.
func buildPolicy(skill *Skill, runtimePath string, mgr *storage.Manager, mounts MountResolver) (*sandbox.Policy, error) {
	policy := &sandbox.Policy{
		Namespaces: sandbox.NamespaceSet{
			User: true, PID: true, IPC: true, UTS: true,
		},
		NoNewPrivs: true,
	}
	if skill.Manifest.NetworkIsolation {
		policy.Namespaces.Network = true
		policy.NetworkFilter = true
		policy.NetworkAllowDNS = skill.Manifest.NetworkAllowDNS
	}

	// Handler directory — interpreter needs read+exec to load the
	// handler script and exec the bytecode it compiles.
	if filepath.IsAbs(skill.ManifestDir) {
		policy.Mounts = append(policy.Mounts, sandbox.PolicyMount{
			Path: skill.ManifestDir, Read: true, Exec: true,
		})
	}

	// Interpreter binary directory — read+exec so python3/bash + its
	// stdlib can load.
	if filepath.IsAbs(runtimePath) {
		policy.Mounts = append(policy.Mounts, sandbox.PolicyMount{
			Path: filepath.Dir(runtimePath), Read: true, Exec: true,
		})
	}

	// /tmp: scratch (bytecode caches, lockfiles, temp extractions).
	policy.Mounts = append(policy.Mounts, sandbox.PolicyMount{
		Path: "/tmp", Read: true, Write: true,
	})

	// Storage mounts. Skill manifest's StorageRead/StorageWrite
	// requested mode is intersected with the mount's actual rwx
	// ceiling — a skill claiming write against an "rx"-only mount
	// fails at policy build time, not silently downgraded.
	//
	// Subpath narrows the access: a skill that declares
	// {label: skill-tools, subpath: gws-workspace} gets Landlock
	// access to <skill-tools-root>/gws-workspace ONLY, not the
	// whole shared mount. This is what lets multiple clawhub-
	// installed skills share one operator-declared mount root.
	for _, s := range skill.Manifest.Storage {
		if mgr == nil {
			return nil, fmt.Errorf("skills: skill %q declares storage access but no Manager configured", skill.Name())
		}
		resolved, err := mgr.Resolve(s.Label)
		if err != nil {
			return nil, fmt.Errorf("skills: resolve storage %q: %w", s.Label, err)
		}
		want := sandbox.PolicyMount{Path: resolved, Read: true}
		if s.Mode == StorageWrite {
			want.Write = true
		}
		// When a MountResolver is wired we cap by mount mode;
		// otherwise (legacy / test) we accept the requested mode as-is.
		if mounts != nil {
			root, r, w, x, ok := mounts.ModeForLabel(s.Label)
			if !ok {
				return nil, fmt.Errorf("skills: skill %q references storage mount %q which is not registered", skill.Name(), s.Label)
			}
			if want.Read && !r {
				return nil, fmt.Errorf("skills: skill %q wants read on %q but mount has no read", skill.Name(), s.Label)
			}
			if want.Write && !w {
				return nil, fmt.Errorf("skills: skill %q wants write on %q but mount mode forbids it", skill.Name(), s.Label)
			}
			want.Path = root
			want.Exec = x // inherit exec from mount when granted; manifest doesn't yet model exec separately
		}
		// Apply subpath AFTER mode/path resolution so the final
		// Landlock allowlist points at the narrowed directory.
		// Manifest validation already rejected ".." so the join
		// can't escape the mount root.
		if s.Subpath != "" {
			want.Path = filepath.Join(want.Path, filepath.Clean(s.Subpath))
		}
		policy.Mounts = append(policy.Mounts, want)
	}

	if err := policy.Validate(); err != nil {
		return nil, fmt.Errorf("skills: policy: %w", err)
	}
	return policy, nil
}

// buildArgv turns the manifest runtime into a concrete argv. Each
// supported runtime maps to its interpreter + the handler script.
func buildArgv(skill *Skill) ([]string, error) {
	handler := skill.HandlerPath
	if !filepath.IsAbs(handler) {
		return nil, fmt.Errorf("skills: handler path not absolute: %q", handler)
	}
	switch skill.Manifest.Runtime {
	case RuntimePython:
		return []string{"python3", handler}, nil
	case RuntimeBash:
		return []string{"bash", handler}, nil
	default:
		return nil, fmt.Errorf("skills: unsupported runtime %q", skill.Manifest.Runtime)
	}
}

// buildEnv composes the environment the skill subprocess sees.
// Conventions:
//   - LOBSLAW_SKILL_NAME, LOBSLAW_SKILL_VERSION — always set so
//     handlers can log who they are.
//   - LOBSLAW_STORAGE_<LABEL> — one env var per declared storage
//     access, value is the resolved path. Lets bash handlers do
//     `cat "$LOBSLAW_STORAGE_SHARED/file.txt"` without re-parsing
//     config.
func buildEnv(skill *Skill, mgr *storage.Manager) []string {
	env := []string{
		"LOBSLAW_SKILL_NAME=" + skill.Name(),
		"LOBSLAW_SKILL_VERSION=" + skill.Manifest.Version,
	}
	for _, s := range skill.Manifest.Storage {
		if mgr == nil {
			continue
		}
		path, err := mgr.Resolve(s.Label)
		if err != nil {
			continue
		}
		env = append(env, fmt.Sprintf("LOBSLAW_STORAGE_%s=%s", toEnvVar(s.Label), path))
	}
	return env
}

// injectCredentials walks the manifest's credentials: declarations,
// resolves each to an access token via the credential service,
// validates the per-skill ACL, and emits env vars for the subprocess.
//
// Variable shape:
//
//	LOBSLAW_CRED_<PROVIDER>_TOKEN    — bearer access token
//	LOBSLAW_CRED_<PROVIDER>_SUBJECT  — authenticated user identifier
//	LOBSLAW_CRED_<PROVIDER>_SCOPES   — space-joined scope subset
//	LOBSLAW_CRED_<PROVIDER>_EXPIRES  — RFC3339 expiry timestamp
//
// Tokens never reach the agent or the LLM — they're materialised
// here, handed to the subprocess via env, and the parent process
// drops the local copy when this function returns. The subprocess
// is the only place plaintext access tokens exist outside of raft.
func (i *Invoker) injectCredentials(ctx context.Context, skill *Skill) ([]string, error) {
	if i.credentials == nil {
		return nil, fmt.Errorf("skills: skill %q declares credentials but no CredentialIssuer is wired", skill.Name())
	}
	out := make([]string, 0, len(skill.Manifest.Credentials)*4)
	for _, c := range skill.Manifest.Credentials {
		token, scopes, expiresAt, err := i.credentials.IssueForSkillByManifest(ctx, skill.Name(), c.Provider, c.Subject)
		if err != nil {
			return nil, fmt.Errorf("skills: skill %q: credential %s/%s: %w", skill.Name(), c.Provider, c.Subject, err)
		}
		prefix := "LOBSLAW_CRED_" + toEnvVar(c.Provider)
		out = append(out,
			prefix+"_TOKEN="+token,
			prefix+"_SCOPES="+strings.Join(scopes, " "),
		)
		if c.Subject != "" {
			out = append(out, prefix+"_SUBJECT="+c.Subject)
		}
		if !expiresAt.IsZero() {
			out = append(out, prefix+"_EXPIRES="+expiresAt.UTC().Format(time.RFC3339))
		}
	}
	return out, nil
}

// toEnvVar uppercases + replaces invalid env-var characters with
// underscore. Keeps env var names POSIX-safe without needing the
// operator to second-guess the label they picked.
func toEnvVar(label string) string {
	out := make([]byte, 0, len(label))
	for i := range len(label) {
		c := label[i]
		switch {
		case c >= 'a' && c <= 'z':
			out = append(out, c-('a'-'A'))
		case (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_':
			out = append(out, c)
		default:
			out = append(out, '_')
		}
	}
	return string(out)
}

// cappedBuffer is a minimal io.Writer bounded by cap bytes. Extra
// writes past cap are silently discarded — the subprocess can't
// blow up the invoker's memory by flooding stdout.
type cappedBuffer struct {
	cap int
	buf []byte
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if len(c.buf) >= c.cap {
		return len(p), nil
	}
	room := min(c.cap-len(c.buf), len(p))
	c.buf = append(c.buf, p[:room]...)
	return len(p), nil
}

func (c *cappedBuffer) Bytes() []byte { return c.buf }

// bytesReader wraps a byte slice in an io.Reader. Avoids pulling
// in bytes.NewReader for a single use — keeps the package's
// transitive imports small.
func bytesReader(b []byte) io.Reader {
	return &sliceReader{b: b}
}

type sliceReader struct {
	b   []byte
	pos int
}

func (r *sliceReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.pos:])
	r.pos += n
	return n, nil
}
