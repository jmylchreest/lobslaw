package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/github"
)

type githubLargeFileStub struct {
	githubStub
	content   string
	path, ref string
}

func (s *githubLargeFileStub) File(_ context.Context, _, _ string, path, ref string) (github.File, error) {
	s.path, s.ref = path, ref
	return github.File{Path: path, SHA: "blob-sha", Content: s.content}, s.check()
}

func TestGitHubFileBoundedHandler(t *testing.T) {
	stub := &githubLargeFileStub{content: strings.Repeat("a source line\n", 10000)}
	b := NewBuiltins()
	if err := RegisterGitHubBuiltins(b, stub); err != nil {
		t.Fatal(err)
	}
	handler, _ := b.Get("github_file")
	args := map[string]string{"owner": "alice", "repo": "repo", "path": "large.go", "ref": strings.Repeat("a", 40)}
	data, code, err := handler(t.Context(), args)
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	out := string(data)
	for _, marker := range []string{`"start_line":1`, `"end_line":200`, `"total_lines":10000`, `"next_start_line":201`, `"truncated":true`, `"sha":"blob-sha"`} {
		if !strings.Contains(out, marker) {
			t.Fatalf("missing %s", marker)
		}
	}
	if len(data) > githubFileWindowBytes+1024 {
		t.Fatalf("unbounded file result: %d bytes", len(data))
	}
	if stub.path != args["path"] || stub.ref != args["ref"] {
		t.Fatal("lost file revision")
	}
	if !strings.HasPrefix(out, `<untrusted source="tool:github_file:output">`) || strings.Count(out, "</untrusted>") != 1 {
		t.Fatal("missing trust boundary")
	}
	args["start_line"], args["end_line"] = "201", "205"
	data, code, err = handler(t.Context(), args)
	if err != nil || code != 0 || !strings.Contains(string(data), `"end_line":205`) {
		t.Fatalf("continuation: %s %v", data, err)
	}
	for _, bounds := range [][2]string{{"0", "1"}, {"-1", "1"}, {"1.5", "2"}, {"2", "1"}, {"1", ""}, {"92233720368547758080", "2"}} {
		args["start_line"], args["end_line"] = bounds[0], bounds[1]
		before := stub.calls
		if _, _, err := handler(t.Context(), args); err == nil || stub.calls != before {
			t.Fatalf("invalid range reached connector: %v", bounds)
		}
	}
}

func TestGitHubFileWindows(t *testing.T) {
	for _, tc := range []struct {
		name, content            string
		start, end               int
		want                     string
		first, last, total, next int
		truncated, fail          bool
	}{
		{name: "empty", start: 1},
		{name: "trailing newline", content: "one\ntwo\n", start: 1, want: "one\ntwo\n", first: 1, last: 2, total: 2},
		{name: "no trailing newline", content: "one\ntwo", start: 2, end: 2, want: "two", first: 2, last: 2, total: 2, truncated: true},
		{name: "unicode window", content: "one\n£日本\nthree\n", start: 2, end: 2, want: "£日本\n", first: 2, last: 2, total: 3, next: 3, truncated: true},
		{name: "past eof", content: "one", start: 2, fail: true},
		{name: "empty past eof", start: 2, fail: true},
		{name: "oversized single line", content: strings.Repeat("x", githubFileWindowBytes), start: 1, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := githubFileWindow(github.File{Content: tc.content}, "commit", tc.start, tc.end)
			if (err != nil) != tc.fail {
				t.Fatalf("err=%v", err)
			}
			if tc.fail {
				return
			}
			if v.Content != tc.want || v.StartLine != tc.first || v.EndLine != tc.last || v.TotalLines != tc.total || v.NextStartLine != tc.next || v.Truncated != tc.truncated {
				t.Fatalf("unexpected window: %+v", v)
			}
		})
	}
}

func TestGitHubFileEncodedBudgetAndContinuation(t *testing.T) {
	// Control characters and HTML expand when marshalled, so raw byte limits alone are insufficient.
	line := strings.Repeat("\t<", 80) + "\n"
	content := strings.Repeat(line, 200)
	v, err := githubFileWindow(github.File{Content: content}, "commit", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(v.Content)
	if len(encoded) > githubFileWindowBytes || !v.Truncated || v.NextStartLine < 2 {
		t.Fatalf("budget not enforced: %d bytes, %+v", len(encoded), v)
	}
	var got strings.Builder
	start := 1
	for {
		view, err := githubFileWindow(github.File{Content: content}, "commit", start, 0)
		if err != nil {
			t.Fatal(err)
		}
		got.WriteString(view.Content)
		if view.NextStartLine == 0 {
			break
		}
		if view.NextStartLine <= start {
			t.Fatal("continuation made no progress")
		}
		start = view.NextStartLine
	}
	if got.String() != content {
		t.Fatal("continuation lost or duplicated content")
	}
}

func TestGitHubFileRedactsBeforeWindowing(t *testing.T) {
	const body = "synthetic-credential-body"
	// The credential starts at line 200 and ends at 203. An interior-only
	// window has neither marker; the default window has only the opening one.
	content := strings.Repeat("ordinary source\n", 199) + "-----BEGIN RSA PRIVATE KEY-----\n" + body + "\n" + body + "\n-----END RSA PRIVATE KEY-----\nafter credential\n"
	stub := &githubLargeFileStub{content: content}
	b := NewBuiltins()
	if err := RegisterGitHubBuiltins(b, stub); err != nil {
		t.Fatal(err)
	}
	handler, _ := b.Get("github_file")
	for _, tc := range []struct {
		start, end  string
		first, last int
	}{
		{first: 1, last: 200},
		{start: "201", end: "202", first: 201, last: 202},
		{start: "201", first: 201, last: 204},
		{start: "204", end: "204", first: 204, last: 204},
	} {
		args := map[string]string{"owner": "alice", "repo": "repo", "path": "file", "ref": "commit"}
		if tc.start != "" {
			args["start_line"] = tc.start
		}
		if tc.end != "" {
			args["end_line"] = tc.end
		}
		data, code, err := handler(t.Context(), args)
		if err != nil || code != 0 {
			t.Fatalf("handler: %d %v", code, err)
		}
		out := string(data)
		if strings.Contains(out, body) || strings.Contains(out, "PRIVATE KEY") {
			t.Fatal("credential span leaked through a file window")
		}
		// Source metadata and content remain parseable after redaction and wrapping.
		prefix := `<untrusted source="tool:github_file:output">` + "\n"
		raw := strings.TrimSuffix(strings.TrimPrefix(out, prefix), "\n</untrusted>\n")
		var v githubFileView
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatalf("invalid window JSON: %v; output=%s", err, out)
		}
		if v.StartLine != tc.first || v.EndLine != tc.last || v.TotalLines != 204 {
			t.Fatalf("source offsets shifted: %+v", v)
		}
		if tc.first == 204 && v.Content != "after credential\n" {
			t.Fatalf("following source moved: %q", v.Content)
		}
		if tc.first == 201 && tc.last == 202 && v.Content != "[redacted]\n[redacted]\n" {
			t.Fatalf("interior credential window: %q", v.Content)
		}
	}
}

func TestGitHubFileBudgetsRedactedContent(t *testing.T) {
	// The unredacted first line exceeds the output budget; its sanitised form fits.
	stub := &githubLargeFileStub{content: "-----BEGIN PRIVATE KEY-----" + strings.Repeat("x", githubFileWindowBytes) + "-----END PRIVATE KEY-----\nordinary source\n"}
	b := NewBuiltins()
	if err := RegisterGitHubBuiltins(b, stub); err != nil {
		t.Fatal(err)
	}
	handler, _ := b.Get("github_file")
	data, code, err := handler(t.Context(), map[string]string{"owner": "alice", "repo": "repo", "path": "file"})
	if err != nil || code != 0 {
		t.Fatalf("budget applied before redaction: %d %v", code, err)
	}
	if !strings.Contains(string(data), `"end_line":2`) || len(data) > githubFileWindowBytes {
		t.Fatalf("unexpected sanitised window: %s", data)
	}
}
