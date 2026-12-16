package main

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// Bounds on the untrusted legacy file and on the node's reply.
const (
	maxLegacyFileBytes     = 1 << 20
	maxLegacyCases         = 5000
	maxLegacyNoteBytes     = 512
	maxLegacyPRNumber      = 1<<31 - 1
	maxReviewReplyBytes    = 4 << 20
	maxDecisionRows        = 200
	maxErrorBodyBytes      = 512
	maxRepoOwnerBytes      = 39
	maxRepoNameBytes       = 100
	fullSHALength          = 40
	reviewExitDisagreement = 3
	reviewExitUsage        = 2
	reviewExitFailure      = 1
)

const reviewUsage = `Usage: lobslaw review compare --bot <id> --responsibility <id> --legacy <cases.json> [--json]
       lobslaw review history --bot <id> --responsibility <id> [--json]

Compares the native shadow decisions of one responsibility with the cases a
legacy reviewer would have decided. Nothing is written anywhere.

Connection: --url, or --config for the gateway port; sign in with --token or
LOBSLAW_LOGIN_TOKEN, the same Bearer JWT as 'lobslaw login'.

'review history' prints the recorded mode changes of one responsibility (its
cutovers and rollbacks), newest first. Nothing is written anywhere.

Exit status: 0 when every legacy case agrees (native-only cases are reported
but do not fail), 3 when any case disagrees or has no native decision, 2 for
bad usage and 1 for any other failure.`

// legacyCase is one expectation from the legacy reviewer; the note is bounded and never read or printed.
type legacyCase struct {
	Repo   string `json:"repo"`
	PR     uint64 `json:"pr"`
	Head   string `json:"head"`
	Expect string `json:"expect"`
	Note   string `json:"note,omitempty"`
}

type legacyFile struct {
	Cases []legacyCase `json:"cases"`
}

// caseKey identifies one head of one pull request.
type caseKey struct {
	Repo string
	PR   uint64
	Head string
}

func (k caseKey) compare(o caseKey) int {
	return cmp.Or(strings.Compare(k.Repo, o.Repo), cmp.Compare(k.PR, o.PR), strings.Compare(k.Head, o.Head))
}

// nativeDecision is the part of the node's decision row the comparison reads.
type nativeDecision struct {
	Repository  string   `json:"repository"`
	PR          uint64   `json:"pr"`
	HeadSHA     string   `json:"head_sha"`
	Eligible    bool     `json:"eligible"`
	Holds       []string `json:"holds"`
	EvaluatedAt string   `json:"evaluated_at"`
}

type decisionReply struct {
	Decisions []nativeDecision `json:"decisions"`
}

// Comparison outcomes.
const (
	outcomeAgree      = "agree"
	outcomeDisagree   = "disagree"
	outcomeNativeOnly = "native_only"
	outcomeLegacyOnly = "legacy_only"
)

// compareRow is one case in the report.
type compareRow struct {
	Repository string   `json:"repository"`
	PR         uint64   `json:"pr"`
	HeadSHA    string   `json:"head_sha"`
	Legacy     string   `json:"legacy,omitempty"`
	Native     []string `json:"native,omitempty"`
	Outcome    string   `json:"outcome"`
}

type compareSummary struct {
	Agree      int `json:"agree"`
	Disagree   int `json:"disagree"`
	NativeOnly int `json:"native_only"`
	LegacyOnly int `json:"legacy_only"`
}

type compareReport struct {
	Bot            string         `json:"bot"`
	Responsibility string         `json:"responsibility"`
	Agreed         bool           `json:"agreed"`
	Summary        compareSummary `json:"summary"`
	Cases          []compareRow   `json:"cases"`
}

func dispatchReview(args []string) bool {
	idx := findSubcmd(args, "review")
	if idx < 0 {
		return false
	}
	os.Exit(runReview(args[idx+1:], os.Stdout, os.Stderr, egress.For("review-compare").HTTPClient()))
	return true
}

func runReview(args []string, stdout, stderr io.Writer, client *http.Client) int {
	if len(args) > 0 {
		switch args[0] {
		case "compare":
			return runReviewCompare(args[1:], stdout, stderr, client)
		case "history":
			return runReviewHistory(args[1:], stdout, stderr, client)
		}
	}
	_, _ = fmt.Fprintln(stderr, reviewUsage)
	return reviewExitUsage
}

type reviewCompareOptions struct {
	bot, responsibility, legacy, baseURL, config, token string
	asJSON                                              bool
	timeout                                             time.Duration
}

func runReviewCompare(args []string, stdout, stderr io.Writer, client *http.Client) int {
	var o reviewCompareOptions
	fs := flagSetWithHelpOutput("review compare", flag.ContinueOnError, io.Discard)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.bot, "bot", "", "bot ID that owns the responsibility")
	fs.StringVar(&o.responsibility, "responsibility", "", "responsibility ID")
	fs.StringVar(&o.legacy, "legacy", "", "legacy cases JSON file")
	fs.BoolVar(&o.asJSON, "json", false, "print the report as JSON")
	fs.StringVar(&o.baseURL, "url", envOr("LOBSLAW_GATEWAY_URL", ""), "gateway base URL; defaults to the loopback port from --config")
	fs.StringVar(&o.config, "config", envOr("LOBSLAW_CONFIG", ""), "path to config.toml, for the gateway port")
	fs.StringVar(&o.token, "token", os.Getenv("LOBSLAW_LOGIN_TOKEN"), "Bearer JWT for the enrolled user (or LOBSLAW_LOGIN_TOKEN)")
	fs.DurationVar(&o.timeout, "timeout", defaultRPCTimeout, "per-request timeout")
	if positional, err := parseFlagsAndPositionals(fs, args); err != nil || len(positional) != 0 {
		_, _ = fmt.Fprintln(stderr, reviewUsage)
		return reviewExitUsage
	}
	if o.bot == "" || o.responsibility == "" || o.legacy == "" {
		_, _ = fmt.Fprintln(stderr, "review compare: --bot, --responsibility and --legacy are required")
		return reviewExitUsage
	}
	report, err := compareFromNode(&o, client)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "review compare: %v\n", err)
		return reviewExitFailure
	}
	if o.asJSON {
		err = writeCompareJSON(stdout, report)
	} else {
		err = writeCompareTable(stdout, report)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "review compare: %v\n", err)
		return reviewExitFailure
	}
	if !report.Agreed {
		return reviewExitDisagreement
	}
	return 0
}

func compareFromNode(o *reviewCompareOptions, client *http.Client) (compareReport, error) {
	cases, err := readLegacyFile(o.legacy)
	if err != nil {
		return compareReport{}, err
	}
	if strings.TrimSpace(o.token) == "" {
		return compareReport{}, errors.New("--token or LOBSLAW_LOGIN_TOKEN containing an enrolled JWT is required")
	}
	endpoint, err := reviewRouteURL(o, "decisions")
	if err != nil {
		return compareReport{}, err
	}
	rows, err := fetchDecisions(client, endpoint, strings.TrimSpace(o.token), o.timeout)
	if err != nil {
		return compareReport{}, err
	}
	native, err := nativeClasses(rows)
	if err != nil {
		return compareReport{}, err
	}
	report := compareCases(cases, native)
	report.Bot, report.Responsibility = o.bot, o.responsibility
	return report, nil
}

// reviewRouteURL builds one responsibility route and refuses to send a token over clear text beyond loopback.
func reviewRouteURL(o *reviewCompareOptions, segment string) (string, error) {
	base := o.baseURL
	if base == "" {
		if o.config == "" {
			return "", errors.New("--url (or LOBSLAW_GATEWAY_URL), or --config for the gateway port, is required")
		}
		cfg, err := config.Load(config.LoadOptions{Path: o.config})
		if err != nil {
			return "", fmt.Errorf("load config %q: %w", o.config, err)
		}
		port := cfg.Gateway.HTTPPort
		if port == 0 {
			port = config.DefaultGatewayHTTPPort
		}
		base = "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("--url must be an http or https base URL without credentials, query or fragment")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && isLoopbackHost(u.Hostname()):
	default:
		return "", errors.New("--url must be https unless it names a loopback address, so the token is never sent in clear text")
	}
	return u.JoinPath("v1", "bots", o.bot, "review-responsibilities", o.responsibility, segment).String(), nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// fetchReviewBody GETs one route with the Bearer token and returns the bounded body of a 200 reply.
func fetchReviewBody(client *http.Client, endpoint, token string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	noRedirect := *client
	// DECISION: a redirect would carry the Bearer token to a host the operator never named.
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach the node: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReviewReplyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read reply: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, statusError(resp.StatusCode, body)
	}
	if len(body) > maxReviewReplyBytes {
		return nil, fmt.Errorf("the node's reply is over %d bytes", maxReviewReplyBytes)
	}
	return body, nil
}

func fetchDecisions(client *http.Client, endpoint, token string, timeout time.Duration) ([]nativeDecision, error) {
	body, err := fetchReviewBody(client, endpoint, token, timeout)
	if err != nil {
		return nil, err
	}
	var reply decisionReply
	if err := json.Unmarshal(body, &reply, jsontext.AllowDuplicateNames(false)); err != nil {
		return nil, fmt.Errorf("decode the node's reply: %w", err)
	}
	if len(reply.Decisions) > maxDecisionRows {
		return nil, fmt.Errorf("the node returned more than %d decisions", maxDecisionRows)
	}
	return reply.Decisions, nil
}

func statusError(code int, body []byte) error {
	var parsed struct {
		Error string `json:"error"`
	}
	msg := ""
	if json.Unmarshal(body, &parsed) == nil {
		msg = parsed.Error
	}
	if len(msg) > maxErrorBodyBytes {
		msg = msg[:maxErrorBodyBytes]
	}
	switch code {
	case http.StatusNotFound:
		return fmt.Errorf("no such responsibility on that bot for this account (%s)", msg)
	case http.StatusForbidden, http.StatusUnauthorized:
		return fmt.Errorf("the node refused this account (%d): %s", code, msg)
	}
	return fmt.Errorf("the node answered %d: %s", code, msg)
}

// readLegacyFile reads the untrusted cases file under a size bound and refuses anything that is not a regular file.
func readLegacyFile(path string) ([]legacyCase, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open legacy file: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat legacy file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("legacy file is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLegacyFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read legacy file: %w", err)
	}
	return parseLegacyCases(data)
}

// parseLegacyCases decodes strictly, validates every case and returns them in key order.
func parseLegacyCases(data []byte) ([]legacyCase, error) {
	if len(data) > maxLegacyFileBytes {
		return nil, fmt.Errorf("legacy file is over %d bytes", maxLegacyFileBytes)
	}
	var file legacyFile
	if err := json.Unmarshal(data, &file, json.RejectUnknownMembers(true), jsontext.AllowDuplicateNames(false)); err != nil {
		return nil, fmt.Errorf("legacy file: %w", err)
	}
	if len(file.Cases) == 0 {
		return nil, errors.New("legacy file has no cases")
	}
	if len(file.Cases) > maxLegacyCases {
		return nil, fmt.Errorf("legacy file has more than %d cases", maxLegacyCases)
	}
	seen := make(map[caseKey]struct{}, len(file.Cases))
	for i := range file.Cases {
		c := &file.Cases[i]
		if err := c.normalise(); err != nil {
			return nil, fmt.Errorf("legacy case %d: %w", i+1, err)
		}
		k := c.key()
		if _, dup := seen[k]; dup {
			return nil, fmt.Errorf("legacy case %d repeats %s#%d at %s", i+1, k.Repo, k.PR, k.Head)
		}
		seen[k] = struct{}{}
	}
	slices.SortFunc(file.Cases, func(a, b legacyCase) int { return a.key().compare(b.key()) })
	return file.Cases, nil
}

func (c *legacyCase) key() caseKey { return caseKey{c.Repo, c.PR, c.Head} }

func (c *legacyCase) normalise() error {
	c.Repo = strings.ToLower(c.Repo)
	c.Head = strings.ToLower(c.Head)
	switch {
	case !validRepoShape(c.Repo):
		return errors.New("repo must be owner/name")
	case c.PR == 0 || c.PR > maxLegacyPRNumber:
		return fmt.Errorf("pr must be between 1 and %d", maxLegacyPRNumber)
	case !validFullSHA(c.Head):
		return errors.New("head must be a full 40-character hex SHA")
	case len(c.Note) > maxLegacyNoteBytes:
		return fmt.Errorf("note is over %d bytes", maxLegacyNoteBytes)
	}
	if _, ok := readiness.ParseClass(c.Expect); !ok {
		return fmt.Errorf("expect must be one of %v", readiness.Classes())
	}
	return nil
}

func validRepoShape(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || len(owner) > maxRepoOwnerBytes || len(name) > maxRepoNameBytes || name == "." || name == ".." {
		return false
	}
	return !strings.HasPrefix(owner, "-") && !strings.HasSuffix(owner, "-") &&
		!strings.ContainsFunc(owner, func(r rune) bool { return !isLowerAlnum(r) && r != '-' }) &&
		!strings.ContainsFunc(name, func(r rune) bool { return !isLowerAlnum(r) && r != '-' && r != '_' && r != '.' })
}

func isLowerAlnum(r rune) bool { return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' }

func validFullSHA(s string) bool {
	return len(s) == fullSHALength && !strings.ContainsFunc(s, func(r rune) bool { return !isLowerAlnum(r) || r > 'f' && r <= 'z' })
}

// nativeClasses folds the node's decisions into one class set per head: every class of the newest decision, plus eligible when any retained one was.
func nativeClasses(rows []nativeDecision) (map[caseKey][]readiness.Class, error) {
	type stamped struct {
		d  nativeDecision
		at time.Time
	}
	byKey := make(map[caseKey][]stamped)
	for _, d := range rows {
		at, err := time.Parse(time.RFC3339Nano, d.EvaluatedAt)
		if err != nil {
			return nil, fmt.Errorf("the node sent a decision with an unreadable time: %w", err)
		}
		k := caseKey{strings.ToLower(d.Repository), d.PR, strings.ToLower(d.HeadSHA)}
		byKey[k] = append(byKey[k], stamped{d, at})
	}
	out := make(map[caseKey][]readiness.Class, len(byKey))
	for k, list := range byKey {
		newest := slices.MaxFunc(list, func(a, b stamped) int { return a.at.Compare(b.at) })
		classes := readiness.ClassesOf(newest.d.Eligible, newest.d.Holds)
		everEligible := slices.ContainsFunc(list, func(s stamped) bool { return s.d.Eligible && len(s.d.Holds) == 0 })
		if everEligible && !slices.Contains(classes, readiness.ClassEligible) {
			classes = append([]readiness.Class{readiness.ClassEligible}, classes...)
		}
		out[k] = classes
	}
	return out, nil
}

// compareCases matches legacy cases with native class sets; a legacy case agrees when its class is one the native decision holds or is.
func compareCases(legacy []legacyCase, native map[caseKey][]readiness.Class) compareReport {
	rows := make([]compareRow, 0, len(legacy)+len(native))
	listed := make(map[caseKey]struct{}, len(legacy))
	var sum compareSummary
	for _, c := range legacy {
		k := c.key()
		listed[k] = struct{}{}
		row := compareRow{Repository: k.Repo, PR: k.PR, HeadSHA: k.Head, Legacy: c.Expect}
		classes, ok := native[k]
		switch {
		case !ok:
			row.Outcome = outcomeLegacyOnly
			sum.LegacyOnly++
		case slices.Contains(classes, readiness.Class(c.Expect)):
			row.Native, row.Outcome = classStrings(classes), outcomeAgree
			sum.Agree++
		default:
			row.Native, row.Outcome = classStrings(classes), outcomeDisagree
			sum.Disagree++
		}
		rows = append(rows, row)
	}
	for k, classes := range native {
		if _, ok := listed[k]; ok {
			continue
		}
		rows = append(rows, compareRow{Repository: k.Repo, PR: k.PR, HeadSHA: k.Head, Native: classStrings(classes), Outcome: outcomeNativeOnly})
		sum.NativeOnly++
	}
	slices.SortFunc(rows, func(a, b compareRow) int {
		return caseKey{a.Repository, a.PR, a.HeadSHA}.compare(caseKey{b.Repository, b.PR, b.HeadSHA})
	})
	return compareReport{Agreed: sum.Disagree == 0 && sum.LegacyOnly == 0, Summary: sum, Cases: rows}
}

func classStrings(classes []readiness.Class) []string {
	out := make([]string, len(classes))
	for i, c := range classes {
		out[i] = string(c)
	}
	return out
}

func writeCompareJSON(w io.Writer, r compareReport) error {
	if r.Cases == nil {
		r.Cases = []compareRow{}
	}
	data, err := json.Marshal(r, json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

func writeCompareTable(w io.Writer, r compareReport) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "OUTCOME\tREPOSITORY\tPR\tHEAD\tLEGACY\tNATIVE")
	for _, c := range r.Cases {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\n", c.Outcome, c.Repository, c.PR, c.HeadSHA, dashIfEmpty(c.Legacy), dashIfEmpty(strings.Join(c.Native, ",")))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\nagree %d, disagree %d, native-only %d, legacy-only %d\n",
		r.Summary.Agree, r.Summary.Disagree, r.Summary.NativeOnly, r.Summary.LegacyOnly)
	return err
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
