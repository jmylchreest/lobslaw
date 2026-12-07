package gateway

import "strings"

// rejectsUnknownUsers recognises reserved rejection words in the default scope setting.
func rejectsUnknownUsers(scope string) bool {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "denied", "deny", "none", "reject":
		return true
	default:
		return false
	}
}
