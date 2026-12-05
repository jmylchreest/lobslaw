package compute

const (
	// MaxProviderJSONBytes caps text responses while allowing large embedding batches.
	MaxProviderJSONBytes int64 = 16 << 20
	// MaxProviderMediaBytes allows inline generated media without unlimited buffering.
	MaxProviderMediaBytes int64 = 128 << 20
)
