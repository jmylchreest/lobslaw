package compute

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jmylchreest/lobslaw/internal/execretry"
	"github.com/jmylchreest/lobslaw/internal/hooks"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// InvokeRequest is a single tool invocation. Params supplies values
// for any {placeholder} slots in the tool's ArgvTemplate — exact
// strings are substituted verbatim, preserving shell metacharacters
// as literal argument bytes.
type InvokeRequest struct {
	ToolName string
	Params   map[string]string
	Claims   *types.Claims
	TurnID   string
	// Timeout bounds the subprocess. Zero uses ExecutorConfig default.
	Timeout time.Duration
	// prepared is set only when resuming a validated server-owned continuation.
	prepared bool
	approved []PreparedApproval
}

// InvokeResult carries the subprocess output plus status. Stdout /
// Stderr are the captured (and possibly truncated) bytes — callers
// check Truncated to know whether output was capped by MaxOutputBytes.
type InvokeResult struct {
	started   bool
	ExitCode  int
	Stdout    []byte
	Stderr    []byte
	Truncated bool
	params    map[string]string
	// Confinement is what the sandbox applied; nil when the tool ran in-process unconfined.
	Confinement *sandbox.EnforcementReport
}

// ExecutorConfig tunes executor behaviour. Zero values take safe
// defaults.
type ExecutorConfig struct {
	// Bots resolves owner-managed inbox edges for exposure confirmation.
	Bots BotResolver

	// PolicyFallback evaluates explicitly supported operations when this node
	// has no local policy engine. Unavailable or unsupported operations must fail.
	PolicyFallback func(context.Context, *types.Claims, string, string) (policy.Decision, error)

	// MaxOutputBytes bounds stdout and stderr separately. Prevents a
	// compromised tool from OOM-ing the agent via unbounded output.
	// Default: 10 MiB.
	MaxOutputBytes int64

	// DefaultTimeout is used when InvokeRequest.Timeout is zero.
	// Default: 30s.
	DefaultTimeout time.Duration

	// EnvWhitelist is the list of env-var names to pass through to
	// the subprocess. Any name not in this list is stripped. Empty
	// list → subprocess sees no environment at all (safe default).
	EnvWhitelist []string

	// WorkDir is the subprocess cwd. Default: os.TempDir().
	WorkDir string

	// AllowedPathRoots, if non-empty, constrains where tool
	// executables may live. The tool's Path is canonicalised via
	// filepath.EvalSymlinks and must resolve under one of these
	// roots. This defeats symlink-chasing attacks where a tool's
	// Path is replaced with a symlink pointing at /bin/rm.
	AllowedPathRoots []string

	// Sandbox, when non-nil, is applied to each subprocess via
	// sandbox.Apply — Linux namespaces, UID/GID mapping, etc. On
	// non-Linux platforms sandbox.Apply returns ErrUnsupportedPlatform
	// for any non-empty policy, which surfaces as an Invoke error so
	// operators don't silently run without the protections they asked
	// for.
	Sandbox *sandbox.Policy
}

// Executor runs tools through the compute-function pipeline:
//
//  1. Registry lookup
//  2. Path validation (resolve, anchor to allowed roots)
//  3. Policy check (tool:exec, resource=tool_name)
//  4. PreToolUse hook (may block or modify argv)
//  5. exec.Cmd with timeout, bounded output, env whitelist
//  6. PostToolUse hook
//  7. Return InvokeResult
//
// No Linux-namespace sandboxing in this layer — Phase 4.5 wraps the
// exec.Cmd with namespaces + seccomp + cgroups.
type Executor struct {
	registry ToolCatalogue
	policy   *policy.Engine
	hooks    *hooks.Dispatcher
	builtins BuiltinDispatcher
	cfg      ExecutorConfig
	logger   *slog.Logger

	// approvals holds "approved for the rest of this conversation"
	// grants. Consulted here rather than at each channel so every
	// dispatch path — builtins, skills, MCP — honours a grant the
	// user already gave. Nil grants nothing.
	approvals *SessionApprovals

	// gated maps a tool name to an EXTRA approval check run before it
	// executes. Empty by default: a deployment that never opted in
	// carries no additional check at all. See write_approval.go.
	gateMu sync.RWMutex
	gated  map[string]gatedTool
}

// SetSessionApprovals wires the session-scoped approval store. The
// channel that raised a confirmation records grants into the same
// instance; the executor is where they are spent.
func (e *Executor) SetSessionApprovals(a *SessionApprovals) { e.approvals = a }

// NewExecutor wires the dependencies. hooks may be nil; cfg zero
// fields take defaults. policy may be nil on nodes without it, in
// which case Invoke returns codes.Unimplemented-equivalent errors.
func NewExecutor(r ToolCatalogue, p *policy.Engine, h *hooks.Dispatcher, cfg ExecutorConfig, logger *slog.Logger) *Executor {
	if cfg.MaxOutputBytes <= 0 {
		cfg.MaxOutputBytes = DefaultExecutorMaxOutputBytes
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = DefaultExecutorTimeout
	}
	if cfg.WorkDir == "" {
		cfg.WorkDir = os.TempDir()
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Executor{registry: r, policy: p, hooks: h, cfg: cfg, logger: logger}
}

// SetBuiltins wires an in-process handler registry. Tools whose
// Path starts with "builtin:" dispatch through this registry
// instead of exec.CommandContext. Nil disables builtin dispatch
// (any builtin: tool invocation becomes ErrToolPathInvalid).
func (e *Executor) SetBuiltins(b BuiltinDispatcher) { e.builtins = b }

// Sentinel errors surfaced by Invoke so callers can branch.
var (
	ErrToolNotFound    = errors.New("tool not found")
	ErrToolPathInvalid = errors.New("tool path invalid or outside allowed roots")
	ErrPolicyDenied    = errors.New("policy denied")
	ErrMissingParam    = errors.New("missing required param")
	ErrNoPolicyEngine  = errors.New("no policy engine wired")
	ErrRequireConfirm  = errors.New("tool invocation requires confirmation")
)

// Invoke executes the requested tool end-to-end.
func (e *Executor) Invoke(ctx context.Context, req InvokeRequest) (result *InvokeResult, err error) {
	if err := checkTaskExecution(ctx); err != nil {
		return nil, err
	}
	req.Params = maps.Clone(req.Params)
	if req.ToolName == "" {
		return nil, fmt.Errorf("InvokeRequest: ToolName required")
	}

	tool, ok := e.registry.Get(req.ToolName)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrToolNotFound, req.ToolName)
	}

	// Sidecar tools aren't exec'd by this layer; Phase 4 doesn't
	// ship the sidecar client.
	if tool.SidecarOnly {
		return nil, fmt.Errorf("tool %q is sidecar-only; direct invocation not yet supported", tool.Name)
	}

	// The floor is evaluated BEFORE policy, deliberately. Policy is
	// operator-configurable all the way down to "allow everything",
	// so a check that ran after it could be configured away — and a
	// floor with an override flag is not a floor.
	if err := hardlineCheck(req.Params); err != nil {
		return nil, err
	}

	// Refuse policy denials before running operator hooks, without consuming
	// one-shot approvals. Confirmation checks run only on the effective input.
	if e.hasPreHooks(req.ToolName, req.TurnID, req.Claims) && !req.prepared {
		dec, err := e.policyDecision(ctx, req.Claims, "tool:exec", tool.Name)
		if err != nil {
			return nil, err
		}
		if dec.Effect != types.EffectAllow && dec.Effect != types.EffectRequireConfirmation {
			return nil, fmt.Errorf("%w: %s", ErrPolicyDenied, dec.Reason)
		}

		preResp, err := e.hooks.Dispatch(ctx, types.HookPreToolUse, hooks.Payload{
			"session_id":  req.TurnID,
			"tool_name":   tool.Name,
			"tool_input":  req.Params,
			"cwd":         e.cfg.WorkDir,
			"actor_scope": scopeOf(req.Claims),
		})
		if err != nil {
			return nil, err
		}
		if preResp != nil && preResp.UpdatedInput != nil {
			req.Params = preResp.UpdatedInput
		}
	}

	if err := hardlineCheck(req.Params); err != nil {
		return nil, err
	}
	if err := validateBuiltin(ctx, e.builtins, tool.Path, req.Params); err != nil {
		return nil, err
	}
	// Keep preparation across every confirmation (including a second gate on
	// resume). No hook or caller retains the map that will be persisted.
	preparedParams := maps.Clone(req.Params)
	ctx, approvals := withInvocationApprovals(ctx, req.approved)
	defer func() {
		if errors.Is(err, ErrRequireConfirm) {
			err = &preparedConfirmation{err: err, params: preparedParams, approvals: approvals.snapshot()}
		}
		if result != nil {
			result.params = preparedParams
		}
	}()

	// Policy + PreToolUse hook fire the same way for both builtin
	// and subprocess tools — the dispatch target differs, but the
	// authorization and hook surface stays uniform so rtk-style
	// hooks see every invocation.
	if err := e.PolicyAllow(ctx, req.Claims, "tool:exec", tool.Name); err != nil {
		return nil, err
	}
	ctx, err = e.confirmInvocationExposure(ctx, req.Claims, tool, req.Params)
	if err != nil {
		return nil, err
	}
	// A sensitive-but-not-secret path escalates a policy allow to a
	// confirmation. After PolicyAllow, so a path the operator's rules
	// already deny is refused rather than prompted about.
	// Honours the turn approval for the same reason policy does: this
	// is an escalate-to-human verdict, and the human just answered it.
	// Without the check the resumed call meets it again, raises another
	// prompt, and every tap produces a new one — a loop the resume
	// re-execution would drive indefinitely. PathDenied is a different
	// verdict on a different path and is not reachable from here.
	if err := hardlineConfirm(req.Params); err != nil {
		if !turnApproved(ctx, sensitivePathAction, tool.Name) {
			return nil, &ConfirmationRequest{inner: err, Action: sensitivePathAction, Resource: tool.Name}
		}
	}
	// The per-tool gate — the memory write staging, the per-command
	// shell approval — for the same reason and in the same place: a
	// tool the operator's rules already deny is refused rather than
	// prompted about. Only tools explicitly marked have one, so a
	// deployment that never opted in pays a map lookup.
	//
	// Before dispatch, and it has to be: runBuiltin folds a builtin's
	// error into an InvokeResult and returns nil, so a confirmation
	// raised inside the builtin would become tool output the model
	// reads and the user never sees.
	if err := e.CheckGate(ctx, req.Claims, tool.Name, req.Params); err != nil {
		return nil, err
	}
	// The last point before any tool starts: ownership can end while hooks and gates run.
	if err := turnAbandoned(ctx); err != nil {
		return nil, err
	}

	ctx = turn.WithExposureTool(ctx, tool.Name)
	result, err = e.dispatchTool(ctx, req, tool)
	if err != nil {
		return result, err
	}

	if result != nil {
		turn.IncludeExposure(ctx, tool.UntrustedOutput(), tool.Name)
	}

	// PostToolUse hook.
	if e.hooks != nil {
		// Cap the output handed to hooks at 4 KiB per stream so large
		// tool output doesn't bloat hook stdin. Hook dispatch is best-
		// effort observability — surfacing failures here would block
		// the tool result returning to the agent for "the audit hook
		// timed out," which is the wrong tradeoff.
		const hookOutputCap = 4 * 1024
		_, _ = e.hooks.Dispatch(ctx, types.HookPostToolUse, hooks.Payload{ //nolint:errcheck // best-effort
			"session_id":  req.TurnID,
			"tool_name":   tool.Name,
			"tool_input":  maps.Clone(req.Params),
			"exit_code":   result.ExitCode,
			"stdout":      string(capBytes(result.Stdout, hookOutputCap)),
			"stderr":      string(capBytes(result.Stderr, hookOutputCap)),
			"actor_scope": scopeOf(req.Claims),
		})
	}

	return result, nil
}

// validateBuiltin runs the builtin's built-in validation (if it exposes one)
// before the tool is dispatched. A nil or non-validating dispatcher is a no-op.
func validateBuiltin(ctx context.Context, builtins BuiltinDispatcher, path string, params map[string]string) error {
	name, builtin := isBuiltinPath(path)
	if !builtin {
		return nil
	}
	validator, ok := builtins.(interface {
		ValidateBuiltin(context.Context, string, map[string]string) error
	})
	if !ok {
		return nil
	}
	return validator.ValidateBuiltin(ctx, name, maps.Clone(params))
}

// dispatchTool routes a tool call to either the in-process builtin runner or a
// subprocess, resolving and substituting the argv for the latter.
func (e *Executor) dispatchTool(ctx context.Context, req InvokeRequest, tool *types.ToolDef) (*InvokeResult, error) {
	if name, isBuiltin := isBuiltinPath(tool.Path); isBuiltin {
		return e.runBuiltin(ctx, req, name)
	}
	resolvedPath, rerr := resolveToolPath(tool.Path, e.cfg.AllowedPathRoots)
	if rerr != nil {
		return nil, fmt.Errorf("%w: %q: %v", ErrToolPathInvalid, tool.Path, rerr)
	}
	argv, aerr := substituteArgv(tool.ArgvTemplate, req.Params)
	if aerr != nil {
		return nil, aerr
	}
	return e.runSubprocess(ctx, req, resolvedPath, argv)
}

// runBuiltin dispatches to an in-process handler resolved via the
// Builtins registry. Hooks still fire around this call (caller
// side), but there's no exec, no sandbox, no stderr stream —
// errors go back to the agent as a non-zero exit code + the error
// string in stderr so the agent can reason about them the same way
// it reasons about a subprocess failure.
func (e *Executor) runBuiltin(ctx context.Context, req InvokeRequest, name string) (*InvokeResult, error) {
	if e.builtins == nil {
		return nil, fmt.Errorf("%w: builtin scheme requires SetBuiltins", ErrToolPathInvalid)
	}
	fn, ok := e.builtins.Get(name)
	if !ok {
		return nil, fmt.Errorf("%w: builtin %q not registered", ErrToolPathInvalid, name)
	}
	ctx, slot := withConfinementSlot(ctx)
	stdout, exitCode, err := fn(ctx, req.Params)
	if err != nil {
		return &InvokeResult{
			started:     true,
			ExitCode:    exitCode,
			Stdout:      stdout,
			Stderr:      []byte(err.Error()),
			Confinement: slot.report,
		}, nil
	}
	return &InvokeResult{
		started:     true,
		ExitCode:    exitCode,
		Stdout:      stdout,
		Confinement: slot.report,
	}, nil
}

// runSubprocess performs the actual exec. Environment is built from
// EnvWhitelist only; PATH is NOT implicitly added.
func (e *Executor) runSubprocess(ctx context.Context, req InvokeRequest, path string, argv []string) (*InvokeResult, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = e.cfg.DefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, path, argv...)
	cmd.Dir = e.cfg.WorkDir
	sbPolicy := e.resolvePolicy(req.ToolName)
	whitelist := e.cfg.EnvWhitelist
	if sbPolicy != nil && sbPolicy.EnvWhitelist != nil {
		whitelist = sbPolicy.EnvWhitelist
	}
	cmd.Env = ParentEnv(whitelist)
	// WaitDelay force-closes stdio after context cancel so a child
	// process that inherited our pipes (e.g. sleep inside a shell)
	// can't stall Wait().
	cmd.WaitDelay = executorWaitDelay

	conf, err := sandbox.Apply(cmd, sbPolicy)
	if err != nil {
		return nil, fmt.Errorf("sandbox: %w", err)
	}

	stdout := NewCappedBuffer(e.cfg.MaxOutputBytes)
	stderr := NewCappedBuffer(e.cfg.MaxOutputBytes)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err = execretry.RunWith(runCtx, cmd, conf.Retry)

	result := &InvokeResult{
		started:     cmd.Process != nil,
		Stdout:      stdout.Bytes(),
		Stderr:      stderr.Bytes(),
		Truncated:   stdout.truncated || stderr.truncated,
		Confinement: new(conf.Report()),
	}
	// Keyed off the report, not the exit status, which the tool could produce itself.
	if rerr := result.Confinement.Err(); rerr != nil {
		result.started = false
		return result, fmt.Errorf("sandbox: %w", rerr)
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		result.ExitCode = exitErr.ExitCode()
		return result, nil // non-zero exit is a tool outcome, not a Go error
	}
	if err != nil {
		return result, fmt.Errorf("exec %q: %w", path, err)
	}
	return result, nil
}

// resolvePolicy picks the sandbox Policy for the given tool via the
// fallback chain:
//
//  1. Tool-specific policy set on the Registry via SetPolicy.
//  2. Fleet-wide default on ExecutorConfig.Sandbox.
//  3. nil — no sandbox. sandbox.Apply is a no-op for a nil Policy.
//
// Deliberately separates the "tool has a policy" question from the
// "apply a policy" question so the Executor stays thin — Apply
// already handles nil gracefully, so resolvePolicy just returns
// whatever the chain produces.
func (e *Executor) resolvePolicy(toolName string) *sandbox.Policy {
	if p := e.registry.PolicyFor(toolName); p != nil {
		return p
	}
	return e.cfg.Sandbox
}

// CheckPolicy is the public entry point for policy evaluation
// outside the Invoke path. The agent uses this to gate skill +
// MCP dispatch (which doesn't go through the executor) so skills
// are subject to the same tool:exec policy as builtins. Returns
// ErrPolicyDenied / ErrRequireConfirm / nil identically to the
// internal PolicyAllow.
func (e *Executor) CheckPolicy(ctx context.Context, claims *types.Claims, action, resource string) error {
	return e.PolicyAllow(ctx, claims, action, resource)
}

// PolicyAllow returns nil when policy allows the invocation. Returns
// ErrPolicyDenied for deny and ErrRequireConfirm for require_confirmation
// — callers in Phase 6 will convert ErrRequireConfirm into a
// Channel.Prompt flow.
func (e *Executor) PolicyAllow(ctx context.Context, claims *types.Claims, action, resource string) error {
	if err := checkTaskExecution(ctx); err != nil {
		return err
	}
	dec, err := e.policyDecision(ctx, claims, action, resource)
	if err != nil {
		return err
	}
	switch dec.Effect {
	case types.EffectAllow:
		return nil
	case types.EffectRequireConfirmation:
		// A confirmation the user already gave for this conversation
		// is not asked again. Without this every approval is one-shot
		// and the same prompt returns for the same operation forever,
		// which trains the operator to approve without reading and
		// eventually to switch confirmations off.
		//
		// Only session grants are consulted here. "always" is a
		// policy allow rule, so it is already handled above by
		// Evaluate returning allow — there is nothing to check.
		// The answer the user just gave, for the turn they gave it in.
		// Without this "Approve" resolves the prompt, the turn resumes,
		// and the very same call meets the very same rule — so tapping
		// it produces another keyboard rather than the thing the user
		// approved.
		if turnApproved(ctx, action, resource) {
			e.logger.Debug("policy: approved for this turn",
				"action", action, "resource", resource)
			return nil
		}
		if e.approvalGranted(ctx, action, resource) {
			e.logger.Debug("policy: confirmation already approved for this conversation",
				"action", action, "resource", resource)
			return nil
		}
		return &ConfirmationRequest{inner: fmt.Errorf("%w: %s", ErrRequireConfirm, dec.Reason), AlwaysWithheld: !e.alwaysWouldWaive(ctx, claims, action, resource)}
	default:
		return fmt.Errorf("%w: %s", ErrPolicyDenied, dec.Reason)
	}
}

// alwaysWouldWaive reports whether the exact grant "always" saves would stop this prompt; a rule
// ahead of it would leave a grant that reads as though it works and doesn't. Unknown counts as no.
func (e *Executor) alwaysWouldWaive(ctx context.Context, claims *types.Claims, action, resource string) bool {
	if e.policy == nil {
		return false
	}
	ok, err := e.policy.GrantWouldWaive(ctx, claims, action, resource)
	if err != nil {
		e.logger.Warn("policy: could not tell whether always would take effect", "action", action, "resource", resource, "err", err)
		return false
	}
	return ok
}

// resolveToolPath returns the canonicalised, symlink-resolved path
// of the tool, and verifies it's under an allowed root when roots
// are configured. Defeats several classes of attack:
//
//   - Relative paths that hit PATH lookup unexpectedly
//   - ".." traversal in the stored Path
//   - Symlink at the Path pointing at /bin/rm (or anything else)
//   - A tool registered at /usr/local/bin/x that's been replaced with
//     a symlink to /usr/bin/nc after registration (re-evaluated each
//     invocation, not just at registration time)
func resolveToolPath(path string, allowedRoots []string) (string, error) {
	if path == "" {
		return "", errors.New("empty path")
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("path %q is not absolute", path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("evalsymlinks: %w", err)
	}
	// Reject any ".." after resolution. EvalSymlinks normally resolves
	// these but we belt-and-braces in case of future refactors.
	if strings.Contains(resolved, "/../") || strings.HasSuffix(resolved, "/..") {
		return "", fmt.Errorf("resolved path contains traversal segments: %q", resolved)
	}
	if len(allowedRoots) > 0 {
		if !anyRootContains(resolved, allowedRoots) {
			return "", fmt.Errorf("resolved path %q is outside allowed roots", resolved)
		}
	}
	return resolved, nil
}

// anyRootContains returns true when resolved sits under one of the
// roots. Roots are also canonicalised so symlinks in root paths don't
// break containment.
func anyRootContains(resolved string, roots []string) bool {
	for _, root := range roots {
		rootResolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		// Use filepath.Rel to check that resolved is inside rootResolved
		// without being fooled by shared prefixes ("/a" vs "/ab").
		rel, err := filepath.Rel(rootResolved, resolved)
		if err != nil {
			continue
		}
		if rel == "." || (!strings.HasPrefix(rel, "..") && rel != "") {
			return true
		}
	}
	return false
}

// substituteArgv replaces exact-match {placeholder} entries in tmpl
// with values from params. Partial string substitution is supported
// — since we pass argv as an array (no shell), metacharacters in
// substituted values are preserved as literal argument bytes.
//
// A placeholder appearing in the template must have a value in params;
// missing → ErrMissingParam. Extra keys in params are ignored (not
// required by any placeholder).
func substituteArgv(tmpl []string, params map[string]string) ([]string, error) {
	out := make([]string, len(tmpl))
	for i, segment := range tmpl {
		replaced := segment
		// Find every {key} token and substitute. Missing values are an error.
		for {
			start := strings.Index(replaced, "{")
			if start < 0 {
				break
			}
			end := strings.Index(replaced[start:], "}")
			if end < 0 {
				break
			}
			key := replaced[start+1 : start+end]
			val, ok := params[key]
			if !ok {
				return nil, fmt.Errorf("%w: %q in argv[%d]=%q", ErrMissingParam, key, i, segment)
			}
			replaced = replaced[:start] + val + replaced[start+end+1:]
		}
		out[i] = replaced
	}
	return out, nil
}

// ParentEnv returns only the named variables from this process's
// environment, so secrets like API keys never reach a subprocess by
// default. Never nil: a nil exec.Cmd.Env inherits everything.
func ParentEnv(whitelist []string) []string {
	env := make([]string, 0, len(whitelist))
	for _, name := range whitelist {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// capBytes returns b if len(b) <= n, else b[:n].
func capBytes(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	return b[:n]
}

// CappedBuffer is a bytes.Buffer that stops writing once cap is hit
// and flags itself as truncated. Writes that exceed cap still return
// nil error so the subprocess isn't killed by a "broken pipe" — we
// just drop the tail.
type CappedBuffer struct {
	buf       bytes.Buffer
	cap       int64
	truncated bool
}

// NewCappedBuffer returns a buffer that discards anything past
// limit bytes and remembers that it did.
func NewCappedBuffer(limit int64) *CappedBuffer { return &CappedBuffer{cap: limit} }

// Truncated reports whether any write was discarded because the cap
// was reached.
func (c *CappedBuffer) Truncated() bool { return c.truncated }

func (c *CappedBuffer) Write(p []byte) (int, error) {
	remaining := c.cap - int64(c.buf.Len())
	if remaining <= 0 {
		c.truncated = true
		return len(p), nil
	}
	if int64(len(p)) > remaining {
		c.buf.Write(p[:remaining])
		c.truncated = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

// Bytes returns the captured bytes. Caller must not retain across
// further writes (Buffer reuses its backing array).
func (c *CappedBuffer) Bytes() []byte { return c.buf.Bytes() }

// scopeOf returns the JWT scope for logging/audit attribution, or
// empty when claims are missing.
func scopeOf(c *types.Claims) string {
	if c == nil {
		return ""
	}
	return c.Scope
}

func (e *Executor) hasPreHooks(tool, turn string, claims *types.Claims) bool {
	return e.hooks.HasMatching(types.HookPreToolUse, hooks.Payload{"tool_name": tool, "session_id": turn, "cwd": e.cfg.WorkDir, "actor_scope": scopeOf(claims)})
}

// confirmTurnExposure is independent of reusable policy grants and never widens a denial.
// exposureHeld is true when the turn's data must not leave without asking.
// A private read holds only retrieval; other risky tools follow the owner's exposed_actions mode.
func exposureHeld(ctx context.Context, retrieval bool) bool {
	return turn.ProvenanceFrom(ctx) == turn.ProvenanceDerived || (retrieval && turn.PrivateReadFrom(ctx))
}

func (e *Executor) confirmTurnExposure(ctx context.Context, tool *types.ToolDef, params map[string]string) (context.Context, error) {
	name := tool.Name
	if edge := turn.CeilingRefusal(ctx, name, tool.RiskTier); edge != "" {
		return ctx, fmt.Errorf("%w: tool %q exceeds ceiling %s", ErrPolicyDenied, name, edge)
	}
	mode, _ := ctx.Value(exposedActionsKey{}).(types.ExposedActions)
	builtin := strings.HasPrefix(tool.Path, BuiltinScheme)
	// DECISION: a declared flag beats naming tools here, so persistent writes opt in from their own definition.
	risky := tool.RiskTier == types.RiskCommunicating || tool.RiskTier == types.RiskIrreversible || tool.ConfirmsOnExposure(params)
	readOnly := tool.Effects != nil && tool.Effects.Valid() && tool.Effects.State == types.ToolReads
	// A read from the owner's own connector account can't send data anywhere an attacker chooses.
	connectorRead := builtin && turn.ConnectorTool(name) && readOnly && !tool.Effects.Reads
	// Retrieval is exempt only on the builtin dispatch path, never by an external tool's name.
	retrieval := builtin && tool.RiskTier == types.RiskCommunicating && (name == "fetch_url" || name == "web_search")
	held := exposureHeld(ctx, retrieval)
	exposed := turn.ExposureFrom(ctx) && risky && !connectorRead && !tool.OperatorRead
	reason := ""
	if exposed && (held || (!retrieval && mode != types.ExposedActionsOff)) {
		reason = turnExposureReason
		if !held {
			reason = exposedActionsReason
			if source := turn.ExposureToolFrom(ctx); source != "" {
				reason += " from " + source
			}
		}
		// Deny applies to the stricter private-data case too; off never disables it.
		if mode == types.ExposedActionsDeny {
			return ctx, fmt.Errorf("%w: exposed_actions=%q refuses %s: %s", ErrPolicyDenied, mode, name, reason)
		}
		if exemptCtx, ok := e.exposureExemption(ctx, tool, params); ok {
			return exemptCtx, nil
		}
	}
	// Undeclared effects cannot prove an external tool read-only; execution always needs approval.
	if reason == "" && turn.RestrictionsFrom(ctx).GetFlagged() && (!readOnly || !builtin) {
		reason = flaggedWorkReason
	}
	if reason == "" || turnApproved(ctx, turnExposureAction, name) {
		return ctx, nil
	}
	return ctx, &ConfirmationRequest{inner: ErrRequireConfirm, Action: turnExposureAction, Resource: name, Summary: reason}
}

// Skills have no builtin risk declaration, so sending their arguments counts as communication.
// live is the dispatcher's current tier for name; when it is higher than the registry's, it applies.
func (e *Executor) checkSkillPolicy(ctx context.Context, claims *types.Claims, name string, operatorRead bool, live types.RiskTier) error {
	if err := e.CheckPolicy(ctx, claims, "tool:exec", name); err != nil {
		return err
	}
	tool := &types.ToolDef{Name: name, RiskTier: types.RiskCommunicating}
	// Skills dispatch first, so a colliding name must not borrow a builtin exemption.
	if registered, ok := e.registry.Get(name); ok && !strings.HasPrefix(registered.Path, BuiltinScheme) {
		tool = registered
	}
	// The exemption holds only when the dispatcher that will run the call declared it too.
	if tool.OperatorRead && !operatorRead {
		unexempt := *tool
		unexempt.OperatorRead = false
		tool = &unexempt
	}
	if live.Above(tool.RiskTier) {
		raised := *tool
		raised.RiskTier = live
		tool = &raised
	}
	// Denials come first: a ceiling or exposure refusal must not soften into a question.
	if _, err := e.confirmTurnExposure(ctx, tool, nil); err != nil {
		return err
	}
	// A wildcard over the whole server is not an answer about this tool; irreversible MCP tools ask.
	if tool.RiskTier == types.RiskIrreversible && strings.HasPrefix(tool.Path, "mcp:") {
		return e.confirmIrreversibleExternal(ctx, claims, tool)
	}
	return nil
}

// exactAllow reports whether a rule naming the tool exactly allows it, even beneath a broader allow.
func (e *Executor) exactAllow(ctx context.Context, claims *types.Claims, name string) (bool, error) {
	if e.policy != nil {
		return e.policy.ExactAllow(ctx, claims, "tool:exec", name)
	}
	// A fallback evaluator offers only its winning rule.
	dec, err := e.policyDecision(ctx, claims, "tool:exec", name)
	return dec.Effect == types.EffectAllow && dec.Resource == name, err
}

// confirmIrreversibleExternal waives only an exact grant or an answer already given.
func (e *Executor) confirmIrreversibleExternal(ctx context.Context, claims *types.Claims, tool *types.ToolDef) error {
	exact, err := e.exactAllow(ctx, claims, tool.Name)
	if err != nil {
		return err
	}
	if exact {
		return nil
	}
	if turnApproved(ctx, "tool:exec", tool.Name) || e.approvalGranted(ctx, "tool:exec", tool.Name) {
		return nil
	}
	// Conversation approval always works here; "always" only when a saved grant would stop the asking.
	return &ConfirmationRequest{inner: ErrRequireConfirm, Action: "tool:exec", Resource: tool.Name, Summary: irreversibleMCPReason, Grantable: true,
		AlwaysWithheld: !e.alwaysWouldWaive(ctx, claims, "tool:exec", tool.Name)}
}
