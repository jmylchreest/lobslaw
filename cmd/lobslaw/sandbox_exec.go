package main

import "github.com/jmylchreest/lobslaw/internal/sandbox"

// dispatchSandboxHelper runs the hidden reexec subcommands
// (`sandbox-exec`, `sandbox-relay`) from the shared table in
// internal/sandbox. It exits the process when args name one.
func dispatchSandboxHelper(args []string) bool {
	return sandbox.RunHelper(args, func(err error) { diagnosticln(err) })
}
