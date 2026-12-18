package types

// MaxTaskApprovalListLimit bounds owner-facing task approval pages.
const MaxTaskApprovalListLimit int32 = 100

// MaxTaskApprovalResponseBytes allows one active run and three bounded retry histories.
const MaxTaskApprovalResponseBytes = 10 << 20
