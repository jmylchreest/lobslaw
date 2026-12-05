package turn

// RestoreSharedConversation fails closed unless persisted state or a trusted origin proves private.
func RestoreSharedConversation(saved *bool, privateOrigin bool) bool {
	if saved != nil {
		return *saved
	}
	return !privateOrigin
}
