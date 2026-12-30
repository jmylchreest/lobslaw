package compute

const (
	routingFloorCapability        = "lobslaw-routing-floor"
	routingFloorCapabilityVersion = "1"
	// MaxProviderJSONBytes caps text responses while allowing large embedding batches.
	MaxProviderJSONBytes int64 = 16 << 20
	// MaxProviderMediaBytes allows inline generated media without unlimited buffering.
	MaxProviderMediaBytes int64 = 128 << 20
)

const (
	githubApprovalPreviewBytes = 4096
	flaggedWorkReason          = "delegated work matched promptguard; writes and execution require per-call approval"
	exposedActionsReason       = "this turn read untrusted content"
	turnExposureAction         = "tool:exposed_turn"
	turnExposureReason         = "this turn holds private data and read untrusted content"
	irreversibleMCPReason      = "Irreversible tool; only a policy rule naming it exactly runs it without asking"
)
