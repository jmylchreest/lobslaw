package sandbox

import (
	"errors"
	"fmt"
	"os"
)

// helpers are the hidden subcommands a parent reexecs /proc/self/exe
// into. Neither returns on success.
var helpers = map[string]func(args []string) error{
	HelperSubcommand:    runExec,
	RelaySubcommand:     RunRelay,
	RootProbeSubcommand: runRootProbe,
}

// IsHelper reports whether name is one of the hidden subcommands.
func IsHelper(name string) bool {
	_, ok := helpers[name]
	return ok
}

// RunHelper runs the hidden subcommand args[0] names and exits the
// process; it returns false when args name none. logErr receives the
// failure, or it goes to stderr when nil. Test binaries call it from
// init so Apply can reexec them as the helper.
func RunHelper(args []string, logErr func(error)) bool {
	if len(args) == 0 {
		return false
	}
	run, ok := helpers[args[0]]
	if !ok {
		return false
	}
	err := run(args[1:])
	if err == nil {
		err = errors.New("returned without error (unreachable)")
	}
	err = fmt.Errorf("lobslaw %s: %w", args[0], err)
	if logErr != nil {
		logErr(err)
	} else {
		_, _ = fmt.Fprintln(os.Stderr, err)
	}
	if _, refused := errors.AsType[*RefusedError](err); refused {
		os.Exit(RequireExitCode)
	}
	os.Exit(1)
	return true
}

// runExec is `lobslaw sandbox-exec -- /real/tool args...`. The policy
// comes from PolicyEnvVar, which keeps it out of argv and ps.
func runExec(args []string) error {
	raw := os.Getenv(PolicyEnvVar)
	if raw == "" {
		return fmt.Errorf("%s is required", PolicyEnvVar)
	}
	policy, err := DecodePolicy(raw)
	if err != nil {
		return err
	}
	// Meta-information about the wrapper, never the target's.
	if err := os.Unsetenv(PolicyEnvVar); err != nil {
		return fmt.Errorf("unset %s: %w", PolicyEnvVar, err)
	}
	target, argv, err := parseTargetInvocation(args)
	if err != nil {
		return err
	}
	report, err := ReportFile()
	if err != nil {
		return err
	}
	return InstallAndExec(policy, report, target, argv, os.Environ())
}

// parseTargetInvocation splits `["--", "/bin/tool", "arg1"]` into the
// target and its argv. The leading `--` is optional; the target must be
// absolute.
func parseTargetInvocation(args []string) (string, []string, error) {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return "", nil, fmt.Errorf("no target specified after `--`")
	}
	target := args[0]
	if len(target) == 0 || target[0] != '/' {
		return "", nil, fmt.Errorf("target path %q must be absolute", target)
	}
	argv := append([]string{target}, args[1:]...)
	return target, argv, nil
}
