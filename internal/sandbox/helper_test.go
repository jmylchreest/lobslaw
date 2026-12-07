package sandbox

import (
	"os"
	"strings"
	"testing"
)

// A test binary's own flags must never be mistaken for a helper.
func TestRunHelperIgnoresOtherArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"-test.run=x"}, {"sandbox"}} {
		if RunHelper(args, nil) {
			t.Errorf("RunHelper(%q) claimed the process", args)
		}
	}
	if !IsHelper(HelperSubcommand) || !IsHelper(RelaySubcommand) {
		t.Error("a hidden subcommand is not in the helper table")
	}
}

func TestParseTargetInvocationStripsDoubleDash(t *testing.T) {
	t.Parallel()
	target, argv, err := parseTargetInvocation([]string{"--", "/bin/echo", "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if target != "/bin/echo" {
		t.Errorf("target: got %q, want /bin/echo", target)
	}
	if len(argv) != 2 || argv[0] != "/bin/echo" || argv[1] != "hi" {
		t.Errorf("argv: got %v, want [/bin/echo hi]", argv)
	}
}

func TestParseTargetInvocationWithoutDoubleDash(t *testing.T) {
	t.Parallel()
	target, argv, err := parseTargetInvocation([]string{"/bin/true"})
	if err != nil {
		t.Fatal(err)
	}
	if target != "/bin/true" || len(argv) != 1 || argv[0] != "/bin/true" {
		t.Errorf("got target=%q argv=%v", target, argv)
	}
}

func TestParseTargetInvocationRejectsEmpty(t *testing.T) {
	t.Parallel()
	if _, _, err := parseTargetInvocation(nil); err == nil {
		t.Error("empty args should be rejected")
	}
	if _, _, err := parseTargetInvocation([]string{"--"}); err == nil {
		t.Error("`--` alone should be rejected")
	}
}

func TestParseTargetInvocationRejectsRelativePath(t *testing.T) {
	t.Parallel()
	if _, _, err := parseTargetInvocation([]string{"--", "bin/echo"}); err == nil {
		t.Error("SECURITY: relative target path should be rejected")
	}
}

// An absent policy must fail before the helper can replace this process.
func TestRunSandboxExecRequiresPolicy(t *testing.T) {
	for _, unset := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty", true: "unset"}[unset], func(t *testing.T) {
			t.Setenv(PolicyEnvVar, "")
			if unset {
				if err := os.Unsetenv(PolicyEnvVar); err != nil {
					t.Fatal(err)
				}
			}
			err := runExec([]string{"--", "/bin/true"})
			if err == nil || !strings.Contains(err.Error(), PolicyEnvVar+" is required") {
				t.Fatalf("expected missing-policy error, got %v", err)
			}
		})
	}
}

func TestRunSandboxExecDecodesSuppliedPolicy(t *testing.T) {
	raw, err := EncodePolicy(&Policy{NoNewPrivs: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(PolicyEnvVar, raw)
	// Invalid target stops before exec, after decoding and scrubbing the policy.
	err = runExec([]string{"relative"})
	if err == nil || !strings.Contains(err.Error(), "must be absolute") {
		t.Fatalf("expected target validation, got %v", err)
	}
	if _, ok := os.LookupEnv(PolicyEnvVar); ok {
		t.Fatal("policy was not scrubbed")
	}
}
