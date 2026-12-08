package node

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/tools"
)

var fullHost = sandbox.CapabilityReport{
	OS:                      "linux",
	LandlockSupported:       true,
	LandlockABIVersion:      sandbox.LandlockScopesABI,
	SeccompSupported:        true,
	UserNamespacesSupported: true,
	NoNewPrivsSupported:     true,
	NetNamespacesSupported:  true,
	PrivateRootSupported:    true,
}

func TestMissingSandboxMechanisms(t *testing.T) {
	t.Parallel()
	pathsOnly := &sandbox.Policy{AllowedPaths: []string{"/srv"}}
	seccompOnly := &sandbox.Policy{Seccomp: sandbox.SeccompPolicy{Deny: []string{"ptrace"}}}
	namespacesOnly := &sandbox.Policy{Namespaces: sandbox.NamespaceSet{User: true}}
	noLandlock, noSeccomp, noUserNS := fullHost, fullHost, fullHost
	noLandlock.LandlockSupported = false
	noLandlock.LandlockABIVersion = 0
	noSeccomp.SeccompSupported = false
	noUserNS.UserNamespacesSupported = false
	noUserNS.PrivateRootSupported = false
	// User namespaces allowed, but the mount setup a private root needs refused.
	noRoot := fullHost
	noRoot.PrivateRootSupported = false
	belowScopes := fullHost
	belowScopes.LandlockABIVersion = sandbox.LandlockScopesABI - 1

	cases := []struct {
		name     string
		report   sandbox.CapabilityReport
		policies []*sandbox.Policy
		want     []string
	}{
		{"host supports everything", fullHost, []*sandbox.Policy{subprocessPolicyShape, shellPolicyShape}, nil},
		{"no policies", sandbox.CapabilityReport{}, nil, nil},
		{"non-linux stub with skills", sandbox.CapabilityReport{OS: "non-linux", SandboxMode: "none"},
			[]*sandbox.Policy{subprocessPolicyShape}, []string{"landlock", "landlock_scopes", "seccomp", "user_namespaces", "private_root", "no_new_privs"}},
		{"landlock missing, shell uses it", noLandlock, []*sandbox.Policy{shellPolicyShape}, []string{"landlock", "landlock_scopes"}},
		{"landlock below ABI 6, shell asks for the scopes", belowScopes, []*sandbox.Policy{shellPolicyShape}, []string{"landlock_scopes"}},
		{"landlock missing, no policy uses paths", noLandlock, []*sandbox.Policy{seccompOnly, namespacesOnly}, []string{"landlock_scopes"}},
		{"seccomp missing, normalised into a paths-only policy", noSeccomp, []*sandbox.Policy{pathsOnly}, []string{"seccomp"}},
		{"seccomp missing, namespaces alone do not normalise into it", noSeccomp, []*sandbox.Policy{namespacesOnly}, nil},
		{"user namespaces missing, shell does not use them", noUserNS, []*sandbox.Policy{shellPolicyShape}, nil},
		{"private root refused, skills use one", noRoot, []*sandbox.Policy{shellPolicyShape, subprocessPolicyShape}, []string{"private_root"}},
		{"user namespaces missing, skills use them", noUserNS, []*sandbox.Policy{shellPolicyShape, subprocessPolicyShape}, []string{"user_namespaces", "private_root"}},
		{"bare host, operator policies only", sandbox.CapabilityReport{}, []*sandbox.Policy{namespacesOnly, pathsOnly},
			[]string{"landlock", "landlock_scopes", "seccomp", "user_namespaces", "no_new_privs"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := missingSandboxMechanisms(tc.report, tc.policies); !slices.Equal(got, tc.want) {
				t.Errorf("missing = %v, want %v", got, tc.want)
			}
		})
	}
	// Cleanup runs after the parallel subtests, which is when the copy could have been touched.
	t.Cleanup(func() {
		if len(pathsOnly.Seccomp.Deny) != 0 {
			t.Error("judging a policy must not normalise the caller's copy")
		}
	})
}

func TestWarnSandboxGaps(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		report   sandbox.CapabilityReport
		operator map[string]*sandbox.Policy
		want     string
	}{
		{"silent when the host supports everything", fullHost,
			map[string]*sandbox.Policy{"git": {AllowedPaths: []string{"/srv"}}}, ""},
		{"silent when nothing asks for the missing mechanism", sandbox.CapabilityReport{OS: "linux"}, nil, ""},
		{"names the mechanisms an operator policy needs", sandbox.CapabilityReport{OS: "linux"},
			map[string]*sandbox.Policy{"git": {AllowedPaths: []string{"/srv"}}}, "missing=\"[landlock landlock_scopes seccomp no_new_privs]\""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			n := &Node{toolRegistry: tools.NewRegistry(), log: slog.New(slog.NewTextHandler(&buf, nil))}
			n.warnSandboxGaps(tc.report, tc.operator)
			got := buf.String()
			if tc.want == "" {
				if got != "" {
					t.Errorf("expected no log, got %q", got)
				}
				return
			}
			if !strings.Contains(got, "level=WARN") || !strings.Contains(got, tc.want) {
				t.Errorf("log %q does not carry a WARN with %s", got, tc.want)
			}
		})
	}
}

// A host that cannot apply a required mechanism refuses to start, and
// one that can installs the list for every later Apply.
func TestApplySandboxRequireFailsBootOnAMissingMechanism(t *testing.T) {
	t.Cleanup(func() { sandbox.SetRequired(nil) })
	noLandlock := fullHost
	noLandlock.LandlockSupported = false
	noLandlock.LandlockABIVersion = 0
	n := &Node{log: slog.New(slog.DiscardHandler)}
	n.cfg.SandboxRequire = []string{sandbox.MechSeccomp, sandbox.MechLandlock}

	err := n.applySandboxRequire(noLandlock)
	if err == nil || !strings.Contains(err.Error(), "landlock") || strings.Contains(err.Error(), "seccomp,") {
		t.Fatalf("boot with landlock required on a host without it: %v", err)
	}
	if len(sandbox.Required()) != 0 {
		t.Error("a failed boot still installed the requirement")
	}
	if err := n.applySandboxRequire(fullHost); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sandbox.Required(), n.cfg.SandboxRequire) {
		t.Errorf("Required = %v", sandbox.Required())
	}
	belowScopes := fullHost
	belowScopes.LandlockABIVersion = sandbox.LandlockScopesABI - 1
	if got := requiredButUnavailable(belowScopes, []string{sandbox.MechLandlockScopes, sandbox.MechLandlock}); !slices.Equal(got, []string{sandbox.MechLandlockScopes}) {
		t.Errorf("ABI 5 host = %v", got)
	}
	refused := fullHost
	refused.PrivateRootSupported = false
	if got := requiredButUnavailable(refused, []string{sandbox.MechUserNS, sandbox.MechPrivateRoot}); !slices.Equal(got, []string{sandbox.MechPrivateRoot}) {
		t.Errorf("host refusing mount setup = %v", got)
	}
	if got := requiredButUnavailable(sandbox.CapabilityReport{}, []string{sandbox.MechNetNS, sandbox.MechNoNewPrivs}); !slices.Equal(got, []string{sandbox.MechNoNewPrivs, sandbox.MechNetNS}) {
		t.Errorf("bare host = %v", got)
	}
}
