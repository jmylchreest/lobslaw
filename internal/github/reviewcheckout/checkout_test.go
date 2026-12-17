package reviewcheckout

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	headSHA = "0123456789abcdef0123456789abcdef01234567"
	treeSHA = "159c45323df09a9c076581f5d66a81382fd5467f"
)

type sourceFunc func(context.Context, string, string, string) (io.ReadCloser, string, error)

func (f sourceFunc) OpenCommitArchive(ctx context.Context, owner, repo, sha string) (io.ReadCloser, string, error) {
	return f(ctx, owner, repo, sha)
}

type tarEntry struct {
	name, data, link string
	kind             byte
	mode             int64
}

func archive(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	writeHeader(t, w, &tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": headSHA}})
	writeHeader(t, w, &tar.Header{Name: "repo-head/", Typeflag: tar.TypeDir, Mode: 0o777})
	for _, entry := range entries {
		if entry.kind == 0 {
			entry.kind = tar.TypeReg
		}
		writeHeader(t, w, &tar.Header{Name: entry.name, Typeflag: entry.kind, Mode: entry.mode, Size: int64(len(entry.data)), Linkname: entry.link})
		if _, err := io.WriteString(w, entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func writeHeader(t *testing.T, w *tar.Writer, header *tar.Header) {
	t.Helper()
	if err := w.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	if _, err := z.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func fixtureTree(t *testing.T) []byte {
	t.Helper()
	return archive(t,
		tarEntry{name: "repo-head/pkg/main.go", data: "head\n", mode: 0o777},
		tarEntry{name: "repo-head/pkg/", kind: tar.TypeDir}, // Completes an implicit directory.
		tarEntry{name: "repo-head/pkg.go", data: "sibling"},
		tarEntry{name: "repo-head/.AIDE/config/aide.json", data: "untrusted"},
		tarEntry{name: "repo-head/pkg/.git", data: "gitdir: elsewhere"},
		tarEntry{name: "repo-head/.aideignore", data: "*"},
	)
}

func archiveSource(data []byte, tree string) Source {
	return sourceFunc(func(context.Context, string, string, string) (io.ReadCloser, string, error) {
		return io.NopCloser(bytes.NewReader(data)), tree, nil
	})
}

func TestCreateAndCleanup(t *testing.T) {
	dest := privateDestination(t)
	data := gzipBytes(t, append(fixtureTree(t), make([]byte, 512)...))
	closed := false
	source := sourceFunc(func(_ context.Context, owner, repo, sha string) (io.ReadCloser, string, error) {
		if owner != "alice" || repo != "repo" || sha != headSHA {
			t.Fatalf("received %s/%s at %s", owner, repo, sha)
		}
		return &testBody{
			read: func(p []byte) (int, error) {
				assertUnpublished(t, dest)
				n := copy(p, data)
				data = data[n:]
				if n == 0 {
					return 0, io.EOF
				}
				return n, nil
			},
			close: func() { closed = true },
		}, treeSHA, nil
	})
	tree, cleanup, err := Create(t.Context(), source, "alice/repo", strings.ToUpper(headSHA), dest)
	if err != nil {
		t.Fatal(err)
	}
	if !closed {
		t.Fatal("archive body was not closed")
	}
	checkFile(t, filepath.Join(tree, "pkg", "main.go"), "head\n")
	checkFile(t, filepath.Join(tree, "pkg.go"), "sibling")
	for _, path := range []string{tree, filepath.Join(tree, "pkg"), filepath.Dir(tree)} {
		checkMode(t, path, 0o700)
	}
	for _, path := range []string{".AIDE", ".aideignore", "pkg/.git", "../.staging"} {
		if _, err := os.Lstat(filepath.Join(tree, path)); !os.IsNotExist(err) {
			t.Fatalf("unexpected path %q: %v", path, err)
		}
	}
	for range 2 {
		if err := cleanup(); err != nil {
			t.Fatal(err)
		}
	}
	assertEmpty(t, dest)
}

type testBody struct {
	read  func([]byte) (int, error)
	close func()
}

func (b *testBody) Read(p []byte) (int, error) { return b.read(p) }
func (b *testBody) Close() error {
	b.close()
	return nil
}

func assertUnpublished(t *testing.T, dest string) {
	t.Helper()
	entries, err := os.ReadDir(dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("workspaces during download: %v", entries)
	}
	if _, err := os.Lstat(filepath.Join(dest, entries[0].Name(), treeName)); !os.IsNotExist(err) {
		t.Fatalf("tree visible during download: %v", err)
	}
}

func checkFile(t *testing.T, path, want string) {
	t.Helper()
	if data, err := os.ReadFile(path); err != nil || string(data) != want {
		t.Fatalf("read %s: %q, %v", path, data, err)
	}
	checkMode(t, path, 0o600)
}

func checkMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != mode {
		t.Fatalf("mode of %s: %v, want %v", path, info.Mode().Perm(), mode)
	}
}

func privateDestination(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "checkouts")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertEmpty(t *testing.T, dest string) {
	t.Helper()
	if entries, err := os.ReadDir(dest); err != nil || len(entries) != 0 {
		t.Fatalf("workspace remains: %v, %v", entries, err)
	}
}

func assertRefused(t *testing.T, data []byte, limits limits, want string) {
	t.Helper()
	dest := privateDestination(t)
	tree, cleanup, err := create(t.Context(), archiveSource(data, treeSHA), "alice/repo", headSHA, dest, limits)
	if err == nil || !strings.Contains(err.Error(), want) || tree != "" || cleanup != nil {
		t.Fatalf("tree=%q cleanup present=%t error=%v, want %q", tree, cleanup != nil, err, want)
	}
	assertEmpty(t, dest)
}

func TestRefuseArchiveEntries(t *testing.T) {
	for _, tc := range []struct {
		label, want string
		entries     []tarEntry
	}{
		{"absolute", "unsafe archive path", []tarEntry{{name: "/abs"}}},
		{"traversal", "unsafe archive path", []tarEntry{{name: "repo-head/sub/../../outside"}}},
		{"dot", "unsafe archive path", []tarEntry{{name: "repo-head/./file"}}},
		{"windows-drive", "unsafe archive path", []tarEntry{{name: "C:/escape"}}},
		{"backslash", "unsafe archive path", []tarEntry{{name: `repo-head/..\escape`}}},
		{"second-root", "outside the archive root", []tarEntry{{name: "other/file"}}},
		{"duplicate-root", "duplicate root", []tarEntry{{name: "repo-head/", kind: tar.TypeDir}}},
		{"symlink", "unsupported tar entry", []tarEntry{{name: "repo-head/link", kind: tar.TypeSymlink, link: "inside"}}},
		{"hardlink", "unsupported tar entry", []tarEntry{{name: "repo-head/link", kind: tar.TypeLink, link: "../outside"}}},
		{"character-device", "unsupported tar entry", []tarEntry{{name: "repo-head/dev", kind: tar.TypeChar}}},
		{"block-device", "unsupported tar entry", []tarEntry{{name: "repo-head/dev", kind: tar.TypeBlock}}},
		{"fifo", "unsupported tar entry", []tarEntry{{name: "repo-head/pipe", kind: tar.TypeFifo}}},
		{"duplicate", "duplicate archive path", []tarEntry{{name: "repo-head/file"}, {name: "repo-head/file"}}},
		{"duplicate-directory", "duplicate archive path", []tarEntry{{name: "repo-head/dir/", kind: tar.TypeDir}, {name: "repo-head/dir/", kind: tar.TypeDir}}},
		{"case", "case-colliding", []tarEntry{{name: "repo-head/pkg/foo"}, {name: "repo-head/PKG/bar"}}},
		{"unicode-case", "case-colliding", []tarEntry{{name: "repo-head/ſ"}, {name: "repo-head/S"}}},
		{"file-directory", "conflicting archive path", []tarEntry{{name: "repo-head/pkg"}, {name: "repo-head/pkg/file"}}},
		{"omitted-duplicate", "duplicate archive path", []tarEntry{{name: "repo-head/.aide/file"}, {name: "repo-head/.aide/file"}}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			data := gzipBytes(t, archive(t, tc.entries...))
			assertRefused(t, data, defaultLimits, tc.want)
		})
	}
}

func TestArchiveLimits(t *testing.T) {
	raw := fixtureTree(t)
	data := gzipBytes(t, raw)
	for _, tc := range []struct {
		want string
		set  func(*limits)
	}{
		{"compressed byte", func(l *limits) { l.compressed = int64(len(data) - 1) }},
		{"decoded archive byte", func(l *limits) { l.decoded = int64(len(raw) - 1) }},
		{"extracted byte", func(l *limits) { l.extracted = 37 }},
		{"file size", func(l *limits) { l.file = 15 }},
		{"entry count", func(l *limits) { l.entries = 2 }},
		{"path length", func(l *limits) { l.path = 25 }},
	} {
		t.Run(tc.want, func(t *testing.T) {
			l := defaultLimits
			tc.set(&l)
			assertRefused(t, data, l, tc.want)
		})
	}
}

func TestImplicitDirectoriesCountAgainstLimit(t *testing.T) {
	l := defaultLimits
	l.entries = 3
	data := gzipBytes(t, archive(t, tarEntry{name: "repo-head/a/b/c/file"}))
	assertRefused(t, data, l, "path count")
}

func TestPartialAndMismatchedArchives(t *testing.T) {
	raw := fixtureTree(t)
	data := gzipBytes(t, raw)
	for _, tc := range []struct {
		label, want string
		data        []byte
	}{
		{"partial-gzip-header", "open gzip", data[:4]},
		{"partial-file", "read archive file", gzipBytes(t, raw[:2049])},
		{"partial-gzip-footer", "unexpected EOF", data[:len(data)-1]},
		{"missing-tar-marker", "missing archive root or tar end marker", gzipBytes(t, raw[:len(raw)-512])},
		{"junk-after-tar", "unexpected data", gzipBytes(t, append(raw, 'x'))},
		{"changed-tree", "differs from the pinned Git tree", gzipBytes(t, archive(t, tarEntry{name: "repo-head/pkg.go", data: "changed"}))},
	} {
		t.Run(tc.label, func(t *testing.T) {
			assertRefused(t, tc.data, defaultLimits, tc.want)
		})
	}
}

func TestCancellationAndDeadline(t *testing.T) {
	for _, tc := range []struct {
		label string
		want  error
	}{
		{"cancelled", context.Canceled},
		{"deadline", context.DeadlineExceeded},
	} {
		t.Run(tc.label, func(t *testing.T) {
			dest := privateDestination(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			l := defaultLimits
			if tc.want == context.DeadlineExceeded {
				l.timeout = 100 * time.Millisecond
			}
			closed := false
			src := sourceFunc(func(ctx context.Context, _, _, _ string) (io.ReadCloser, string, error) {
				return &testBody{
					read: func([]byte) (int, error) {
						if tc.want == context.Canceled {
							cancel()
						}
						<-ctx.Done()
						return 0, ctx.Err()
					},
					close: func() { closed = true },
				}, treeSHA, nil
			})
			_, _, err := create(ctx, src, "alice/repo", headSHA, dest, l)
			if !errors.Is(err, tc.want) || !closed {
				t.Fatalf("error=%v closed=%t", err, closed)
			}
			assertEmpty(t, dest)
		})
	}
}

func TestRemoveLeftovers(t *testing.T) {
	dest := privateDestination(t)
	outside := t.TempDir()
	sentinel := filepath.Join(outside, "keep")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	abandoned := filepath.Join(dest, checkoutPrefix+strings.Repeat("A", 26))
	if err := os.MkdirAll(filepath.Join(abandoned, stagingName), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{
		filepath.Join(abandoned, stagingName, "outside"),
		filepath.Join(dest, checkoutPrefix+strings.Repeat("B", 26)),
		filepath.Join(dest, checkoutPrefix+"unrelated"),
	} {
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := RemoveLeftovers(dest); err != nil {
			t.Fatal(err)
		}
	}
	if entries, err := os.ReadDir(dest); err != nil || len(entries) != 1 || entries[0].Name() != checkoutPrefix+"unrelated" {
		t.Fatalf("unexpected leftovers: %v, %v", entries, err)
	}
	checkFile(t, sentinel, "keep")
	if err := RemoveLeftovers(filepath.Join(dest, checkoutPrefix+"unrelated")); err == nil {
		t.Fatal("accepted a symlink as the destination")
	}
}
