//go:build linux

package sandbox_test

import (
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/tools"
)

func checkChildPolicyDefaults(t *testing.T, cmd *exec.Cmd, mounts []sandbox.PolicyMount) {
	t.Helper()
	for _, entry := range slices.Backward(cmd.Env) {

		if raw, ok := strings.CutPrefix(entry, sandbox.PolicyEnvVar+"="); ok {
			child, err := sandbox.DecodePolicy(raw)
			if err != nil {
				t.Error(err)
				return
			}
			if !child.NoNewPrivs || !reflect.DeepEqual(child.Seccomp, sandbox.DefaultSeccompPolicy) || !reflect.DeepEqual(child.Mounts, mounts) {
				t.Errorf("child did not receive defaults: %+v", child)
			}
			return
		}
	}
	t.Error("no child sandbox policy")
}

func TestApplyPreservesCallerPolicy(t *testing.T) {
	p := &sandbox.Policy{Mounts: []sandbox.PolicyMount{{Path: "/tmp", Read: true}}}
	before, err := sandbox.EncodePolicy(p)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/true")
	cmd.Env = []string{sandbox.PolicyEnvVar + "=stale"}
	conf, err := sandbox.Apply(cmd, p)
	if err != nil {
		t.Fatal(err)
	}
	defer conf.Report()
	checkChildPolicyDefaults(t, cmd, p.Mounts)
	after, err := sandbox.EncodePolicy(p)
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatal("Apply mutated caller NoNewPrivs/Seccomp")
	}
}

// Each goroutine owns its command but shares the registry policy, as the
// subprocess executor does. Apply only prepares commands; none are started.
// Run with -race: this concurrent regression detects shared writes, while
// TestApplyPreservesCallerPolicy detects mutation without the race detector.
func TestApplySharedRegistryPolicyConcurrently(t *testing.T) {
	registry := tools.NewRegistry()
	for range 30 {
		p := &sandbox.Policy{Mounts: []sandbox.PolicyMount{{Path: "/tmp", Read: true}}}
		registry.SetPolicy("probe", p)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				<-start
				cmd := exec.Command("/bin/true")
				conf, err := sandbox.Apply(cmd, registry.PolicyFor("probe"))
				if err != nil {
					t.Error(err)
					return
				}
				defer conf.Report()
				checkChildPolicyDefaults(t, cmd, p.Mounts)
			})
		}
		close(start)
		wg.Wait()
	}
}
