package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func historyRowJSON(seq int, from, to, actor, at, reason string) string {
	return fmt.Sprintf(`{"sequence":%d,"from":%q,"to":%q,"actor":%q,"at":%q,"reason":%q,"revision":%d}`, seq, from, to, actor, at, reason, seq+1)
}

// historyServer answers the mode-history route as the gateway does, and records what it was asked.
func historyServer(t *testing.T, status int, rows ...string) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+" auth="+r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status != http.StatusOK {
			_, _ = fmt.Fprint(w, `{"error":"nope"}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"bot":%q,"responsibility":%q,"history":[%s]}`, cmpBot, cmpRID, strings.Join(rows, ","))
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func runHistory(t *testing.T, srv *httptest.Server, extra ...string) (code int, out, errOut string) {
	t.Helper()
	args := append([]string{"history", "--bot", cmpBot, "--responsibility", cmpRID, "--url", srv.URL, "--token", cmpToken}, extra...)
	var so, se bytes.Buffer
	code = runReview(args, &so, &se, srv.Client())
	return code, so.String(), se.String()
}

func TestReviewHistoryPrintsTheModeChangesNewestFirstOverTheOwnerRoute(t *testing.T) {
	srv, seen := historyServer(t, http.StatusOK,
		historyRowJSON(2, "active", "shadow", "user:alice", "2026-12-16T10:05:00Z", "rollback"),
		historyRowJSON(1, "shadow", "active", "user:alice", "2026-12-16T10:01:00Z", "cutover"))
	code, out, errOut := runHistory(t, srv)
	if code != 0 || errOut != "" {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "SEQ") || !strings.Contains(lines[1], "rollback") || !strings.Contains(lines[2], "cutover") {
		t.Fatalf("table:\n%s", out)
	}
	want := "GET /v1/bots/" + cmpBot + "/review-responsibilities/" + cmpRID + "/mode-history auth=Bearer " + cmpToken
	if !slices.Equal(*seen, []string{want}) {
		t.Fatalf("request %v, want %q", *seen, want)
	}
}

func TestReviewHistoryJSONIsDeterministicAndEmptyIsAnEmptyList(t *testing.T) {
	srv, _ := historyServer(t, http.StatusOK, historyRowJSON(1, "shadow", "active", "user:alice", "2026-12-16T10:01:00Z", "cutover"))
	code, first, _ := runHistory(t, srv, "--json")
	_, second, _ := runHistory(t, srv, "--json")
	if code != 0 || first != second || !strings.Contains(first, `"history":[{`) || !strings.Contains(first, `"reason":"cutover"`) {
		t.Fatalf("json %d %q vs %q", code, first, second)
	}
	empty, _ := historyServer(t, http.StatusOK)
	if code, out, _ := runHistory(t, empty, "--json"); code != 0 || !strings.Contains(out, `"history":[]`) {
		t.Fatalf("empty json %d %q", code, out)
	}
}

func TestReviewHistoryRefusedAccountsMissingResponsibilityAndBadReplies(t *testing.T) {
	for status, want := range map[int]string{http.StatusNotFound: "no such responsibility", http.StatusForbidden: "refused this account", http.StatusUnauthorized: "refused this account", http.StatusServiceUnavailable: "answered 503"} {
		srv, _ := historyServer(t, status)
		if code, out, errOut := runHistory(t, srv); code != reviewExitFailure || out != "" || !strings.Contains(errOut, want) {
			t.Errorf("status %d: code %d, stdout %q, stderr %q", status, code, out, errOut)
		}
	}
	var many []string
	for i := range maxHistoryRows + 1 {
		many = append(many, historyRowJSON(i+1, "shadow", "active", "user:alice", "2026-12-16T10:01:00Z", "x"))
	}
	for name, rows := range map[string][]string{
		"unreadable time": {historyRowJSON(1, "shadow", "active", "user:alice", "yesterday", "x")},
		"too many rows":   many,
	} {
		srv, _ := historyServer(t, http.StatusOK, rows...)
		if code, out, _ := runHistory(t, srv); code != reviewExitFailure || out != "" {
			t.Errorf("%s: code %d, stdout %q", name, code, out)
		}
	}
}

func TestReviewHistoryNeverPrintsControlCharacters(t *testing.T) {
	row := strings.Replace(historyRowJSON(1, "shadow", "active", "user:alice", "2026-12-16T10:01:00Z", "ok@gone"), "@", `\u001b[2J`, 1)
	srv, _ := historyServer(t, http.StatusOK, row)
	_, out, _ := runHistory(t, srv)
	if strings.ContainsRune(out, 0x1b) || !strings.Contains(out, "ok[2Jgone") {
		t.Fatalf("output %q", out)
	}
}

func TestReviewHistoryNeverFollowsARedirectWithTheToken(t *testing.T) {
	var elsewhere []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere = append(elsewhere, r.Header.Get("Authorization"))
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()
	if code, _, _ := runHistory(t, srv); code != reviewExitFailure || len(elsewhere) != 0 {
		t.Fatalf("code %d, the redirect target saw %v", code, elsewhere)
	}
}

func TestReviewHistoryConnectionAndUsageRules(t *testing.T) {
	var so, se bytes.Buffer
	run := func(args ...string) int {
		so.Reset()
		se.Reset()
		return runReview(args, &so, &se, http.DefaultClient)
	}
	base := []string{"history", "--bot", cmpBot, "--responsibility", cmpRID, "--token", cmpToken}
	if code := run(append(slices.Clone(base), "--url", "http://203.0.113.9:8443")...); code != reviewExitFailure || !strings.Contains(se.String(), "https unless") {
		t.Errorf("clear text beyond loopback: %d %q", code, se.String())
	}
	if code := run(base...); code != reviewExitFailure || !strings.Contains(se.String(), "--url") {
		t.Errorf("no address: %d %q", code, se.String())
	}
	if code := run("history", "--bot", cmpBot, "--responsibility", cmpRID, "--url", "http://127.0.0.1:1"); code != reviewExitFailure || !strings.Contains(se.String(), "LOBSLAW_LOGIN_TOKEN") {
		t.Errorf("no token: %d %q", code, se.String())
	}
	for _, args := range [][]string{{"history"}, {"history", "--bot", "x"}, {"history", "--nope"}, append(slices.Clone(base), "stray"), {"history", "--responsibility", cmpRID}} {
		if code := run(args...); code != reviewExitUsage {
			t.Errorf("%v: code %d, want usage", args, code)
		}
	}
}
