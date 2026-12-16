package gateway

import (
	"strconv"
	"testing"
	"testing/synctest"
	"time"
)

func newSlackDedupHandler() *SlackHandler {
	return &SlackHandler{seen: make(map[string]time.Time)}
}

func TestSlackFirstSeen_DuplicateWithinTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSlackDedupHandler()
		if !h.firstSeen("a") {
			t.Fatal("first delivery should be new")
		}
		time.Sleep(slackDedupTTL - time.Second)
		if h.firstSeen("a") {
			t.Fatal("redelivery within the TTL should be a duplicate")
		}
	})
}

func TestSlackFirstSeen_ExpiredIsNewWithoutSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSlackDedupHandler()
		h.firstSeen("a")
		time.Sleep(slackDedupTTL / 2)
		h.firstSeen("b") // first call already swept; no sweep due yet
		time.Sleep(slackDedupTTL/2 + time.Second)
		if !h.firstSeen("a") {
			t.Fatal("key older than the TTL should be treated as new")
		}
	})
}

func TestSlackFirstSeen_SweepsOncePerWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSlackDedupHandler()
		h.firstSeen("x") // sweeps an empty map and starts the window
		time.Sleep(slackDedupTTL / 2)
		h.firstSeen("y")
		time.Sleep(slackDedupTTL/2 + time.Second)
		h.firstSeen("z") // window elapsed: sweep runs, y is still live
		time.Sleep(slackDedupTTL/2 + time.Second)
		for i := range 100 {
			h.firstSeen("k" + strconv.Itoa(i))
		}
		if _, ok := h.seen["y"]; !ok {
			t.Fatal("expired entry reaped before the sweep interval elapsed")
		}
		time.Sleep(slackDedupTTL / 2)
		h.firstSeen("last")
		if _, ok := h.seen["y"]; ok {
			t.Fatal("expired entry survived the sweep")
		}
		if _, ok := h.seen["x"]; ok {
			t.Fatal("older entry survived the sweep")
		}
	})
}

func BenchmarkSlackFirstSeen(b *testing.B) {
	h := newSlackDedupHandler()
	now := time.Now()
	for i := range 100_000 {
		h.seen["k"+strconv.Itoa(i)] = now
	}
	h.lastSweep = now
	i := 0
	for b.Loop() {
		i++
		key := "n" + strconv.Itoa(i)
		h.firstSeen(key)
		delete(h.seen, key)
	}
}
