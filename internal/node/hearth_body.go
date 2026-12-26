package node

import (
	"strings"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
)

// hearthJobBody also handles jobs queued before the inbox budget was applied.
// The validated instruction (up to 12000 bytes) always fits. Only excerpt
// the optional material, keeping its provenance and both delimiters intact.
func hearthJobBody(in hearth.JobInput) string {
	if in.Context == "" {
		return in.Outcome
	}
	wrap := func(material string) string {
		return in.Outcome + "\n\n" + promptgen.WrapContext([]promptgen.ContextBlock{{Source: "job-material", Trust: promptgen.TrustUntrusted, Content: material}})
	}
	body := wrap(in.Context)
	if len(body) <= memory.MaxInboxBody {
		return body
	}
	// Escaping a delimiter can expand the material. Measure in escaped bytes.
	const marker = "\n[Job material truncated.]"
	material := promptgen.NeutraliseDelimiters(in.Context)
	limit := len(material) - (len(body) - memory.MaxInboxBody) - len(marker)
	return wrap(strings.ToValidUTF8(material[:max(0, limit)], "") + marker)
}
