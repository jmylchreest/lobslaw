package mailbox

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-msgauth/authres"
)

// ErrNotAuthenticated reports mail whose sender the operator's receiving server did not vouch for.
var ErrNotAuthenticated = errors.New("mailbox: sender not authenticated")

const (
	// MaxMessageAge is how old a domain-authenticated message's Date may be.
	MaxMessageAge = 3 * 24 * time.Hour
	// maxClockSkew is how far ahead of now a message's Date may be.
	maxClockSkew = time.Hour
)

// Authenticate accepts a sender only on evidence for the exact mailbox, from the topmost Authentication-Results header, written by a trusted server: its own smtp.auth for that address, or, for a domain the operator declared binds each account to its own address, a DMARC pass or an aligned SPF or DKIM pass, and then only if own is in To or Cc and the Date is within MaxMessageAge of now.
func Authenticate(h Header, trustedServers, bindingDomains []string, own string, now time.Time) error {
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
	for _, r := range results {
		// The receiving server logged this account in to send it: proof of the mailbox, not just the domain.
		if a, ok := r.(*authres.AuthResult); ok && a.Value == authres.ResultPass && strings.EqualFold(strings.TrimSpace(a.Auth), h.From) {
			return nil
		}
	}
	domain := domainOf(h.From)
	if domain == "" {
		return fmt.Errorf("%w: sender has no domain", ErrNotAuthenticated)
	}
	// A domain pass proves the domain sent it; only where the domain binds accounts to their own address does that name the mailbox.
	if !slices.ContainsFunc(bindingDomains, func(d string) bool { return strings.EqualFold(strings.TrimSpace(d), domain) }) {
		return fmt.Errorf("%w: no smtp.auth for this address, and %s is not in trusted_sender_domains", ErrNotAuthenticated, domain)
	}
	if domainPass(results, domain) {
		return checkAddressed(h, own, now)
	}
	return fmt.Errorf("%w: no DMARC pass, and no SPF or DKIM pass aligned with %s", ErrNotAuthenticated, domain)
}

// checkAddressed refuses a domain-signed message that was not sent to own or is not recent, since a replay keeps its signature.
func checkAddressed(h Header, own string, now time.Time) error {
	if h.RepeatedAddressing {
		return fmt.Errorf("%w: domain evidence needs one To, Cc and Date header each", ErrNotAuthenticated)
	}
	if own == "" || !slices.Contains(h.Recipients, strings.ToLower(strings.TrimSpace(own))) {
		return fmt.Errorf("%w: domain evidence needs this mailbox in To or Cc", ErrNotAuthenticated)
	}
	if h.Date.IsZero() {
		return fmt.Errorf("%w: domain evidence needs a readable Date header", ErrNotAuthenticated)
	}
	if age := now.Sub(h.Date); age > MaxMessageAge || age < -maxClockSkew {
		return fmt.Errorf("%w: Date is outside the accepted window", ErrNotAuthenticated)
	}
	return nil
}

// domainPass reports a DMARC pass for domain, or an SPF or DKIM pass aligned with it.
func domainPass(results []authres.Result, domain string) bool {
	for _, r := range results {
		switch r := r.(type) {
		case *authres.DMARCResult:
			if r.Value == authres.ResultPass && strings.EqualFold(strings.TrimSpace(r.From), domain) {
				return true
			}
		case *authres.DKIMResult:
			if r.Value == authres.ResultPass && aligned(r.Domain, domain) {
				return true
			}
		case *authres.SPFResult:
			if r.Value == authres.ResultPass && aligned(domainOf(r.From), domain) {
				return true
			}
		}
	}
	return false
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
	if _, domain, ok := strings.CutLast(address, "@"); ok {
		address = domain
	}
	return strings.ToLower(address)
}
