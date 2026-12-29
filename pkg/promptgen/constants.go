package promptgen

// FragmentRenderStartMarker and FragmentRenderEndMarker delimit anecdotal background context.
const (
	FragmentRenderStartMarker = "<!-- soul-fragments -->"
	FragmentRenderEndMarker   = "<!-- /soul-fragments -->"
)

// MaxFragments bounds anecdotal context even when baseline or replicated state bypasses tuning.
const MaxFragments = 20

// MaxFragmentLength caps each cleaned fragment in bytes to bound its system-prompt footprint.
const MaxFragmentLength = 200
