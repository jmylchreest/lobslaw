package memory

import "google.golang.org/protobuf/encoding/protowire"

// Timestamp field numbers, fixed by google/protobuf/timestamp.proto.
const (
	timestampFieldSeconds = 1
	timestampFieldNanos   = 2
)

// wireField is one protobuf field read in place by the scans that decode
// only what they need: the value is a view into the input, never a copy.
type wireField struct {
	num     protowire.Number
	typ     protowire.Type
	bytes   []byte
	varint  uint64
	fixed32 uint32
	rest    []byte
}

// is reports whether the field is num with wire type typ, so a mistyped field is skipped rather than misread.
func (f wireField) is(num protowire.Number, typ protowire.Type) bool {
	return f.num == num && f.typ == typ
}

// nextWireField decodes the field at the head of b, skipping any value
// type the scans never read.
func nextWireField(b []byte) (wireField, error) {
	num, typ, n := protowire.ConsumeTag(b)
	if n < 0 {
		return wireField{}, protowire.ParseError(n)
	}
	b = b[n:]
	f := wireField{num: num, typ: typ}
	switch typ {
	case protowire.BytesType:
		f.bytes, n = protowire.ConsumeBytes(b)
	case protowire.VarintType:
		f.varint, n = protowire.ConsumeVarint(b)
	case protowire.Fixed32Type:
		f.fixed32, n = protowire.ConsumeFixed32(b)
	default:
		n = protowire.ConsumeFieldValue(num, typ, b)
	}
	if n < 0 {
		return wireField{}, protowire.ParseError(n)
	}
	f.rest = b[n:]
	return f, nil
}

// decodeTimestamp reads a google.protobuf.Timestamp without allocating one.
func decodeTimestamp(b []byte) (seconds, nanos int64, err error) {
	for len(b) > 0 {
		f, err := nextWireField(b)
		if err != nil {
			return 0, 0, err
		}
		b = f.rest
		switch {
		case f.is(timestampFieldSeconds, protowire.VarintType):
			seconds = int64(f.varint)
		case f.is(timestampFieldNanos, protowire.VarintType):
			nanos = int64(int32(f.varint))
		}
	}
	return seconds, nanos, nil
}
