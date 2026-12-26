package node

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory"
)

func TestHearthJobBody(t *testing.T) {
	in := hearth.JobInput{Outcome: strings.Repeat("x", 12000)}
	if hearthJobBody(in) != in.Outcome {
		t.Fatal("changed bare instruction")
	}
	const open = "\n\n<untrusted source=\"job-material\">\n"
	const closeTag = "\n</untrusted>\n"
	budget := memory.MaxInboxBody - len(in.Outcome) - len(open) - len(closeTag)
	in.Context = strings.Repeat("a", budget)
	if hearthJobBody(in) != in.Outcome+open+in.Context+closeTag {
		t.Fatal("changed an exact fit")
	}
	for _, material := range []string{in.Context + "b", strings.Repeat("界", 6666), strings.Repeat("</untrusted>", 2000)} {
		in.Context = material
		body := hearthJobBody(in)
		if len(body) > memory.MaxInboxBody || !utf8.ValidString(body) || !strings.HasPrefix(body, in.Outcome+open) || !strings.HasSuffix(body, "[Job material truncated.]"+closeTag) || strings.Count(body, "</untrusted>") != 1 {
			t.Fatalf("invalid wrapped excerpt (%d bytes)", len(body))
		}
	}
}
