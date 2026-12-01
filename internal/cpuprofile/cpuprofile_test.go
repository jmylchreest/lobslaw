package cpuprofile

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/jmylchreest/lobslaw/pkg/config"
)

func newCapturer(t *testing.T, dir string) *Capturer {
	t.Helper()
	c, err := New(config.ProfileCaptureConfig{Dir: dir}, "alpha", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// profileWith encodes a gzip'd profile with one sample per count, values packed or not.
func profileWith(t *testing.T, packed bool, counts ...uint64) []byte {
	t.Helper()
	p := protowire.AppendTag(nil, 6, protowire.BytesType) // a string_table entry to skip
	p = protowire.AppendString(p, "main.work")
	for _, n := range counts {
		s := protowire.AppendTag(nil, 1, protowire.VarintType) // a location_id to skip
		s = protowire.AppendVarint(s, 1)
		if packed {
			vals := protowire.AppendVarint(protowire.AppendVarint(nil, n), n*1e7)
			s = protowire.AppendTag(s, valueField, protowire.BytesType)
			s = protowire.AppendBytes(s, vals)
		} else {
			for _, v := range []uint64{n, n * 1e7} {
				s = protowire.AppendTag(s, valueField, protowire.VarintType)
				s = protowire.AppendVarint(s, v)
			}
		}
		p = protowire.AppendTag(p, sampleField, protowire.BytesType)
		p = protowire.AppendBytes(p, s)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(p); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeProfiler stands in for runtime/pprof, whose writer goroutine never idles inside a synctest bubble.
func fakeProfiler(t *testing.T, c *Capturer, samples uint64, started, stopped func()) {
	t.Helper()
	profile := profileWith(t, false, samples)
	var w io.Writer
	c.start = func(out io.Writer) error {
		w = out
		started()
		return nil
	}
	c.stop = func() {
		stopped()
		_, _ = w.Write(profile)
	}
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestNewRefusesANodeIDThatLeavesTheDirectory(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	if _, err := New(config.ProfileCaptureConfig{}, "../alpha", log); err == nil {
		t.Error("a node id containing a path separator was accepted")
	}
	if _, err := New(config.ProfileCaptureConfig{}, "alpha", log); err != nil {
		t.Errorf("plain node id refused: %v", err)
	}
}

func TestCaptureLastsExactlyDuration(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := newCapturer(t, t.TempDir())
		var began, ended time.Time
		fakeProfiler(t, c, minSamples, func() { began = time.Now() }, func() { ended = time.Now() })
		if c.capture(t.Context()) == nil {
			t.Fatal("a full window returned no profile")
		}
		if got := ended.Sub(began); got != c.cfg.Duration {
			t.Errorf("capture ran %s, want exactly %s", got, c.cfg.Duration)
		}
	})
}

func TestGapStaysWithinHalfAgainOfEvery(t *testing.T) {
	t.Parallel()
	c := newCapturer(t, t.TempDir())
	lo, hi := c.cfg.Every, c.cfg.Every+c.cfg.Every/2
	var gaps []time.Duration
	for range 1000 {
		gaps = append(gaps, c.gap())
	}
	if minGap, maxGap := slices.Min(gaps), slices.Max(gaps); minGap < lo || maxGap >= hi {
		t.Errorf("gaps span [%s, %s], want within [%s, %s)", minGap, maxGap, lo, hi)
	} else if minGap == maxGap {
		t.Errorf("every gap was %s; there is no jitter", minGap)
	}
}

func TestRunWritesAPrivateCaptureAfterAFullGap(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "profiles")
		c := newCapturer(t, dir)
		fakeProfiler(t, c, minSamples, func() {}, func() {})
		ctx, cancel := context.WithCancel(t.Context())
		boot := time.Now()
		done := make(chan struct{})
		go func() {
			c.Run(ctx)
			close(done)
		}()

		// Ends before a second capture could start, which is at least two gaps away.
		time.Sleep(c.cfg.Every + c.cfg.Every/2 + c.cfg.Duration)
		synctest.Wait()
		cancel()
		<-done

		names := listDir(t, dir)
		if len(names) != 1 {
			t.Fatalf("dir holds %v, want one capture", names)
		}
		at, ok := c.capturedAt(names[0])
		if since := time.Unix(int64(at), 0).Sub(boot); !ok || since < c.cfg.Every {
			t.Errorf("capture %s began %s after boot, want at least %s", names[0], since, c.cfg.Every)
		}
		for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, names[0]): 0o600} {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != want {
				t.Errorf("%s mode = %v, want %v", path, got, want)
			}
		}
	})
}

func TestIdleWindowIsDiscarded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		samples uint64
		kept    bool
	}{{minSamples - 1, false}, {minSamples, true}} {
		t.Run(strconv.FormatUint(tc.samples, 10), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				c := newCapturer(t, dir)
				fakeProfiler(t, c, tc.samples, func() {}, func() {})
				if err := c.round(t.Context()); err != nil {
					t.Fatal(err)
				}
				if kept := len(listDir(t, dir)) == 1; kept != tc.kept {
					t.Errorf("%d samples: kept = %v, want %v", tc.samples, kept, tc.kept)
				}
			})
		})
	}
}

func TestShutdownMidCaptureStopsTheProfilerAndWritesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		c := newCapturer(t, dir)
		started := make(chan struct{})
		stopped := false
		fakeProfiler(t, c, 10*minSamples, func() { close(started) }, func() { stopped = true })
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			c.Run(ctx)
			close(done)
		}()

		<-started
		time.Sleep(c.cfg.Duration / 2)
		cancel()
		<-done

		if !stopped {
			t.Error("the profiler was left running after shutdown")
		}
		if names := listDir(t, dir); len(names) != 0 {
			t.Errorf("a cut-short capture was written: %v", names)
		}
	})
}

func TestRotateKeepsThisNodesNewest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := newCapturer(t, dir)
	c.cfg.Keep = 3

	// Numeric, not lexical, order: 999999999 is older than 1000000000.
	for _, at := range []string{"5", "999999999", "1000000000", "1000000001", "1000000002"} {
		if err := os.WriteFile(filepath.Join(dir, "cpu-alpha-"+at+".pprof"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	others := []string{
		"cpu-alpha--1.pprof",     // node "alpha-"
		"cpu-alpha-beta-1.pprof", // node "alpha-beta"
		"cpu-alpha-2.pprof.tmp",
		".state-123",
	}
	for _, name := range others {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	others = append(others, "cpu-alpha-3.pprof")
	if err := os.Mkdir(filepath.Join(dir, "cpu-alpha-3.pprof"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := c.rotate(); err != nil {
		t.Fatal(err)
	}
	want := append([]string{"cpu-alpha-1000000000.pprof", "cpu-alpha-1000000001.pprof", "cpu-alpha-1000000002.pprof"}, others...)
	slices.Sort(want)
	if got := listDir(t, dir); !slices.Equal(got, want) {
		t.Errorf("after rotate:\n got %v\nwant %v", got, want)
	}
}

func TestSamplesReadsBothValueEncodings(t *testing.T) {
	t.Parallel()
	for _, packed := range []bool{false, true} {
		got, err := samples(profileWith(t, packed, 3, 4, 93))
		if err != nil || got != 100 {
			t.Errorf("packed=%v: samples = %d, %v; want 100", packed, got, err)
		}
	}
	if _, err := samples([]byte("not gzip")); err == nil {
		t.Error("garbage parsed as a profile")
	}
}

// Not parallel: the CPU profiler is process-wide.
func TestSamplesReadsARealCPUProfile(t *testing.T) {
	var buf bytes.Buffer
	if err := pprof.StartCPUProfile(&buf); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	for time.Since(began) < 300*time.Millisecond {
	}
	pprof.StopCPUProfile()
	elapsed := time.Since(began)

	got, err := samples(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	// Each sample is 10ms of one CPU, so value[1]'s nanoseconds would blow through this.
	ceiling := uint64(elapsed.Seconds()*100*float64(runtime.GOMAXPROCS(0))) + 10
	if got == 0 || got > ceiling {
		t.Errorf("samples = %d, want 1..%d for %s of spinning", got, ceiling, elapsed)
	}
}

// Not parallel: the CPU profiler is process-wide.
func TestBusyProfilerSkipsTheRoundAndKeepsRunning(t *testing.T) {
	var theirs bytes.Buffer
	if err := pprof.StartCPUProfile(&theirs); err != nil {
		t.Fatal(err)
	}
	c := newCapturer(t, t.TempDir())
	c.cfg.Duration = time.Millisecond
	got := c.capture(t.Context())
	stillTheirs := pprof.StartCPUProfile(io.Discard) != nil
	pprof.StopCPUProfile()

	if got != nil {
		t.Error("a capture was taken while another CPU profile was running")
	}
	if !stillTheirs {
		t.Error("the skipped round stopped the in-flight profile")
	}
}
