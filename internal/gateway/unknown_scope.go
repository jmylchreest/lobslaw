package gateway

import "strings"

// channelUserScope keeps empty mappings closed and applies rejection words only to fallbacks.
func channelUserScope(scope string, mapped bool, fallback string) (string, bool) {
	if !mapped {
		if rejectsUnknownUsers(fallback) {
			return "", false
		}
		scope = fallback
	}
	if strings.TrimSpace(scope) == "" {
		return "", false
	}
	return scope, true
}

// rejectsUnknownUsers recognises reserved rejection words in the default scope setting.
// Blank scopes also reject unknown users, matching the documented strict mode.
func rejectsUnknownUsers(scope string) bool {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "", "denied", "deny", "none", "reject":
		return true
	default:
		return false
	}
}
