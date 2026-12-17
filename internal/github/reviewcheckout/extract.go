package reviewcheckout

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const tarBlockSize = 512

// countedReader reads one byte beyond its budget to distinguish a complete
// stream at the limit from a longer stream.
type countedReader struct {
	ctx   context.Context
	src   io.Reader
	label string
	max   int64
	read  int64
}

func (r *countedReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.read > r.max {
		return 0, r.limitError()
	}
	n, err := r.src.Read(p[:min(int64(len(p)), r.max-r.read+1)])
	r.read += int64(n)
	if r.read > r.max {
		return n, r.limitError()
	}
	return n, err
}

func (r *countedReader) limitError() error {
	return fmt.Errorf("%s byte limit exceeded", r.label)
}

type extraction struct {
	limits    limits
	root      *os.Root
	prefix    string
	tree      gitEntry
	extracted int64
	entries   int
	nodes     int
}

func extract(ctx context.Context, src io.Reader, root *os.Root, limits limits) (string, error) {
	compressed := &countedReader{ctx: ctx, src: src, max: limits.compressed, label: "compressed"}
	gz, err := gzip.NewReader(bufio.NewReader(compressed))
	if err != nil {
		return "", fmt.Errorf("open gzip: %w", err)
	}
	defer func() { _ = gz.Close() }()
	decoded := &countedReader{ctx: ctx, src: gz, max: limits.decoded, label: "decoded archive"}
	state := extraction{root: root, limits: limits, tree: newGitDirectory()}
	if err := state.readTar(decoded); err != nil {
		return "", err
	}
	// Readers above these counters can consume bytes returned alongside an error.
	for _, counter := range []*countedReader{compressed, decoded} {
		if counter.read > counter.max {
			return "", counter.limitError()
		}
	}
	id := state.tree.treeID()
	return hex.EncodeToString(id[:]), nil
}

func (e *extraction) readTar(decoded *countedReader) error {
	tr := tar.NewReader(decoded)
	var lastSize int64
	for {
		before := decoded.read
		header, err := tr.Next()
		if err == io.EOF {
			padding := (tarBlockSize - lastSize%tarBlockSize) % tarBlockSize
			if e.prefix == "" || decoded.read-before != padding+2*tarBlockSize {
				return errors.New("missing archive root or tar end marker")
			}
			return checkTarEnd(decoded)
		}
		if err != nil {
			return fmt.Errorf("read tar header: %w", err)
		}
		if err := e.add(tr, header); err != nil {
			return err
		}
		lastSize = header.Size
	}
}

// Drain through gzip's checksum and HTTP EOF. Git tar archives can have zero
// padding after the end marker.
func checkTarEnd(r io.Reader) error {
	var buf [32 << 10]byte
	for {
		n, err := r.Read(buf[:])
		for _, b := range buf[:n] {
			if b != 0 {
				return errors.New("unexpected data after tar end marker")
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("finish archive: %w", err)
		}
	}
}

func (e *extraction) add(src io.Reader, h *tar.Header) error {
	e.entries++
	if e.entries > e.limits.entries {
		return errors.New("archive entry count limit exceeded")
	}
	// Git's global PAX comment is metadata. It supplies no path or content.
	if h.Typeflag == tar.TypeXGlobalHeader && e.entries == 1 {
		return nil
	}
	if err := e.checkEntry(h); err != nil {
		return err
	}
	name := strings.TrimSuffix(h.Name, "/")
	if err := validateArchivePath(name); err != nil {
		return err
	}
	prefix, relative, nested := strings.Cut(name, "/")
	if e.prefix == "" && !nested && h.Typeflag == tar.TypeDir {
		e.prefix = prefix
		return nil
	}
	if e.prefix == "" || prefix != e.prefix || !nested {
		return errors.New("entry outside the archive root or duplicate root")
	}
	directory := h.Typeflag == tar.TypeDir
	entry, drop, err := e.register(relative, directory)
	if err != nil {
		return err
	}
	if directory {
		if drop {
			return nil
		}
		return e.root.MkdirAll(filepath.FromSlash(relative), 0o700)
	}
	e.extracted += h.Size
	return e.writeFile(src, h, entry, relative, drop)
}

func (e *extraction) checkEntry(h *tar.Header) error {
	switch h.Typeflag {
	case tar.TypeReg:
		if strings.HasSuffix(h.Name, "/") || h.Linkname != "" {
			return errors.New("invalid regular file header")
		}
	case tar.TypeDir:
		if h.Size != 0 || h.Linkname != "" {
			return errors.New("invalid directory header")
		}
	default:
		return fmt.Errorf("unsupported tar entry type %q", h.Typeflag)
	}
	for key := range h.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") {
			return errors.New("sparse tar entry refused")
		}
	}
	if len(h.Name) > e.limits.path {
		return errors.New("archive path length limit exceeded")
	}
	if h.Size < 0 || h.Size > e.limits.file {
		return errors.New("archive file size limit exceeded")
	}
	if h.Size > e.limits.extracted-e.extracted {
		return errors.New("extracted byte limit exceeded")
	}
	return nil
}

func validateArchivePath(name string) error {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, `\:`) || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("unsafe archive path %q", name)
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return fmt.Errorf("unsafe archive path %q", name)
		}
	}
	if _, err := filepath.Localize(name); err != nil {
		return fmt.Errorf("unsafe archive path %q", name)
	}
	return nil
}

func (e *extraction) register(path string, directory bool) (*gitEntry, bool, error) {
	parent := &e.tree
	drop := false
	for {
		name, remaining, nested := strings.Cut(path, "/")
		drop = drop || omittedName(name)
		entry, err := e.child(parent, name, directory || nested)
		if err != nil {
			return nil, false, err
		}
		if !nested {
			if entry.explicit {
				return nil, false, fmt.Errorf("duplicate archive path %q", name)
			}
			entry.explicit = true
			return entry, drop, nil
		}
		parent, path = entry, remaining
	}
}

func omittedName(name string) bool {
	return strings.EqualFold(name, ".git") || strings.EqualFold(name, ".aide") || strings.EqualFold(name, ".aideignore")
}

func (e *extraction) child(parent *gitEntry, name string, directory bool) (*gitEntry, error) {
	key := strings.Map(foldRune, name)
	if entry := parent.children[key]; entry != nil {
		if entry.name != name || (entry.children != nil) != directory {
			return nil, fmt.Errorf("case-colliding or conflicting archive path %q", name)
		}
		return entry, nil
	}
	e.nodes++
	if e.nodes > e.limits.entries {
		return nil, errors.New("archive path count limit exceeded")
	}
	entry := &gitEntry{name: name}
	if directory {
		dir := newGitDirectory()
		entry.children, entry.mode = dir.children, dir.mode
	}
	parent.children[key] = entry
	return entry, nil
}

func foldRune(r rune) rune {
	lowest := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		lowest = min(lowest, next)
	}
	return lowest
}

func (e *extraction) writeFile(src io.Reader, h *tar.Header, entry *gitEntry, path string, drop bool) (err error) {
	hash := newGitHash("blob", h.Size)
	var dst io.Writer = hash
	if !drop {
		path = filepath.FromSlash(path)
		if err := e.root.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		f, err := e.root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		dst = io.MultiWriter(hash, f)
	}
	if _, err := io.CopyN(dst, src, h.Size); err != nil {
		return fmt.Errorf("read archive file: %w", err)
	}
	hash.Sum(entry.id[:0])
	entry.mode = "100644"
	if h.Mode&0o100 != 0 {
		entry.mode = "100755"
	}
	return nil
}
