package mailbox

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/emersion/go-msgauth/authres"
)

// ErrNotAuthenticated reports mail whose sender the operator's receiving server did not vouch for.
var ErrNotAuthenticated = errors.New("mailbox: sender not authenticated")

// Authenticate accepts mail only on the topmost Authentication-Results header, written by a trusted server: a DMARC pass, or an SPF or DKIM pass aligned with the From domain.
func Authenticate(h Header, trustedServers []string) error {
	if len(h.AuthResults) == 0 {
		return fmt.Errorf("%w: no Authentication-Results header", ErrNotAuthenticated)
	}
	// Only the receiving server's own header counts: anything below it came with the message and could be forged.
	server, results, err := authres.Parse(h.AuthResults[0])
	if err != nil {
		return fmt.Errorf("%w: unreadable Authentication-Results: %w", ErrNotAuthenticated, err)
	}
	if !TrustedServer(server, trustedServers) {
		return fmt.Errorf("%w: topmost Authentication-Results is from %q, not a trusted server", ErrNotAuthenticated, server)
	}
	domain := domainOf(h.From)
	if domain == "" {
		return fmt.Errorf("%w: sender has no domain", ErrNotAuthenticated)
	}
	for _, r := range results {
		switch r := r.(type) {
		case *authres.DMARCResult:
			if r.Value == authres.ResultPass && strings.EqualFold(strings.TrimSpace(r.From), domain) {
				return nil
			}
		case *authres.DKIMResult:
			if r.Value == authres.ResultPass && aligned(r.Domain, domain) {
				return nil
			}
		case *authres.SPFResult:
			if r.Value == authres.ResultPass && aligned(domainOf(r.From), domain) {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: no DMARC pass, and no SPF or DKIM pass aligned with %s", ErrNotAuthenticated, domain)
}

// TrustedServer reports whether server matches an entry of trusted: exactly, or under a "*." wildcard.
func TrustedServer(server string, trusted []string) bool {
	server = strings.ToLower(strings.TrimSpace(server))
	if server == "" {
		return false
	}
	return slices.ContainsFunc(trusted, func(t string) bool {
		t = strings.ToLower(strings.TrimSpace(t))
		if suffix, ok := strings.CutPrefix(t, "*."); ok {
			return strings.HasSuffix(server, "."+suffix)
		}
		return server == t
	})
}

// aligned reports whether an authenticated domain shares the From domain, or one is a subdomain of the other.
func aligned(authenticated, from string) bool {
	a := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(authenticated), "."))
	f := strings.ToLower(strings.TrimSuffix(from, "."))
	if a == "" || !strings.Contains(a, ".") {
		return false
	}
	return a == f || strings.HasSuffix(f, "."+a) || strings.HasSuffix(a, "."+f)
}

// domainOf returns the domain of an address, or of a bare domain, lower-cased.
func domainOf(address string) string {
	address = strings.Trim(strings.TrimSpace(address), "<>")
	if i := strings.LastIndexByte(address, '@'); i >= 0 {
		address = address[i+1:]
	}
	return strings.ToLower(address)
}
