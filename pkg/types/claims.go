package types

import (
	"slices"
	"time"
)

// AnonymousUserID is the user id given to unauthenticated requests; no real principal may use it.
const AnonymousUserID = "anon"

// AnonymousPromptOwner distinguishes anonymous prompts from ambiguous legacy user ids.
const AnonymousPromptOwner = "anonymous:\x00"

// Claims is the validated JWT payload. The raw token is discarded
// at validation time and never held here.
//
// Scope is a routing and audit-attribution label, not a
// confidentiality boundary.
type Claims struct {
	UserID    string    `json:"sub"`
	Roles     []string  `json:"roles,omitempty"`
	ExpiresAt time.Time `json:"exp"`
	IssuedAt  time.Time `json:"iat"`
	Issuer    string    `json:"iss"`
	Audience  string    `json:"aud,omitempty"`
	Scope     string    `json:"scope,omitempty"`
}

// PromptOwner returns a prompt owner without allowing a principal to claim the marker.
func (c *Claims) PromptOwner() string {
	if c == nil || c.UserID == AnonymousPromptOwner {
		return ""
	}
	if c.UserID == AnonymousUserID {
		return AnonymousPromptOwner
	}
	return c.UserID
}

// HasRole reports whether the token carries the named role. Roles
// are compared exactly — there is no hierarchy or wildcard.
func (c *Claims) HasRole(role string) bool {
	return slices.Contains(c.Roles, role)
}
