package memory

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"unsafe"

	"google.golang.org/protobuf/encoding/protowire"
)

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

// errPackedFloat32Length matches proto.Unmarshal's refusal of a partial packed float value.
var errPackedFloat32Length = errors.New("packed float32 field length is not a multiple of 4")

// nativeLittleEndian holds on every GOARCH lobslaw ships; elsewhere the portable decode runs.
var nativeLittleEndian = binary.NativeEndian.Uint16([]byte{1, 0}) == 1

// appendPackedFloat32 appends a packed float field, growing dst once and decoding in place.
func appendPackedFloat32(dst []float32, b []byte) ([]float32, error) {
	if len(b)%protobufFloat32Bytes != 0 {
		return dst, errPackedFloat32Length
	}
	n := len(dst)
	dst = slices.Grow(dst, len(b)/protobufFloat32Bytes)[:n+len(b)/protobufFloat32Bytes]
	if nativeLittleEndian {
		copyFloat32LE(dst[n:], b)
	} else {
		decodeFloat32LE(dst[n:], b)
	}
	return dst, nil
}

// copyFloat32LE byte-copies little-endian b into out: little-endian hosts only, any alignment.
func copyFloat32LE(out []float32, b []byte) {
	copy(unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(out))), len(out)*protobufFloat32Bytes), b)
}

// decodeFloat32LE fills out from little-endian b value by value, on any host.
func decodeFloat32LE(out []float32, b []byte) {
	b = b[:len(out)*protobufFloat32Bytes]
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*protobufFloat32Bytes : (i+1)*protobufFloat32Bytes]))
	}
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
