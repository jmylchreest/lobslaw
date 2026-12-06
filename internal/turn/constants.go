package turn

import pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"

const (
	ProvenanceUnknown = pb.ConnectorProvenance_CONNECTOR_PROVENANCE_UNSPECIFIED
	ProvenanceClean   = pb.ConnectorProvenance_CONNECTOR_PROVENANCE_CLEAN
	ProvenanceDerived = pb.ConnectorProvenance_CONNECTOR_PROVENANCE_DERIVED
)

// Work limits bound repeated handoffs; overflow becomes a deny-all ceiling.
const (
	MaxWorkCeilings      = 64
	MaxCeilingEntries    = 128
	MaxCeilingEntryBytes = 128
)
