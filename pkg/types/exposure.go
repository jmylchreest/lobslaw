package types

// ExposedActions narrows authority after a turn reads untrusted content.
type ExposedActions string

// IsValid accepts an omitted setting so older bot records retain the approval default.
func (p ExposedActions) IsValid() bool {
	switch p {
	case "", ExposedActionsApprove, ExposedActionsDeny, ExposedActionsOff:
		return true
	}
	return false
}
