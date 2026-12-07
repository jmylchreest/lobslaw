package sandbox

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestReportMissingAndDegraded(t *testing.T) {
	t.Parallel()
	landlockPolicy := &Policy{Mounts: []PolicyMount{{Path: "/srv", Read: true}}}
	full := EnforcementReport{Sandboxed: true, NoNewPrivs: true, LandlockABI: 5, LandlockRules: 1, LandlockScoped: true, SeccompRules: 30}
	noLandlock := full
	noLandlock.LandlockABI = 0
	noLandlock.LandlockScoped = false
	cases := []struct {
		name   string
		report EnforcementReport
		policy *Policy
		want   []string
	}{
		{"nil policy asks for nothing", EnforcementReport{}, nil, nil},
		{"everything applied", full, landlockPolicy, nil},
		{"kernel without landlock", noLandlock, landlockPolicy, []string{MechLandlock, MechLandlockScopes}},
		{"helper never reported", EnforcementReport{Sandboxed: true}, landlockPolicy,
			[]string{MechNoNewPrivs, MechLandlock, MechLandlockScopes, MechSeccomp}},
		{"netfilter requested, not installed",
			EnforcementReport{Sandboxed: true, NetNS: true, NoNewPrivs: true, LandlockScoped: true, SeccompRules: 30},
			&Policy{NoNewPrivs: true, Namespaces: NamespaceSet{Network: true}, NetworkFilter: true},
			[]string{MechNetFilter}},
		{"NoNewPrivs asks for the Landlock scopes, which ABI 5 lacks",
			EnforcementReport{Sandboxed: true, NoNewPrivs: true, LandlockABI: 5, LandlockRules: 1, SeccompRules: 30},
			&Policy{NoNewPrivs: true, Mounts: []PolicyMount{{Path: "/srv", Read: true}}},
			[]string{MechLandlockScopes}},
		{"scopes applied", EnforcementReport{Sandboxed: true, NoNewPrivs: true, LandlockABI: 6, LandlockRules: 1, LandlockScoped: true, SeccompRules: 30},
			&Policy{NoNewPrivs: true, Mounts: []PolicyMount{{Path: "/srv", Read: true}}}, nil},
		{"cgroup quotas are requested-not-applied",
			EnforcementReport{Sandboxed: true, CgroupLimits: CgroupRequestedNotApplied},
			&Policy{Namespaces: NamespaceSet{PID: true}, MemoryLimitMB: 64},
			[]string{MechCgroups}},
		{"namespaces-only policy is not degraded by an empty helper report",
			EnforcementReport{Sandboxed: true, NetNS: true},
			&Policy{Namespaces: NamespaceSet{User: true, Network: true}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := tc.report.MissingFrom(tc.policy)
			if !slices.Equal(got, tc.want) {
				t.Errorf("MissingFrom = %v, want %v", got, tc.want)
			}
			if tc.report.Degraded(tc.policy) != (len(tc.want) > 0) {
				t.Errorf("Degraded disagrees with MissingFrom %v", got)
			}
		})
	}
}

func TestReportRoundTrip(t *testing.T) {
	t.Parallel()
	want := EnforcementReport{
		Sandboxed: true, LandlockABI: 5, LandlockRules: 12, NetNS: true, NetFilter: true,
		SeccompRules: 31, NoNewPrivs: true, CapsDropped: true, CgroupLimits: CgroupRequestedNotApplied, Error: "install seccomp: x",
	}
	var buf bytes.Buffer
	if err := writeReport(&buf, want); err != nil {
		t.Fatal(err)
	}
	got, err := readReport(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != want.String() || got.Error != want.Error {
		t.Errorf("round trip changed the report:\n got %+v\nwant %+v", got, want)
	}
}

// The bytes come from a process the parent is confining.
func TestReadReportRejectsWhatAChildShouldNotSend(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"empty":            "",
		"malformed":        `{"sandboxed":`,
		"two values":       `{"sandboxed":true}{"sandboxed":true}`,
		"duplicate member": `{"landlock_abi":0,"landlock_abi":5}`,
		"unknown member":   `{"sandboxed":true,"surprise":1}`,
		// Missing is the parent's verdict; a child must not get to clear it.
		"parent-only field": `{"sandboxed":true,"Missing":[]}`,
		"invalid utf-8":     "{\"error\":\"\xff\"}",
		"oversized":         `{"error":"` + strings.Repeat("a", maxReportBytes) + `"}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if r, err := readReport(strings.NewReader(raw)); err == nil {
				t.Errorf("accepted %q as %+v", name, r)
			}
		})
	}
}

// The trace form goes onto spans, so it may name mechanisms and counts
// and nothing a tool or its policy could put a secret in.
func TestReportStringCarriesNoPathsOrErrorText(t *testing.T) {
	t.Parallel()
	r := EnforcementReport{Sandboxed: true, NoNewPrivs: true, LandlockABI: 4, LandlockRules: 2, CapsDropped: true,
		SeccompRules: 30, Error: "install landlock: populating ruleset for \"/home/alice/.ssh\"",
		Missing: []string{MechNetFilter}}
	got := r.String()
	if want := "no_new_privs landlock:v4/2 caps_dropped seccomp:30 install-error missing:netfilter"; got != want {
		t.Errorf("String = %q, want %q", got, want)
	}
	r.LandlockScoped = true
	if got, want := r.String(), "no_new_privs landlock:v4/2+signal,abstract_unix caps_dropped seccomp:30 install-error missing:netfilter"; got != want {
		t.Errorf("scoped String = %q, want %q", got, want)
	}
	if got, want := (EnforcementReport{Sandboxed: true, LandlockScoped: true}).String(), "landlock+signal,abstract_unix"; got != want {
		t.Errorf("scopes without paths String = %q, want %q", got, want)
	}
	if (EnforcementReport{}).String() != "none" {
		t.Error("an unsandboxed report must say none")
	}
}

func BenchmarkReadReport(b *testing.B) {
	var buf bytes.Buffer
	if err := writeReport(&buf, EnforcementReport{Sandboxed: true, LandlockABI: 5, LandlockRules: 12, SeccompRules: 31, NoNewPrivs: true}); err != nil {
		b.Fatal(err)
	}
	raw := buf.Bytes()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := readReport(bytes.NewReader(raw)); err != nil {
			b.Fatal(err)
		}
	}
}
