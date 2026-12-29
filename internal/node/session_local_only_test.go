package node

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestSessionTranscriptAdapterRestoresLocalOnly(t *testing.T) {
	t.Parallel()
	_, store := summaryAdapterFixture(t, &pb.SessionRecord{Id: "rest:sticky", Channel: "rest", ChannelId: "sticky", LocalOnly: true, FirstSeq: 1, NextSeq: 1})
	adapter := &sessionStoreAdapter{inner: memory.NewSessionService(nil, store, memory.SessionConfig{})}
	transcript, err := adapter.LoadTranscript(t.Context(), gateway.SessionRef{Channel: "rest", ChannelID: "sticky"})
	if err != nil || !transcript.LocalOnly {
		t.Fatalf("adapter dropped local-only: %+v %v", transcript, err)
	}
}
