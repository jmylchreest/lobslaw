//go:build linux

package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/sandbox/sandboxtest"
)

// checkNoCapabilities fails unless every capability set in a
// /proc/<pid>/status dump is empty and NoNewPrivs still holds.
func checkNoCapabilities(t *testing.T, status string) {
	t.Helper()
	for _, set := range []string{"CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb"} {
		if !strings.Contains(status, "\n"+set+":\t0000000000000000\n") {
			t.Errorf("SECURITY: the target kept %s:\n%s", set, status)
		}
	}
	if !strings.Contains(status, "\nNoNewPrivs:\t1\n") {
		t.Errorf("the target lost NoNewPrivs:\n%s", status)
	}
}

// uid 0 in its own user namespace is the case that matters: before the
// drop it held CAP_NET_ADMIN and CAP_SYS_ADMIN there across execve.
func TestTheTargetHoldsNoCapabilities(t *testing.T) {
	bin := buildHelperBinary(t)
	cases := []struct {
		name   string
		policy *sandbox.Policy
		uid0   bool
	}{
		{"uid 0 in a user namespace", &sandbox.Policy{
			Namespaces: sandbox.NamespaceSet{User: true, PID: true},
			NoNewPrivs: true, Seccomp: sandbox.DefaultSeccompPolicy,
		}, true},
		{"the helper's own credentials", &sandbox.Policy{NoNewPrivs: true, Seccomp: sandbox.DefaultSeccompPolicy}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.uid0 {
				sandboxtest.RequireCapableUserNS(t)
			} else if os.Geteuid() != 0 {
				t.Skip("an unprivileged helper has no bounding set to drop")
			}
			rep, out := runConfined(t, bin, tc.policy, "/bin/cat", "/proc/self/status")
			if tc.uid0 && !strings.Contains(out, "\nUid:\t0\t") {
				t.Fatalf("the target is not uid 0 in its namespace:\n%s", out)
			}
			checkNoCapabilities(t, out)
			if !rep.CapsDropped || rep.Error != "" || !strings.Contains(rep.String(), "caps_dropped") {
				t.Errorf("report = %+v (%s), want caps_dropped", rep, rep)
			}
		})
	}
}

// nft needs CAP_NET_ADMIN in the namespace, so the rules only install if
// the drop comes after them.
func TestNetfilterInstallsBeforeTheCapabilityDrop(t *testing.T) {
	if _, err := exec.LookPath("nft"); err != nil {
		if _, err := os.Stat("/usr/sbin/nft"); err != nil {
			t.Skip("nft is not installed")
		}
	}
	sandboxtest.RequireCapableUserNS(t)
	bin := buildHelperBinary(t)
	p := &sandbox.Policy{
		Namespaces:    sandbox.NamespaceSet{User: true, PID: true, Network: true},
		NetworkFilter: true,
		NoNewPrivs:    true,
		Seccomp:       sandbox.DefaultSeccompPolicy,
	}
	rep, out := runConfined(t, bin, p, "/bin/cat", "/proc/self/status")
	if !rep.NetFilter || !rep.CapsDropped || rep.Error != "" {
		t.Errorf("report = %+v, want netfilter applied and caps dropped", rep)
	}
	checkNoCapabilities(t, out)
}
