package github

import (
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/memory"
)

const (
	archiveHead   = "0123456789abcdef0123456789abcdef01234567"
	archiveTree   = "fedcba9876543210fedcba9876543210fedcba98"
	archiveCommit = `{"sha":"` + archiveHead + `","tree":{"sha":"` + archiveTree + `"}}`
	archiveURL    = "https://" + egress.GitHubArchiveHost + "/alice/repo/legacy.tar.gz/" + archiveHead + "?token=signed-secret"
)

type archiveTransport func(*http.Request) (*http.Response, error)

func (f archiveTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func archiveFixture(t *testing.T, transport archiveTransport) *Service {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	redirect, err := url.Parse(archiveURL)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(redirect, []*http.Cookie{{Name: "credential", Value: "cookie-secret", Path: "/"}})
	vault := &testCredentials{records: make(map[string]*memory.PlaintextCredential)}
	client := &http.Client{Transport: transport, Jar: jar}
	svc, err := New(Config{ClientID: "Iv1.test", Client: client, Credentials: vault})
	if err != nil {
		t.Fatal(err)
	}
	seed(aliceContext(t), t, vault, time.Now().Add(time.Hour))
	return svc
}

func archiveResponse(status int, location, body string) (*http.Response, error) {
	resp := &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
	if location != "" {
		resp.Header.Set("Location", location)
	}
	return resp, nil
}

func TestOpenCommitArchive(t *testing.T) {
	calls := 0
	svc := archiveFixture(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet || r.Header.Get("X-GitHub-Api-Version") != APIVersion {
			t.Error("missing GitHub API headers")
		}
		if r.URL.Host == "api.github.com" && r.Header.Get("Authorization") != "Bearer access-secret" {
			t.Error("API request missing credentials")
		}
		switch r.URL.Path {
		case "/repos/alice/repo/git/commits/" + archiveHead:
			return archiveResponse(http.StatusOK, "", archiveCommit)
		case "/repos/alice/repo/tarball/" + archiveHead:
			return archiveResponse(http.StatusFound, archiveURL, "")
		default:
			checkArchiveDownload(t, r)
			return archiveResponse(http.StatusOK, "", "archive bytes")
		}
	})
	body, tree, err := svc.OpenCommitArchive(aliceContext(t), "alice", "repo", strings.ToUpper(archiveHead))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	data, err := io.ReadAll(body)
	if err != nil || string(data) != "archive bytes" || tree != archiveTree || calls != 3 {
		t.Fatalf("body=%q tree=%s calls=%d error=%v", data, tree, calls, err)
	}
}

func checkArchiveDownload(t *testing.T, r *http.Request) {
	t.Helper()
	if r.URL.String() != archiveURL || r.Header.Get("Accept-Encoding") != "identity" {
		t.Error("unexpected archive download request")
	}
	for _, key := range []string{"Authorization", "Cookie", "Referer"} {
		if r.Header.Get(key) != "" {
			t.Errorf("sent %s to archive host", key)
		}
	}
}

func TestRejectArchiveRedirects(t *testing.T) {
	for _, tc := range []struct {
		label, location string
		downloads       int
	}{
		{"unlisted", "https://evil.example/?token=signed-secret", 0},
		{"subdomain", "https://codeload.github.com.evil.example/archive", 0},
		{"api-relative", "/path?token=signed-secret", 0},
		{"plaintext", "http://codeload.github.com/archive", 0},
		{"port", "https://codeload.github.com:8443/archive", 0},
		{"userinfo", "https://user:pass@codeload.github.com/archive", 0},
		{"second-redirect", archiveURL, 1},
	} {
		t.Run(tc.label, func(t *testing.T) {
			downloads := 0
			svc := archiveFixture(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/repos/alice/repo/git/commits/" + archiveHead:
					return archiveResponse(http.StatusOK, "", archiveCommit)
				case "/repos/alice/repo/tarball/" + archiveHead:
					return archiveResponse(http.StatusFound, tc.location, "")
				default:
					downloads++
					checkArchiveDownload(t, r)
					return archiveResponse(http.StatusFound, "https://evil.example/", "")
				}
			})
			body, _, err := svc.OpenCommitArchive(aliceContext(t), "alice", "repo", archiveHead)
			if body != nil || err == nil || strings.Contains(err.Error(), "signed-secret") || downloads != tc.downloads {
				t.Fatalf("error=%v downloads=%d want=%d", err, downloads, tc.downloads)
			}
		})
	}
}

func TestArchiveRequiresMatchingCommitMetadata(t *testing.T) {
	for _, metadata := range []string{
		strings.Replace(archiveCommit, archiveHead, archiveTree, 1),
		fmt.Sprintf(`{"sha":%q,"tree":{"sha":"short"}}`, archiveHead),
	} {
		svc := archiveFixture(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/repos/alice/repo/git/commits/"+archiveHead {
				t.Fatalf("unexpected archive request: %s", r.URL.Path)
			}
			return archiveResponse(http.StatusOK, "", metadata)
		})
		if _, _, err := svc.OpenCommitArchive(aliceContext(t), "alice", "repo", "main"); err == nil {
			t.Fatal("accepted a non-SHA ref")
		}
		if _, _, err := svc.OpenCommitArchive(aliceContext(t), "alice", "repo", archiveHead); err == nil || !strings.Contains(err.Error(), "metadata did not match") {
			t.Fatalf("metadata verification error: %v", err)
		}
	}
}
