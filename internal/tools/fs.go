package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/policy"
)

// readFileLineCap prevents a malicious or overeager tool call from
// siphoning an entire log file into the LLM context. 2000 matches
// opencode's read ceiling — the model almost never needs more.
const (
	readFileDefaultLimit = 200
	readFileMaxLimit     = 2000
	readFileLineCharCap  = 2000

	listFilesDefaultLimit = 200
	listFilesMaxLimit     = 1000
	globMaxMatches        = 500
)

// readFileBuiltin streams a text file with offset/limit paging.
// JSON output so the model can reason about line numbers without
// re-parsing.
func readFileBuiltin(ctx context.Context, args map[string]string) ([]byte, int, error) {
	path := strings.TrimSpace(args["path"])
	if path == "" {
		return compute.MarshalToolError("missing_arg", "path is required",
			"pass path as an absolute filesystem path string")
	}
	target, errPayload, errExit := resolveFsTarget(path, false)
	if errExit != 0 {
		return errPayload, errExit, nil
	}
	if target.Path != "" {
		path = target.Path
	}
	if !filepath.IsAbs(path) {
		return compute.MarshalToolError("relative_path", "path must be absolute OR mount-scoped (e.g. 'workspace/notes.md')",
			mountLabelHint())
	}
	if payload, exit, refused := compute.HardlinePathRefusal(path, "read"); refused {
		return payload, exit, nil
	}
	offset := 0
	if raw, ok := args["offset"]; ok && raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			offset = n
		}
	}
	limit := readFileDefaultLimit
	if raw, ok := args["limit"]; ok && raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > readFileMaxLimit {
		limit = readFileMaxLimit
	}

	f, err := target.Open()
	if err != nil {
		if payload, exit, ok := escapeRefusal(err); ok {
			return payload, exit, nil
		}
		if os.IsNotExist(err) {
			return compute.MarshalToolError("path_not_found", path+" does not exist",
				"call list_files on the parent directory to see what's there, or glob to search by pattern")
		}
		if os.IsPermission(err) {
			return compute.MarshalToolError("permission_denied", path+": permission denied",
				"the lobslaw process cannot read this file; try a path inside a configured storage mount")
		}
		return compute.MarshalToolError("read_failed", "open "+path+": "+err.Error(),
			"check the path exists and is readable")
	}
	defer func() { _ = f.Close() }()
	target.includeExposure(ctx, "read_file", f)

	if fi, statErr := f.Stat(); statErr == nil && fi.IsDir() {
		return compute.MarshalToolError("is_directory", path+" is a directory, not a file",
			"use list_files to enumerate directory entries, or glob to find files matching a pattern")
	}

	scanner := bufio.NewScanner(f)
	// Bump the max-token size — default 64KB chokes on long log lines.
	scanner.Buffer(make([]byte, 0, scannerMaxLineBytes), scannerMaxLineBytes)

	var (
		collected []string
		total     int
	)
	for scanner.Scan() {
		total++
		if total-1 < offset {
			continue
		}
		if len(collected) >= limit {
			continue
		}
		line := scanner.Text()
		if len(line) > readFileLineCharCap {
			line = line[:readFileLineCharCap] + "…[truncated]"
		}
		collected = append(collected, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, 1, fmt.Errorf("read_file: scan: %w", err)
	}

	out, err := json.Marshal(map[string]any{
		"path":       path,
		"line_count": total,
		"offset":     offset,
		"returned":   len(collected),
		"content":    strings.Join(collected, "\n"),
	})
	if err != nil {
		return nil, 1, err
	}
	return out, 0, nil
}

// listFilesBuiltin returns directory entries with name, is_dir, size.
// Absolute path required; internal paths hidden; output capped.
func listFilesBuiltin(ctx context.Context, args map[string]string) ([]byte, int, error) {
	path := strings.TrimSpace(args["path"])
	if path == "" {
		return compute.MarshalToolError("missing_arg", "path is required",
			"pass path as an absolute directory path string")
	}
	target, errPayload, errExit := resolveFsTarget(path, false)
	if errExit != 0 {
		return errPayload, errExit, nil
	}
	if target.Path != "" {
		path = target.Path
	}
	if !filepath.IsAbs(path) {
		return compute.MarshalToolError("relative_path", "path must be absolute OR mount-scoped",
			"use '/abs/path' or 'mount-label/subpath' (see debug_storage for mounts)")
	}
	// The floor, on the directory being listed. It used to be an
	// isInternalPath check against a list that did not know about
	// ~/.ssh, so listing it was permitted and only the entry filter
	// below stood between the caller and the names inside.
	if payload, exit, refused := compute.HardlinePathRefusal(path, "listed"); refused {
		return payload, exit, nil
	}
	limit := listFilesDefaultLimit
	if raw, ok := args["limit"]; ok && raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > listFilesMaxLimit {
		limit = listFilesMaxLimit
	}

	info, err := target.Stat()
	if err != nil {
		if payload, exit, ok := escapeRefusal(err); ok {
			return payload, exit, nil
		}
		if os.IsNotExist(err) {
			return compute.MarshalToolError("path_not_found", path+" does not exist",
				"try list_files on a parent directory, or use glob to search by pattern")
		}
		if os.IsPermission(err) {
			return compute.MarshalToolError("permission_denied", path+": permission denied", "")
		}
		return compute.MarshalToolError("stat_failed", err.Error(), "")
	}
	if !info.IsDir() {
		return compute.MarshalToolError("is_file", path+" is a file, not a directory",
			"use read_file to read its contents")
	}

	entries, err := target.ReadDir()
	if err != nil {
		return compute.MarshalToolError("read_failed", err.Error(), "")
	}
	target.includeExposure(ctx, "list_files", nil)

	type entry struct {
		Name  string `json:"name"`
		IsDir bool   `json:"is_dir"`
		Size  int64  `json:"size,omitempty"`
	}
	out := make([]entry, 0, len(entries))
	truncated := false
	for _, e := range entries {
		// Joined with the directory, not the bare name. A basename
		// carries no context, so an entry filter given "id_rsa" cannot
		// know it is looking inside ~/.ssh — every directory-scoped
		// rule in the floor was invisible here.
		if isInternalPath(filepath.Join(path, e.Name())) {
			continue
		}
		if len(out) >= limit {
			truncated = true
			break
		}
		fi, ferr := e.Info()
		var size int64
		if ferr == nil && !e.IsDir() {
			size = fi.Size()
		}
		out = append(out, entry{Name: e.Name(), IsDir: e.IsDir(), Size: size})
		includeMountExposure(ctx, "list_files", filepath.Join(path, e.Name()), false)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return out[i].Name < out[j].Name
	})

	payload, err := json.Marshal(map[string]any{
		"path":      path,
		"entries":   out,
		"count":     len(out),
		"truncated": truncated,
	})
	if err != nil {
		return nil, 1, err
	}
	return payload, 0, nil
}

// globBuiltin walks a root directory matching entries against a
// glob pattern. Uses doublestar-style `**` semantics via a simple
// walker so `**/*.md` finds markdown files at any depth. Result set
// is capped at globMaxMatches.
func globBuiltin(ctx context.Context, args map[string]string) ([]byte, int, error) {
	pattern := strings.TrimSpace(args["pattern"])
	if pattern == "" {
		return compute.MarshalToolError("missing_arg", "pattern is required",
			"pass a glob pattern like \"**/*.md\" or \"*.go\"")
	}
	root := strings.TrimSpace(args["path"])
	if root == "" {
		return compute.MarshalToolError("missing_arg", "path is required",
			"pass an absolute root directory to walk")
	}
	resolved, errPayload, errExit := resolveFsPath(root, false)
	if errExit != 0 {
		return errPayload, errExit, nil
	}
	if resolved != "" {
		root = resolved
	}
	if !filepath.IsAbs(root) {
		return compute.MarshalToolError("relative_path", "path must be absolute OR mount-scoped",
			"use '/abs/path' or 'mount-label/subpath'")
	}
	if payload, exit, refused := compute.HardlinePathRefusal(root, "walked"); refused {
		return payload, exit, nil
	}
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) {
			return compute.MarshalToolError("path_not_found", root+" does not exist",
				"try list_files on a parent directory first to find a valid root")
		}
		return compute.MarshalToolError("stat_failed", err.Error(), "")
	}

	type match struct {
		Path  string `json:"path"`
		IsDir bool   `json:"is_dir"`
		Size  int64  `json:"size,omitempty"`
	}
	var matches []match
	truncated := false
	includeMountExposure(ctx, "glob", root, true)

	err := filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if isInternalPath(p) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if len(matches) >= globMaxMatches {
			truncated = true
			return filepath.SkipAll
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		if matchGlob(pattern, rel) || matchGlob(pattern, filepath.Base(p)) {
			var size int64
			if !d.IsDir() {
				if fi, ferr := d.Info(); ferr == nil {
					size = fi.Size()
				}
			}
			matches = append(matches, match{Path: p, IsDir: d.IsDir(), Size: size})
		}
		return nil
	})
	if err != nil && !errors.Is(err, filepath.SkipAll) {
		return nil, 1, fmt.Errorf("glob: %w", err)
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].Path < matches[j].Path })

	payload, err := json.Marshal(map[string]any{
		"pattern":   pattern,
		"root":      root,
		"matches":   matches,
		"count":     len(matches),
		"truncated": truncated,
	})
	if err != nil {
		return nil, 1, err
	}
	return payload, 0, nil
}

// matchGlob supports `**` as a multi-segment wildcard in addition to
// filepath.Match's single-segment semantics. Pattern is converted
// to a regex-equivalent by splitting on `**`, matching each piece
// with filepath.Match, and requiring contiguous coverage.
func matchGlob(pattern, name string) bool {
	name = filepath.ToSlash(name)
	pattern = filepath.ToSlash(pattern)
	if !strings.Contains(pattern, "**") {
		ok, _ := filepath.Match(pattern, name)
		return ok
	}
	parts := strings.Split(pattern, "**")
	idx := 0
	for i, part := range parts {
		if part == "" {
			continue
		}
		p := strings.Trim(part, "/")
		// First part must match from start; middle/last may skip ahead.
		if i == 0 {
			segs := strings.SplitN(name, "/", strings.Count(p, "/")+2)
			if len(segs) <= strings.Count(p, "/") {
				return false
			}
			prefix := strings.Join(segs[:strings.Count(p, "/")+1], "/")
			if ok, _ := filepath.Match(p, prefix); !ok {
				return false
			}
			idx = len(prefix) + 1
			continue
		}
		// Search for p in the remaining tail, segment-wise.
		tail := name[min(idx, len(name)):]
		if i == len(parts)-1 && !strings.HasSuffix(pattern, "**") {
			// Last piece must match suffix.
			base := filepath.Base(name)
			if ok, _ := filepath.Match(p, base); ok {
				return true
			}
			// Fallback: try relative match.
			if ok, _ := filepath.Match(p, tail); ok {
				return true
			}
			return false
		}
		if !strings.Contains(tail, p) {
			return false
		}
	}
	return true
}

// searchFilesBuiltin shells out to ripgrep when available, grep -rn
// otherwise. Result set is capped so a pathological pattern doesn't
// flood the model's context.
const searchFilesMaxMatches = 100

func searchFilesBuiltin(ctx context.Context, args map[string]string) ([]byte, int, error) {
	pattern := strings.TrimSpace(args["pattern"])
	if pattern == "" {
		return compute.MarshalToolError("missing_arg", "pattern is required",
			"pass a regex pattern to search for")
	}
	searchPath := strings.TrimSpace(args["path"])
	if searchPath == "" {
		return compute.MarshalToolError("missing_arg", "path is required",
			"pass an absolute directory or file path to search under. grep does NOT search the web or GitHub — use fetch_url for that")
	}
	// The shared chain, which adds the hardline floor and policy.d.
	// search_files returns matching LINES, so it is a content-returning
	// tool and belongs to read_file's standard — it previously refused
	// cluster-internal paths but would happily grep a hardline one.
	// list_files and glob return names only and stay as they are.
	resolved, errPayload, errExit := guardRead("search_files", searchPath)
	if errExit != 0 {
		return errPayload, errExit, nil
	}
	searchPath = resolved
	if _, err := os.Stat(searchPath); err != nil {
		if os.IsNotExist(err) {
			return compute.MarshalToolError("path_not_found", searchPath+" does not exist",
				"try list_files on a parent directory to find a valid path. grep searches LOCAL files only — for web/GitHub use fetch_url or web_search")
		}
		return compute.MarshalToolError("stat_failed", err.Error(), "")
	}
	glob := strings.TrimSpace(args["glob"])

	bin, argv := chooseSearchCommand(pattern, searchPath, glob)
	includeMountExposure(ctx, "grep", searchPath, true)
	cmd := exec.CommandContext(ctx, bin, argv...)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/local/bin"}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	stdout, err := cmd.Output()
	// Exit code 1 = no matches (rg + grep agree) — surface as an
	// empty result set, not an error.
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			empty, merr := json.Marshal(map[string]any{
				"pattern": pattern,
				"matches": []any{},
			})
			if merr != nil {
				return nil, 1, merr
			}
			return empty, 0, nil
		}
		stderr := strings.TrimSpace(stderrBuf.String())
		if stderr == "" {
			stderr = err.Error()
		}
		// Exit 2 from rg/grep typically means bad regex or unreadable path.
		return compute.MarshalToolError("search_failed", stderr,
			"if the error mentions 'regex', simplify the pattern. If it mentions the path, verify it exists with list_files")
	}

	matches := parseSearchOutput(bin, stdout)
	if len(matches) > searchFilesMaxMatches {
		matches = matches[:searchFilesMaxMatches]
	}
	out, err := json.Marshal(map[string]any{
		"pattern": pattern,
		"path":    searchPath,
		"matches": matches,
	})
	if err != nil {
		return nil, 1, err
	}
	return out, 0, nil
}

// chooseSearchCommand prefers ripgrep when installed — it's faster
// and respects .gitignore by default. Falls back to grep -rn so the
// tool works on bare minimal systems.
func chooseSearchCommand(pattern, path, glob string) (string, []string) {
	if rg, err := exec.LookPath("rg"); err == nil {
		args := []string{"--no-heading", "--line-number", fmt.Sprintf("--max-count=%d", searchFileMaxMatchesPerFile)}
		if glob != "" {
			args = append(args, "--glob", glob)
		}
		for _, excluded := range policy.SearchPathExclusions() {
			args = append(args, "--glob", "!"+excluded)
		}
		args = append(args, "--", pattern, path)
		return rg, args
	}
	args := []string{"-rn"}
	if glob != "" {
		args = append(args, "--include="+glob)
	}
	for _, excluded := range policy.SearchPathExclusions() {
		args = append(args, "--exclude="+excluded, "--exclude-dir="+excluded)
	}
	args = append(args, "-e", pattern, path)
	return "/usr/bin/grep", args
}

// parseSearchOutput handles both ripgrep and grep line shapes:
// "<path>:<line>:<content>". grep's --include-omitted path may
// start with ./ — tolerate either.
func parseSearchOutput(bin string, raw []byte) []map[string]any {
	_ = bin
	out := []map[string]any{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		if verdict, _ := policy.CheckPath(parts[0]); verdict == policy.PathDenied {
			continue
		}
		ln, err := strconv.Atoi(parts[1])
		if err != nil {
			continue
		}
		content := parts[2]
		if len(content) > readFileLineCharCap {
			content = content[:readFileLineCharCap] + "…[truncated]"
		}
		out = append(out, map[string]any{
			"path":        parts[0],
			"line_number": ln,
			"line":        content,
		})
	}
	return out
}
