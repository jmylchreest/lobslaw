package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithSecurityHeaders(t *testing.T) {
	t.Parallel()
	h := WithSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth" {
			w.Header().Set("Content-Security-Policy", "default-src 'none'")
		}
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/anything", nil))
	for _, header := range securityHeaders {
		if got := rec.Header().Get(header[0]); got != header[1] {
			t.Errorf("%s = %q, want %q", header[0], got, header[1])
		}
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"script-src 'self';", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, directive) {
			t.Errorf("CSP %q lacks %q", csp, directive)
		}
	}
	if strings.Contains(csp, "unsafe-") {
		t.Errorf("CSP %q allows unsafe sources", csp)
	}
	if got := rec.Header().Get("Referrer-Policy"); got == "no-referrer" {
		t.Error("no-referrer would send Origin: null on same-origin POSTs and fail the CSRF check")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/oauth", nil))
	if got := rec.Header().Get("Content-Security-Policy"); got != "default-src 'none'" {
		t.Errorf("a handler could not tighten the CSP: %q", got)
	}
}
