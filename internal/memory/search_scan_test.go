package memory

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/identity"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// VectorScanEntry reads VectorRecord bytes by sharing its field numbers.
// A renumbered field decodes the wrong data rather than failing, so pin
// it: marshal a record, decode it as the view, compare.
func TestVectorScanEntryMatchesVectorRecordWireFormat(t *testing.T) {
	t.Parallel()
	rec := &lobslawv1.VectorRecord{
		Id:         "vec-1",
		Embedding:  []float32{0.25, -0.5, 0.75},
		Text:       "text the scan must never decode",
		Metadata:   map[string]string{"k": "v"},
		Scope:      "episodic",
		Retention:  lobslawv1.Retention_RETENTION_LONG_TERM,
		SourceIds:  []string{"src-1"},
		Owner:      "user:alice",
		Visibility: lobslawv1.Visibility_VISIBILITY_PRIVATE,
		Norm:       1.25,
	}
	raw, err := proto.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}

	var got lobslawv1.VectorScanEntry
	if err := scanUnmarshal.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode as view: %v", err)
	}

	if len(got.Embedding) != len(rec.Embedding) {
		t.Fatalf("embedding len = %d, want %d", len(got.Embedding), len(rec.Embedding))
	}
	for i := range rec.Embedding {
		if got.Embedding[i] != rec.Embedding[i] {
			t.Errorf("embedding[%d] = %v, want %v", i, got.Embedding[i], rec.Embedding[i])
		}
	}
	if got.Scope != rec.Scope {
		t.Errorf("scope = %q, want %q", got.Scope, rec.Scope)
	}
	if got.Retention != rec.Retention {
		t.Errorf("retention = %v, want %v", got.Retention, rec.Retention)
	}
	if got.Owner != rec.Owner {
		t.Errorf("owner = %q, want %q", got.Owner, rec.Owner)
	}
	if got.Visibility != rec.Visibility {
		t.Errorf("visibility = %v, want %v", got.Visibility, rec.Visibility)
	}
	if got.Norm != rec.Norm {
		t.Errorf("norm = %v, want %v", got.Norm, rec.Norm)
	}

	// The point of the view: skipped fields cost nothing to carry.
	if n := len(got.ProtoReflect().GetUnknown()); n != 0 {
		t.Errorf("view retained %d bytes of unknown fields; DiscardUnknown not applied", n)
	}
}

// The scan reads every record proto.Unmarshal accepts exactly as proto does, into any entry.
func FuzzScanEntryDecode(f *testing.F) {
	rng := rand.New(rand.NewSource(1))
	for _, rec := range []*lobslawv1.VectorRecord{
		{},
		{
			Embedding: randVec(rng, 7), Text: "skipped", Scope: "episodic", Owner: "user:alice",
			SessionRef: "slack:C0000000001", Retention: lobslawv1.Retention_RETENTION_LONG_TERM,
			Visibility: lobslawv1.Visibility_VISIBILITY_SHARED, Norm: 1.5,
		},
		{Embedding: randVec(rng, 384), Owner: strings.Repeat("o", 40), SessionRef: strings.Repeat("s", 40)},
	} {
		raw, err := proto.Marshal(rec)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(raw)
	}
	// Proto concatenates an unpacked value and a packed run of the same field.
	mixed := protowire.AppendTag(nil, fieldEmbedding, protowire.Fixed32Type)
	mixed = protowire.AppendFixed32(mixed, math.Float32bits(-2))
	mixed = protowire.AppendTag(mixed, fieldEmbedding, protowire.BytesType)
	f.Add(protowire.AppendBytes(mixed, binary.LittleEndian.AppendUint32(nil, math.Float32bits(0.5))))

	f.Fuzz(func(t *testing.T, raw []byte) {
		var want lobslawv1.VectorRecord
		if proto.Unmarshal(raw, &want) != nil {
			return
		}
		got := scanEntry{embedding: []float32{9}, scope: []byte("stale"), owner: []byte("stale"), sessionRef: []byte("stale"), norm: 9}
		if err := got.decode(raw); err != nil {
			t.Fatalf("decode refused a record proto accepts: %v", err)
		}
		if !slices.EqualFunc(got.embedding, want.Embedding, func(a, b float32) bool { return math.Float32bits(a) == math.Float32bits(b) }) {
			t.Errorf("embedding = %v, want %v", got.embedding, want.Embedding)
		}
		if string(got.scope) != want.Scope || string(got.owner) != want.Owner || string(got.sessionRef) != want.SessionRef {
			t.Errorf("scope/owner/session = %q/%q/%q, want %q/%q/%q", got.scope, got.owner, got.sessionRef, want.Scope, want.Owner, want.SessionRef)
		}
		if got.retention != want.Retention || got.visibility != want.Visibility || math.Float32bits(got.norm) != math.Float32bits(want.Norm) {
			t.Errorf("retention/visibility/norm = %v/%v/%v, want %v/%v/%v", got.retention, got.visibility, got.norm, want.Retention, want.Visibility, want.Norm)
		}
	})
}

// The byte-copy fast path and portable decode agree bit for bit, from any source alignment.
func TestFloat32DecodersAgree(t *testing.T) {
	t.Parallel()
	if !nativeLittleEndian {
		t.Skip("the byte copy runs only on a little-endian host")
	}
	buf := make([]byte, 1+4*1536)
	rand.New(rand.NewSource(1)).Read(buf)
	for _, offset := range []int{0, 1} {
		for _, n := range []int{0, 1, 7, 384, 1536} {
			src := buf[offset : offset+4*n]
			want, got := make([]float32, n), make([]float32, n)
			decodeFloat32LE(want, src)
			copyFloat32LE(got, src)
			if !slices.EqualFunc(got, want, func(a, b float32) bool { return math.Float32bits(a) == math.Float32bits(b) }) {
				t.Fatalf("offset %d, n %d: byte copy and portable decode disagree", offset, n)
			}
		}
	}
}

// A packed float field with a partial value is corrupt, and proto.Unmarshal refuses it too.
func TestScanEntryDecodeRefusesPartialFloat(t *testing.T) {
	t.Parallel()
	raw := protowire.AppendTag(nil, fieldEmbedding, protowire.BytesType)
	raw = protowire.AppendBytes(raw, []byte{0, 0, 128, 63, 0})
	var e scanEntry
	if err := e.decode(raw); !errors.Is(err, errPackedFloat32Length) {
		t.Fatalf("err = %v, want errPackedFloat32Length", err)
	}
	if proto.Unmarshal(raw, &lobslawv1.VectorRecord{}) == nil {
		t.Fatal("proto accepts the record; the scan should too")
	}
}

// Decoding into a reused entry allocates nothing, so scan cost tracks survivors, not the corpus.
func TestScanEntryDecodeDoesNotAllocate(t *testing.T) {
	raw, err := proto.Marshal(&lobslawv1.VectorRecord{
		Embedding: randVec(rand.New(rand.NewSource(1)), 384), Scope: "episodic",
		Owner: strings.Repeat("o", 40), SessionRef: strings.Repeat("s", 40),
	})
	if err != nil {
		t.Fatal(err)
	}
	var e scanEntry
	if allocs := testing.AllocsPerRun(100, func() { _ = e.decode(raw) }); allocs != 0 {
		t.Errorf("decode allocated %v times per record", allocs)
	}
}

// The scans decide on views of record bytes without copying them, however long the fields.
func TestAudienceAllowsBytes(t *testing.T) {
	long := identity.User(strings.Repeat("a", 40))
	conversation := "slack:" + strings.Repeat("C", 40)
	private, shared := lobslawv1.Visibility_VISIBILITY_PRIVATE, lobslawv1.Visibility_VISIBILITY_SHARED
	for _, tc := range []struct {
		name       string
		audience   Audience
		owner, ref string
		vis        lobslawv1.Visibility
		want       bool
	}{
		{"zero audience refuses even shared", Audience{}, long.String(), "", shared, false},
		{"everyone reads unowned", Everyone(), "", "", private, true},
		{"anyone reads shared", For(long), "user:bob", "", shared, true},
		{"owner reads own", For(long), long.String(), "", private, true},
		{"owner refused another's", For(long), "user:bob", "", private, false},
		{"unowned refused", For(long), "", "", private, false},
		{"bot reads its human's", ForWith(identity.User("bot"), long), long.String(), "", private, true},
		{"bot reads its own", ForWith(identity.User("bot"), long), "user:bot", "", private, true},
		{"bot refused a third party", ForWith(identity.User("bot"), long), "user:bob", "", private, false},
		{"conversation reads its own records", ForConversation(identity.User("bob"), conversation), "", conversation, private, true},
		{"conversation refused another's", ForConversation(identity.User("bob"), conversation), "", "slack:C1", private, false},
		{"conversation refused originless", ForConversation(identity.User("bob"), conversation), "", "", private, false},
		{"no conversation, no widening", For(long), "", conversation, private, false},
	} {
		owner, ref := []byte(tc.owner), []byte(tc.ref)
		if got := audienceAllows(tc.audience, owner, tc.vis, ref); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
		if allocs := testing.AllocsPerRun(10, func() { audienceAllows(tc.audience, owner, tc.vis, ref) }); allocs != 0 {
			t.Errorf("%s: allocated %v times", tc.name, allocs)
		}
	}
}

func TestTopK(t *testing.T) {
	t.Parallel()

	t.Run("keeps the highest scores", func(t *testing.T) {
		t.Parallel()
		top := newTopK(3)
		for _, c := range []struct {
			key   string
			score float32
		}{
			{"a", 0.1}, {"b", 0.9}, {"c", 0.5}, {"d", 0.95}, {"e", 0.2}, {"f", 0.7},
		} {
			top.push([]byte(c.key), c.score)
		}
		got := top.sorted()
		want := []string{"d", "b", "f"}
		if len(got) != len(want) {
			t.Fatalf("got %d candidates, want %d", len(got), len(want))
		}
		for i := range want {
			if got[i].key != want[i] {
				t.Errorf("position %d = %q, want %q", i, got[i].key, want[i])
			}
		}
	})

	t.Run("fewer pushes than limit", func(t *testing.T) {
		t.Parallel()
		top := newTopK(5)
		top.push([]byte("a"), 0.2)
		top.push([]byte("b"), 0.4)
		got := top.sorted()
		if len(got) != 2 || got[0].key != "b" {
			t.Fatalf("got %+v, want [b a]", got)
		}
	})

	t.Run("equal scores break on key for stable ordering", func(t *testing.T) {
		t.Parallel()
		top := newTopK(2)
		top.push([]byte("z"), 0.5)
		top.push([]byte("a"), 0.5)
		got := top.sorted()
		if got[0].key != "a" || got[1].key != "z" {
			t.Errorf("got [%s %s], want [a z]", got[0].key, got[1].key)
		}
	})

	t.Run("a huge limit allocates nothing up front and still keeps every record", func(t *testing.T) {
		t.Parallel()
		top := newTopK(math.MaxInt32)
		if c := cap(top.items); c > DefaultSearchLimit {
			t.Fatalf("initial capacity %d follows the requested limit", c)
		}
		for i := range 3 * DefaultSearchLimit {
			top.push([]byte(fmt.Sprint(i)), float32(i))
		}
		if got := top.sorted(); len(got) != 3*DefaultSearchLimit || got[0].score != float32(3*DefaultSearchLimit-1) {
			t.Fatalf("kept %d candidates, best %v", len(got), got[0])
		}
	})

	t.Run("NaN never displaces a real score", func(t *testing.T) {
		t.Parallel()
		top := newTopK(2)
		top.push([]byte("a"), 0.3)
		top.push([]byte("b"), 0.6)
		top.push([]byte("nan"), float32(math.NaN()))
		for _, c := range top.sorted() {
			if c.key == "nan" {
				t.Fatal("NaN candidate displaced a real score")
			}
		}
	})
}

// Records written before VectorRecord.norm existed carry zero, and must
// still score correctly from the computed fallback.
func TestVectorSearchNormFallback(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)

	put := func(id string, emb []float32, storedNorm float32) {
		raw, err := proto.Marshal(&lobslawv1.VectorRecord{
			Id: id, Embedding: emb, Norm: storedNorm,
			Visibility: lobslawv1.Visibility_VISIBILITY_SHARED,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Put(BucketVectorRecords, id, raw); err != nil {
			t.Fatal(err)
		}
	}
	// Identical vectors, one with the norm stored and one without.
	put("with-norm", []float32{3, 4, 0}, 5)
	put("without-norm", []float32{3, 4, 0}, 0)

	hits, err := vectorSearch(t.Context(), s, []float32{3, 4, 0}, 2, Everyone(), "",
		lobslawv1.Retention_RETENTION_UNSPECIFIED)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2", len(hits))
	}
	for _, h := range hits {
		if math.Abs(float64(h.Score())-1.0) > 1e-6 {
			t.Errorf("%s scored %v, want ~1.0", h.Record().Id, h.Score())
		}
	}
}

// The FSM computes norm so no producer can forget it.
func TestFSMApplyPutComputesVectorNorm(t *testing.T) {
	t.Parallel()
	_, fsm := newTestRaft(t)

	entry := &lobslawv1.LogEntry{
		Op: lobslawv1.LogOp_LOG_OP_PUT,
		Id: "vec-1",
		Payload: &lobslawv1.LogEntry_VectorRecord{
			VectorRecord: &lobslawv1.VectorRecord{
				Id:        "vec-1",
				Embedding: []float32{3, 4, 0},
			},
		},
	}
	if err := fsm.applyPut(entry); err != nil {
		t.Fatal(err)
	}

	raw, err := fsm.store.Get(BucketVectorRecords, "vec-1")
	if err != nil {
		t.Fatal(err)
	}
	var got lobslawv1.VectorRecord
	if err := proto.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if math.Abs(float64(got.Norm)-5.0) > 1e-6 {
		t.Errorf("stored norm = %v, want 5", got.Norm)
	}
}
