package turn

import (
	"fmt"
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestWorkAudienceOriginMerge(t *testing.T) {
	t.Parallel()
	for _, saved := range []*bool{nil, new(false), new(true)} {
		name := "unknown"
		if saved != nil {
			name = fmt.Sprint(*saved)
		}
		for _, sharedOrigin := range []bool{true, false} {
			t.Run(fmt.Sprintf("saved=%s/origin=%v", name, sharedOrigin), func(t *testing.T) {
				t.Parallel()
				cont, err := DecodeContinuation(&pb.Continuation{SharedConversation: saved}, BudgetCaps{})
				if err != nil {
					t.Fatal(err)
				}
				cont.RestoreAudience(sharedOrigin)
				want := sharedOrigin || (saved != nil && *saved)
				if cont.Request.SharedConversation != want {
					t.Fatalf("shared=%v, want %v", cont.Request.SharedConversation, want)
				}
				cont.RestoreAudience(false)
				if cont.Request.SharedConversation != want {
					t.Fatal("a second private origin weakened a shared restriction")
				}
			})
		}
	}
}
