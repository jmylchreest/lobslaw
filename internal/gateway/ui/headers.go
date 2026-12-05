package ui

import "net/http"

// contentSecurityPolicy allows only what the console loads: its own scripts, styles, fonts and
// workers, plus data: and blob: images for the notification mascot and upload previews.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; " +
	"img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; worker-src 'self'; " +
	"manifest-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// securityHeaders go on every response. Referrer-Policy is same-origin, not no-referrer, because
// no-referrer makes browsers send Origin: null on same-origin POSTs and fail the CSRF check.
var securityHeaders = [...][2]string{
	{"Content-Security-Policy", contentSecurityPolicy},
	{"X-Content-Type-Options", "nosniff"},
	{"X-Frame-Options", "DENY"},
	{"Referrer-Policy", "same-origin"},
	{"Permissions-Policy", "camera=(), microphone=(), geolocation=()"},
}

// WithSecurityHeaders sets the console's security headers before next runs, so a handler with
// stricter needs, such as an OAuth callback page, can still replace them.
func WithSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, header := range securityHeaders {
			w.Header().Set(header[0], header[1])
		}
		next.ServeHTTP(w, r)
	})
}
