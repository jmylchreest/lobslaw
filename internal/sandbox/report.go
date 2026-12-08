package sandbox

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ReportFDEnvVar names the descriptor the helper writes its
// EnforcementReport to. Stripped before execve, like PolicyEnvVar.
const ReportFDEnvVar = "LOBSLAW_SANDBOX_REPORT_FD"

// CgroupRequestedNotApplied marks quotas that were asked for while
// cgroup enforcement is still deferred (DEFERRED.md).
const CgroupRequestedNotApplied = "requested-not-applied"

// maxReportBytes bounds what the parent reads from a child; a real
// report is a few hundred bytes.
const maxReportBytes = 4 << 10

// Mechanism names, shared by reports, degraded WARNs and the boot check.
const (
	MechLandlock       = "landlock"
	MechLandlockScopes = "landlock_scopes"
	MechSeccomp        = "seccomp"
	MechNoNewPrivs     = "no_new_privs"
	MechNetNS          = "netns"
	MechNetFilter      = "netfilter"
	MechUserNS         = "user_namespaces"
	MechPrivateRoot    = "private_root"
	MechCgroups        = "cgroups"
)

// LandlockScopesABI is the first Landlock ABI with the signal and
// abstract-socket scopes, which is Linux 6.12.
const LandlockScopesABI = 6

// reportedMechanisms are the ones a report can confirm; user
// namespaces are clone flags, so a failed one fails Start instead.
var reportedMechanisms = []string{MechNoNewPrivs, MechPrivateRoot, MechLandlock, MechLandlockScopes, MechNetNS, MechNetFilter, MechSeccomp, MechCgroups}

// EnforcementReport records which confinement layers actually applied
// to one subprocess, as opposed to which were requested.
type EnforcementReport struct {
	Sandboxed      bool   `json:"sandboxed"`
	PrivateRoot    bool   `json:"private_root,omitempty"`
	LandlockABI    int    `json:"landlock_abi"`
	LandlockRules  int    `json:"landlock_rules"`
	LandlockScoped bool   `json:"landlock_scoped,omitempty"` // signal and abstract-socket scopes; ABI 6 brings both
	NetNS          bool   `json:"netns"`
	NetFilter      bool   `json:"netfilter"`
	Relay          bool   `json:"relay,omitempty"`
	SeccompRules   int    `json:"seccomp_rules"`
	NoNewPrivs     bool   `json:"no_new_privs"`
	CapsDropped    bool   `json:"caps_dropped"`
	CgroupLimits   string `json:"cgroup_limits,omitempty"`
	Refused        string `json:"refused,omitempty"`
	Error          string `json:"error,omitempty"`

	// Missing is filled by the parent against the policy it applied;
	// never read from the child, so a child cannot clear it.
	Missing []string `json:"-"`
}

// Requests reports whether p asks for mech, judged on the normalised
// form Apply enforces.
func (p *Policy) Requests(mech string) bool {
	if p == nil {
		return false
	}
	n := *p
	n.Normalise()
	switch mech {
	case MechLandlock:
		return len(n.Mounts) > 0 || len(n.AllowedPaths) > 0
	case MechSeccomp:
		return n.Seccomp.HasRules()
	case MechNoNewPrivs:
		return n.NoNewPrivs
	case MechLandlockScopes:
		return n.NoNewPrivs
	case MechNetNS:
		return n.Namespaces.Network
	case MechNetFilter:
		return n.NetworkFilter
	case MechUserNS:
		return n.Namespaces.User
	case MechPrivateRoot:
		return len(rootGrants(&n)) > 0
	case MechCgroups:
		return n.CPUQuota > 0 || n.MemoryLimitMB > 0
	}
	return false
}

func (r EnforcementReport) applied(mech string) bool {
	switch mech {
	case MechLandlock:
		return r.LandlockABI > 0
	case MechSeccomp:
		return r.SeccompRules > 0
	case MechNoNewPrivs:
		return r.NoNewPrivs
	case MechPrivateRoot:
		return r.PrivateRoot
	case MechLandlockScopes:
		return r.LandlockScoped
	case MechNetNS:
		return r.NetNS
	case MechNetFilter:
		return r.NetFilter
	case MechCgroups:
		return r.CgroupLimits != "" && r.CgroupLimits != CgroupRequestedNotApplied
	}
	return false
}

// MissingFrom names each mechanism requested asks for that r does not
// show as applied, in a stable order.
func (r EnforcementReport) MissingFrom(requested *Policy) []string {
	var out []string
	for _, m := range reportedMechanisms {
		if requested.Requests(m) && !r.applied(m) {
			out = append(out, m)
		}
	}
	return out
}

// Degraded reports whether less applied than requested asked for.
func (r EnforcementReport) Degraded(requested *Policy) bool {
	return len(r.MissingFrom(requested)) > 0
}

// String is the trace form: mechanism names and counts only, never
// paths or error text, so a span stays free of tool content.
func (r EnforcementReport) String() string {
	if !r.Sandboxed {
		return "none"
	}
	var b strings.Builder
	add := func(s string) {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(s)
	}
	if r.NoNewPrivs {
		add(MechNoNewPrivs)
	}
	if r.PrivateRoot {
		add(MechPrivateRoot)
	}
	if r.LandlockABI > 0 || r.LandlockScoped {
		add(MechLandlock)
		if r.LandlockABI > 0 {
			b.WriteString(":v" + strconv.Itoa(r.LandlockABI) + "/" + strconv.Itoa(r.LandlockRules))
		}
		if r.LandlockScoped {
			b.WriteString("+signal,abstract_unix")
		}
	}
	if r.NetNS {
		add(MechNetNS)
	}
	if r.NetFilter {
		add(MechNetFilter)
	}
	if r.Relay {
		add("relay")
	}
	if r.CapsDropped {
		add("caps_dropped")
	}
	if r.SeccompRules > 0 {
		add(MechSeccomp + ":" + strconv.Itoa(r.SeccompRules))
	}
	if r.CgroupLimits != "" {
		add(MechCgroups + ":" + r.CgroupLimits)
	}
	if r.Error != "" {
		add("install-error")
	}
	if len(r.Missing) > 0 {
		add("missing:" + strings.Join(r.Missing, ","))
	}
	if b.Len() == 0 {
		return "namespaces-only"
	}
	return b.String()
}

// writeReport is the helper side: one JSON value, then the caller closes.
func writeReport(w io.Writer, r EnforcementReport) error {
	return json.MarshalWrite(w, r)
}

var errNoReport = errors.New("sandbox helper wrote no report")

// readReport decodes one report from a child. Strict on purpose: the
// bytes come from a process the parent is confining.
func readReport(rd io.Reader) (EnforcementReport, error) {
	var r EnforcementReport
	lr := &io.LimitedReader{R: rd, N: maxReportBytes + 1}
	err := json.UnmarshalRead(lr, &r, json.RejectUnknownMembers(true))
	switch {
	case lr.N <= 0:
		return EnforcementReport{}, fmt.Errorf("report exceeds %d bytes", maxReportBytes)
	case lr.N == maxReportBytes+1:
		return EnforcementReport{}, errNoReport
	case err != nil:
		return EnforcementReport{}, fmt.Errorf("decode report: %w", err)
	}
	return r, nil
}
