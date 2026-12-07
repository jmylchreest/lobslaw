//go:build !linux

package sandbox

import (
	"errors"
	"os/exec"
	"testing"
)

// A paths-only policy is a Landlock policy, which nothing here can
// enforce, so it must refuse rather than run the tool unconfined.
func TestApplyRefusesPathsOnlyPolicy(t *testing.T) {
	t.Parallel()
	cases := map[string]*Policy{
		"mounts":        {Mounts: []PolicyMount{{Path: "/srv", Read: true}}},
		"allowed paths": {AllowedPaths: []string{"/srv"}},
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := Apply(exec.Command("/usr/bin/true"), p); !errors.Is(err, ErrUnsupportedPlatform) {
				t.Errorf("Apply = %v, want ErrUnsupportedPlatform", err)
			}
		})
	}
}

func TestApplyAllowsUnconfinedPolicy(t *testing.T) {
	t.Parallel()
	for name, p := range map[string]*Policy{"nil": nil, "empty": {}} {
		if _, err := Apply(exec.Command("/usr/bin/true"), p); err != nil {
			t.Errorf("%s: Apply = %v, want nil", name, err)
		}
	}
}
