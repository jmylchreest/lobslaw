package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
)

// Confinement is the parent's handle on one sandboxed command. The
// helper reports what it installed over a pipe; Report reads it.
//
// A nil *Confinement is valid and reports an unsandboxed command, so
// callers need no branch for "no policy".
type Confinement struct {
	policy *Policy
	// parent is the answer when no helper runs: nil policy, or
	// namespaces only.
	parent EnforcementReport
	r, w   *os.File
	slot   int
}

// attachReportPipe adds a fresh pipe's write end to cmd.ExtraFiles and
// names its fd to the helper.
func (c *Confinement) attachReportPipe(cmd *exec.Cmd) error {
	r, w, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("report pipe: %w", err)
	}
	c.r, c.w = r, w
	c.slot = len(cmd.ExtraFiles)
	cmd.ExtraFiles = append(cmd.ExtraFiles, w)
	// ExtraFiles[i] is fd 3+i in the child.
	cmd.Env = append(cmd.Env, ReportFDEnvVar+"="+strconv.Itoa(3+c.slot))
	return nil
}

// Retry gives a cloned command its own pipe at the same fd, so the env
// entry still holds. execretry calls it before each repeat attempt.
func (c *Confinement) Retry(cmd *exec.Cmd) error {
	if c == nil || c.r == nil {
		return nil
	}
	c.closePipe()
	r, w, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("report pipe: %w", err)
	}
	c.r, c.w = r, w
	// Cloned: the retried command shares the slice with the attempt before it.
	cmd.ExtraFiles = slices.Clone(cmd.ExtraFiles)
	cmd.ExtraFiles[c.slot] = w
	return nil
}

func (c *Confinement) closePipe() {
	_ = c.w.Close()
	_ = c.r.Close()
	c.r, c.w = nil, nil
}

// Report closes the parent's write end and reads the helper's report
// to EOF. Call it once, after Run or Wait, on every path: it also
// releases the pipe.
func (c *Confinement) Report() EnforcementReport {
	if c == nil {
		return EnforcementReport{}
	}
	if c.r == nil {
		return c.parent
	}
	// The child holds its own copy; ours must go or EOF never comes.
	_ = c.w.Close()
	rep, err := readReport(c.r)
	_ = c.r.Close()
	c.r, c.w = nil, nil
	if err != nil {
		// Nothing is confirmed, so every requested layer counts as missing.
		rep = EnforcementReport{Error: err.Error()}
	}
	rep.Sandboxed = true
	rep.Missing = rep.MissingFrom(c.policy)
	return rep
}
