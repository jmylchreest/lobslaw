// Package cpuprofile captures fixed-length CPU profiles on a jittered
// schedule, so captures from every node can be merged into default.pgo.
package cpuprofile

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/jmylchreest/lobslaw/internal/atomicfile"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// minSamples is one CPU-second at the profiler's 100 Hz; a quieter window adds nothing to a merge.
const minSamples = 100

// Field numbers of Profile.sample and Sample.value in pprof's profile.proto.
const (
	sampleField protowire.Number = 2
	valueField  protowire.Number = 2
)

const fileSuffix = ".pprof"

// Capturer writes cpu-<node>-<unix>.pprof files into one directory and keeps the newest.
type Capturer struct {
	cfg    config.ProfileCaptureConfig
	prefix string
	log    *slog.Logger
	start  func(io.Writer) error
	stop   func()
}

// New resolves cfg's defaults and refuses a node ID that cannot be part of a file name.
func New(cfg config.ProfileCaptureConfig, nodeID string, log *slog.Logger) (*Capturer, error) {
	prefix := "cpu-" + nodeID + "-"
	if filepath.Base(prefix) != prefix {
		return nil, fmt.Errorf("node id %q cannot be part of a file name", nodeID)
	}
	return &Capturer{
		cfg:    cfg.WithDefaults(),
		prefix: prefix,
		log:    log,
		start:  pprof.StartCPUProfile,
		stop:   pprof.StopCPUProfile,
	}, nil
}

// Run captures until ctx ends, waiting a full gap first so startup is never profiled.
func (c *Capturer) Run(ctx context.Context) {
	if err := os.MkdirAll(c.cfg.Dir, 0o700); err != nil {
		c.log.Warn("profile capture: not started", "err", err)
		return
	}
	c.log.Info("profile capture: on", "dir", c.cfg.Dir, "every", c.cfg.Every, "duration", c.cfg.Duration, "keep", c.cfg.Keep)
	for wait(ctx, c.gap()) {
		if err := c.round(ctx); err != nil {
			c.log.Warn("profile capture: round failed", "err", err)
		}
	}
}

// gap adds up to half of every at random, so captures drift across cron jobs instead of locking onto them.
func (c *Capturer) gap() time.Duration {
	return c.cfg.Every + rand.N(c.cfg.Every/2)
}

// round takes one capture and keeps it unless the profiler was busy, the window was cut short, or it was idle.
func (c *Capturer) round(ctx context.Context) error {
	at := time.Now()
	data := c.capture(ctx)
	if data == nil {
		return nil
	}
	n, err := samples(data)
	if err != nil {
		return fmt.Errorf("count samples: %w", err)
	}
	if n < minSamples {
		c.log.Debug("profile capture: idle window discarded", "samples", n)
		return nil
	}
	path := filepath.Join(c.cfg.Dir, c.prefix+strconv.FormatInt(at.Unix(), 10)+fileSuffix)
	if err := atomicfile.WritePrivate(path, data); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	c.log.Debug("profile capture: written", "path", path, "samples", n)
	return c.rotate()
}

// capture profiles for exactly the configured duration; a busy profiler or an ended ctx yields nil.
func (c *Capturer) capture(ctx context.Context) []byte {
	var buf bytes.Buffer
	if err := c.start(&buf); err != nil {
		c.log.Debug("profile capture: CPU profiler in use, skipping this round", "err", err)
		return nil
	}
	done := wait(ctx, c.cfg.Duration)
	c.stop()
	if !done {
		return nil
	}
	return buf.Bytes()
}

// rotate removes this node's oldest captures beyond keep.
func (c *Capturer) rotate() error {
	entries, err := os.ReadDir(c.cfg.Dir)
	if err != nil {
		return err
	}
	type capture struct {
		name string
		at   uint64
	}
	var ours []capture
	for _, e := range entries {
		if at, ok := c.capturedAt(e.Name()); ok && e.Type().IsRegular() {
			ours = append(ours, capture{e.Name(), at})
		}
	}
	if len(ours) <= c.cfg.Keep {
		return nil
	}
	slices.SortFunc(ours, func(a, b capture) int { return cmp.Compare(a.at, b.at) })
	var errs []error
	for _, old := range ours[:len(ours)-c.cfg.Keep] {
		errs = append(errs, os.Remove(filepath.Join(c.cfg.Dir, old.name)))
	}
	return errors.Join(errs...)
}

// capturedAt parses a file name this node wrote; ParseUint refuses the sign another node's ID could leave.
func (c *Capturer) capturedAt(name string) (uint64, bool) {
	rest, ok := strings.CutPrefix(name, c.prefix)
	if !ok {
		return 0, false
	}
	unix, ok := strings.CutSuffix(rest, fileSuffix)
	if !ok {
		return 0, false
	}
	at, err := strconv.ParseUint(unix, 10, 64)
	return at, err == nil
}

// wait sleeps for d and reports false if ctx ended first.
func wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// samples sums Sample.value[0], which runtime/pprof's CPU profile uses for the sample count.
func samples(profile []byte) (uint64, error) {
	zr, err := gzip.NewReader(bytes.NewReader(profile))
	if err != nil {
		return 0, err
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		return 0, err
	}
	var total uint64
	for len(raw) > 0 {
		num, typ, val, rest, err := field(raw)
		if err != nil {
			return 0, err
		}
		raw = rest
		if num == sampleField && typ == protowire.BytesType {
			sample, _ := protowire.ConsumeBytes(val)
			n, err := firstValue(sample)
			if err != nil {
				return 0, err
			}
			total += n
		}
	}
	return total, nil
}

// firstValue reads value[0], which runtime/pprof writes unpacked and other encoders may pack.
func firstValue(sample []byte) (uint64, error) {
	for len(sample) > 0 {
		num, typ, val, rest, err := field(sample)
		if err != nil {
			return 0, err
		}
		sample = rest
		if num != valueField {
			continue
		}
		if typ == protowire.BytesType {
			val, _ = protowire.ConsumeBytes(val)
		}
		v, n := protowire.ConsumeVarint(val)
		if n < 0 {
			return 0, protowire.ParseError(n)
		}
		return v, nil
	}
	return 0, nil
}

// field splits the first field off a protobuf message: number, wire type, encoded value and the rest.
func field(msg []byte) (protowire.Number, protowire.Type, []byte, []byte, error) {
	num, typ, n := protowire.ConsumeTag(msg)
	if n < 0 {
		return 0, 0, nil, nil, protowire.ParseError(n)
	}
	m := protowire.ConsumeFieldValue(num, typ, msg[n:])
	if m < 0 {
		return 0, 0, nil, nil, protowire.ParseError(m)
	}
	return num, typ, msg[n : n+m], msg[n+m:], nil
}
