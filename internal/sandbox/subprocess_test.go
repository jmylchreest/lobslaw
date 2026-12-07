package sandbox

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSubprocessPolicyBuild(t *testing.T) {
	t.Parallel()
	base := NamespaceSet{User: true, PID: true, IPC: true, UTS: true}
	tmp := PolicyMount{Path: "/tmp", Read: true, Write: true}
	rx := func(p string) PolicyMount { return PolicyMount{Path: p, Read: true, Exec: true} }
	cases := map[string]struct {
		in   SubprocessPolicy
		want *Policy
	}{
		"zero": {SubprocessPolicy{}, &Policy{Namespaces: base, NoNewPrivs: true, Mounts: []PolicyMount{tmp}}},
		"exec dirs in order, relative skipped": {
			SubprocessPolicy{ExecDirs: []string{"/skill", ".", "python3", "/usr/bin"}},
			&Policy{Namespaces: base, NoNewPrivs: true, Mounts: []PolicyMount{rx("/skill"), rx("/usr/bin"), tmp}},
		},
		"isolated": {
			SubprocessPolicy{Isolated: true},
			&Policy{Namespaces: NamespaceSet{User: true, PID: true, IPC: true, UTS: true, Network: true},
				NoNewPrivs: true, NetworkFilter: true, Mounts: []PolicyMount{tmp}},
		},
		"isolated with dns": {
			SubprocessPolicy{Isolated: true, AllowDNS: true},
			&Policy{Namespaces: NamespaceSet{User: true, PID: true, IPC: true, UTS: true, Network: true},
				NoNewPrivs: true, NetworkFilter: true, NetworkAllowDNS: true, Mounts: []PolicyMount{tmp}},
		},
		"host namespaces": {SubprocessPolicy{HostNamespaces: true}, &Policy{NoNewPrivs: true, Mounts: []PolicyMount{tmp}}},
		"host namespaces ignored when isolated": {
			SubprocessPolicy{Isolated: true, HostNamespaces: true},
			&Policy{Namespaces: NamespaceSet{User: true, PID: true, IPC: true, UTS: true, Network: true},
				NoNewPrivs: true, NetworkFilter: true, Mounts: []PolicyMount{tmp}},
		},
		// DNS only means something inside a filtered namespace.
		"dns without isolation": {SubprocessPolicy{AllowDNS: true}, &Policy{Namespaces: base, NoNewPrivs: true, Mounts: []PolicyMount{tmp}}},
	}
	for name, tc := range cases {
		got := tc.in.Build()
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, tc.want)
		}
		if err := got.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExtendAddsOperatorGrantsAndKeepsTheBase(t *testing.T) {
	t.Parallel()
	base := SubprocessPolicy{ExecDirs: []string{"/opt/server"}}.Build()
	before := *base
	op := &Policy{
		Mounts:     []PolicyMount{{Path: "/srv/data", Read: true}},
		Namespaces: NamespaceSet{Mount: true},
		Seccomp:    SeccompPolicy{Deny: []string{"getppid"}},
	}
	got, err := base.Extend(op)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.Mounts, op.Mounts[0]) || !slices.Contains(got.Mounts, PolicyMount{Path: "/opt/server", Read: true, Exec: true}) {
		t.Errorf("mounts = %+v, want the base's and the operator's", got.Mounts)
	}
	// An operator file without [namespaces] must not drop the base's.
	if want := (NamespaceSet{User: true, PID: true, IPC: true, UTS: true, Mount: true}); got.Namespaces != want {
		t.Errorf("namespaces = %+v, want %+v", got.Namespaces, want)
	}
	if !slices.Contains(got.Seccomp.Deny, "getppid") || !slices.Contains(got.Seccomp.Deny, "ptrace") {
		t.Errorf("seccomp = %v, want the default list plus getppid", got.Seccomp.Deny)
	}
	if !got.NoNewPrivs {
		t.Error("NoNewPrivs was dropped")
	}
	if !reflect.DeepEqual(*base, before) {
		t.Error("Extend modified its receiver")
	}
}

func TestExtendCannotRemoveIsolation(t *testing.T) {
	t.Parallel()
	isolated := SubprocessPolicy{Isolated: true}.Build()
	got, err := isolated.Extend(&Policy{NoNewPrivs: true})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Namespaces.Network || !got.NetworkFilter {
		t.Errorf("an operator file dropped network isolation: %+v", got)
	}
}

func TestExtendRefusesWhatItCannotApply(t *testing.T) {
	t.Parallel()
	base := SubprocessPolicy{}.Build()
	for name, op := range map[string]*Policy{
		"cpu":                {CPUQuota: 1000},
		"memory":             {MemoryLimitMB: 64},
		"command deny":       {DangerousCmdsDeny: []string{"rm -rf /"}},
		"cidr without nft":   {NetworkAllowCIDR: []string{"10.0.0.0/8"}},
		"dns without filter": {NetworkAllowDNS: true},
	} {
		if _, err := base.Extend(op); err == nil {
			t.Errorf("%s: accepted a control the helper would ignore", name)
		}
	}
	// Inside an isolated base the filter is already on, so allow rules hold.
	isolated := SubprocessPolicy{Isolated: true}.Build()
	if _, err := isolated.Extend(&Policy{NetworkAllowCIDR: []string{"10.0.0.0/8"}}); err != nil {
		t.Errorf("isolated base refused a CIDR: %v", err)
	}
}

func TestLoadPolicyDirReadsMCPPoliciesApart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writePolicyFile(t, filepath.Join(dir, "github.toml"), `seccomp_default = true`)
	writePolicyFile(t, filepath.Join(dir, MCPSubdir, "github.toml"), `
no_new_privs = true
seccomp_deny = ["getppid"]
`)
	res, err := LoadPolicyDir(dir, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tool, server := res.Policies["github"], res.MCPPolicies["github"]
	if tool == nil || server == nil {
		t.Fatalf("policies = %v, mcp = %v", res.Policies, res.MCPPolicies)
	}
	if !slices.Equal(server.Seccomp.Deny, []string{"getppid"}) || slices.Equal(tool.Seccomp.Deny, []string{"getppid"}) {
		t.Errorf("the tool and the server read each other's file: tool %v, server %v", tool.Seccomp.Deny, server.Seccomp.Deny)
	}
}

func TestLoadPolicyDirsLaterDirWinsForMCP(t *testing.T) {
	t.Parallel()
	a, b := t.TempDir(), t.TempDir()
	writePolicyFile(t, filepath.Join(a, MCPSubdir, "srv.toml"), `seccomp_deny = ["getppid"]`)
	writePolicyFile(t, filepath.Join(b, MCPSubdir, "srv.toml"), `seccomp_deny = ["getpid"]`)
	res, err := LoadPolicyDirs([]string{a, b}, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.MCPPolicies["srv"]; got == nil || !slices.Equal(got.Seccomp.Deny, []string{"getpid"}) {
		t.Errorf("mcp policy = %+v, want the later directory's", got)
	}
}

func TestLoadPolicyDirRejectsGroupWritableMCPFile(t *testing.T) {
	if runtimeGOOS() == "windows" {
		t.Skip("mode-bit checks don't apply on Windows")
	}
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, MCPSubdir, "srv.toml")
	writePolicyFile(t, path, `paths = ["/:rwx"]`)
	if err := os.Chmod(path, 0o664); err != nil {
		t.Skipf("chmod failed (maybe tmpfs): %v", err)
	}
	res, err := LoadPolicyDir(dir, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.MCPPolicies["srv"]; ok {
		t.Error("SECURITY: a group-writable MCP policy file was accepted")
	}
	if !slices.Contains(res.Rejected, MCPSubdir+"/srv") {
		t.Errorf("Rejected = %v, want mcp/srv", res.Rejected)
	}
}

func TestLoadPolicyDirMCPNameMustMatchFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writePolicyFile(t, filepath.Join(dir, MCPSubdir, "srv.toml"), `name = "other"`)
	res, err := LoadPolicyDir(dir, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.MCPPolicies) != 0 || len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Error(), "doesn't match filename") {
		t.Errorf("mcp = %v, errors = %v", res.MCPPolicies, res.Errors)
	}
}
