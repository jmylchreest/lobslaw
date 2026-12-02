package types

// ReportReference selects an exact, stored Hearth report for a chat turn.
type ReportReference struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// Equal reports whether two optional references select the same report version.
func (r *ReportReference) Equal(other *ReportReference) bool {
	if r == nil || other == nil {
		return r == other
	}
	return *r == *other
}
