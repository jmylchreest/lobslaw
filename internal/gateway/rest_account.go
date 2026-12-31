package gateway

import (
	"net/http"
	"net/url"
)

// accountHeader names the account whose page sent a request.
const accountHeader = "X-Hob-Account"

// accountBoundary refuses a page left open since another account signed in.
// Tabs share one cookie, so only the page can say whose it is.
func (s *Server) accountBoundary(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent := r.Header.Get(accountHeader)
		if sent == "" {
			next.ServeHTTP(w, r)
			return
		}
		account, err := url.PathUnescape(sent)
		// A request with no valid sign-in is left for its route to refuse.
		authn, authErr := s.authenticateRequest(r)
		if err != nil || authErr == nil && authn.Claims.UserID != account {
			s.jsonErr(w, http.StatusPreconditionFailed, "another account is signed in here now")
			return
		}
		next.ServeHTTP(w, r)
	})
}
