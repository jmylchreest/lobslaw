package sandbox

import (
	"errors"
	"os/exec"
	"slices"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/config"
)

// The config vocabulary and the mechanism names are declared apart, so
// pkg/config stays free of internal imports; this holds them together.
func TestConfigMechanismsMatchTheSandbox(t *testing.T) {
	t.Parallel()
	want := []string{MechLandlock, MechLandlockScopes, MechSeccomp, MechNoNewPrivs, MechNetNS, MechUserNS, MechPrivateRoot}
	if !slices.Equal(slices.Sorted(slices.Values(config.SandboxMechanisms)), slices.Sorted(slices.Values(want))) {
		t.Errorf("config.SandboxMechanisms = %v, want %v", config.SandboxMechanisms, want)
	}
}

func TestReportRefusalIsKeyedOffTheReport(t *testing.T) {
	t.Parallel()
	if err := (EnforcementReport{Sandboxed: true}).Err(); err != nil {
		t.Errorf("no refusal recorded, got %v", err)
	}
	refused, ok := errors.AsType[*RefusedError](EnforcementReport{Refused: MechSeccomp}.Err())
	if !ok || refused.Mechanism != MechSeccomp {
		t.Errorf("Err = %v", refused)
	}
	full := EnforcementReport{Sandboxed: true, NoNewPrivs: true, LandlockABI: 5, SeccompRules: 3, NetNS: true}
	if m := full.unapplied([]string{MechLandlock, MechSeccomp, MechNoNewPrivs, MechNetNS, MechUserNS}); m != "" {
		t.Errorf("everything applied, unapplied = %q", m)
	}
	noLandlock := full
	noLandlock.LandlockABI = 0
	if m := noLandlock.unapplied([]string{MechSeccomp, MechLandlock}); m != MechLandlock {
		t.Errorf("unapplied = %q, want landlock", m)
	}
}

func TestWithRequiredAddsTheNodeList(t *testing.T) {
	// Not parallel: the node-wide list is process state.
	t.Cleanup(func() { SetRequired(nil) })
	p := &Policy{NoNewPrivs: true, Require: []string{MechSeccomp}}
	if withRequired(p) != p {
		t.Error("with nothing node-wide the policy must pass through untouched")
	}
	SetRequired([]string{MechLandlock, MechSeccomp})
	got := withRequired(p)
	if !slices.Equal(got.Require, []string{MechLandlock, MechSeccomp}) || len(p.Require) != 1 {
		t.Errorf("Require = %v (caller's %v)", got.Require, p.Require)
	}
	if nilPolicy := withRequired(nil); nilPolicy == nil || len(nilPolicy.Require) != 2 {
		t.Error("a tool with no policy escaped the requirement")
	}
	// No kernel applies what the policy never asks for, so it is refused before any spawn.
	if _, err := Apply(exec.Command("/bin/true"), nil); err == nil {
		t.Error("Apply(nil) under a requirement ran unrefused")
	} else if _, ok := errors.AsType[*RefusedError](err); !ok {
		t.Errorf("Apply(nil) under a requirement = %v, want a refusal", err)
	}
}
