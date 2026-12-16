package gateway

import (
	"testing"
	"testing/synctest"
	"time"
)

func newDedupHandler() *TelegramHandler {
	return &TelegramHandler{seenUpdate: make(map[int64]time.Time)}
}

func TestTelegramFirstSeen_DuplicateWithinTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newDedupHandler()
		if !h.firstSeen(1) {
			t.Fatal("first delivery should be new")
		}
		time.Sleep(telegramUnknownUserDedupTTL - time.Second)
		if h.firstSeen(1) {
			t.Fatal("redelivery within the TTL should be a duplicate")
		}
	})
}

func TestTelegramFirstSeen_ExpiredIsNewWithoutSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newDedupHandler()
		h.firstSeen(1)
		time.Sleep(telegramUnknownUserDedupTTL / 2)
		h.firstSeen(2) // first call after start already swept; no sweep due yet
		time.Sleep(telegramUnknownUserDedupTTL/2 + time.Second)
		if !h.firstSeen(1) {
			t.Fatal("id older than the TTL should be treated as new")
		}
	})
}

func TestTelegramFirstSeen_SweepsOncePerWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newDedupHandler()
		h.firstSeen(-1) // sweeps an empty map and starts the window
		time.Sleep(telegramUnknownUserDedupTTL / 2)
		h.firstSeen(0)
		time.Sleep(telegramUnknownUserDedupTTL/2 + time.Second)
		h.firstSeen(-2) // window elapsed: sweep runs, id 0 is still live
		time.Sleep(telegramUnknownUserDedupTTL/2 + time.Second)
		for i := int64(1); i <= 100; i++ {
			h.firstSeen(i)
		}
		if _, ok := h.seenUpdate[0]; !ok {
			t.Fatal("expired entry reaped before the sweep interval elapsed")
		}
		time.Sleep(telegramUnknownUserDedupTTL / 2)
		h.firstSeen(1001)
		if _, ok := h.seenUpdate[0]; ok {
			t.Fatal("expired entry survived the sweep")
		}
		if _, ok := h.seenUpdate[-1]; ok {
			t.Fatal("older entry survived the sweep")
		}
	})
}

func BenchmarkTelegramFirstSeen(b *testing.B) {
	h := newDedupHandler()
	now := time.Now()
	for i := range int64(100_000) {
		h.seenUpdate[i] = now
	}
	h.lastSweep = now
	var id int64 = 1_000_000
	for b.Loop() {
		id++
		h.firstSeen(id)
		delete(h.seenUpdate, id)
	}
}
