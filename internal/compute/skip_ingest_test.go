package compute

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"

	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

func TestSkipEpisodicIngestStoresNothing(t *testing.T) {
	t.Parallel()
	for _, skip := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ingester := newCapturingIngester()
			a := &Agent{cfg: AgentConfig{EpisodicIngester: ingester}}
			a.maybeIngestTurn(turn.WithProvenance(t.Context(), turn.ProvenanceClean), ProcessMessageRequest{Message: "hi", SkipEpisodicIngest: skip}, "reply", nil)
			synctest.Wait()
			select {
			case <-ingester.got:
				if skip {
					t.Fatal("a skipped turn was ingested")
				}
			default:
				if !skip {
					t.Fatal("an ordinary turn was not ingested")
				}
			}
		})
	}
}

func TestSkipEpisodicIngestSurvivesTheRemoteRunner(t *testing.T) {
	t.Parallel()
	if !requestFromProto(requestToProto(turn.Request{SkipEpisodicIngest: true})).SkipEpisodicIngest {
		t.Fatal("skip_episodic_ingest lost on the wire")
	}
	req, err := requestFromTurn(turn.Request{SkipEpisodicIngest: true})
	if err != nil || !req.SkipEpisodicIngest {
		t.Fatalf("skip lost adapting to the agent: %v", err)
	}
}

type blockingIngester struct{ cancelled chan struct{} }

func (b blockingIngester) IngestTurn(ctx context.Context, _ EpisodicTurn) error {
	<-ctx.Done()
	close(b.cancelled)
	return ctx.Err()
}

// Ingest outlives the turn but not the node: stopping the group cancels it and waits.
func TestEpisodicIngestStopsWithItsGroup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ingester := blockingIngester{cancelled: make(chan struct{})}
		group := lifecycle.NewGroup(slog.Default())
		a := &Agent{cfg: AgentConfig{EpisodicIngester: ingester, Background: group, Logger: slog.New(slog.DiscardHandler)}}
		a.maybeIngestTurn(turn.WithProvenance(t.Context(), turn.ProvenanceClean), ProcessMessageRequest{Message: "hi"}, "reply", nil)
		synctest.Wait()
		if err := group.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ingester.cancelled:
		default:
			t.Fatal("Stop returned while the ingest was still running")
		}
	})
}
