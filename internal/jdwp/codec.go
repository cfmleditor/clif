package jdwp

import (
	"encoding/binary"
	"fmt"
	"io"

	"github.com/cfmleditor/clif/internal/conv"
)

// appendBE appends a fixed-size value in big-endian order.
func appendBE(b []byte, v any) []byte {
	out, err := binary.Append(b, binary.BigEndian, v)
	if err != nil {
		panic(err) // only fixed-size values are passed
	}

	return out
}

type encoder struct {
	ids *IDSizes
	b   []byte
}

func (e *encoder) u8(v byte)    { e.b = append(e.b, v) }
func (e *encoder) i32(v int32)  { e.b = appendBE(e.b, v) }
func (e *encoder) u64(v uint64) { e.b = appendBE(e.b, v) }

func (e *encoder) str(s string) {
	e.i32(conv.Int32(len(s)))
	e.b = append(e.b, s...)
}

// id appends the low size bytes of v.
func (e *encoder) id(size int, v uint64) {
	var tmp [8]byte

	binary.BigEndian.PutUint64(tmp[:], v)

	size = min(max(size, 0), 8)
	e.b = append(e.b, tmp[8-size:]...)
}

func (e *encoder) obj(v ObjectID)            { e.id(e.ids.ObjectID, uint64(v)) }
func (e *encoder) refType(v ReferenceTypeID) { e.id(e.ids.ReferenceTypeID, uint64(v)) }
func (e *encoder) method(v MethodID)         { e.id(e.ids.MethodID, uint64(v)) }
func (e *encoder) field(v FieldID)           { e.id(e.ids.FieldID, uint64(v)) }
func (e *encoder) frame(v FrameID)           { e.id(e.ids.FrameID, uint64(v)) }

func (e *encoder) location(l Location) {
	e.u8(l.TypeTag)
	e.refType(l.Class)
	e.method(l.Method)
	e.u64(l.Index)
}

func (e *encoder) value(v Value) {
	e.u8(v.Tag)

	if IsObjectTag(v.Tag) {
		e.obj(v.Obj)

		return
	}

	e.b = append(e.b, v.bytes()...)
}

type decoder struct {
	err error
	ids *IDSizes
	b   []byte
	p   int
}

func (d *decoder) need(n int) bool {
	if d.err != nil {
		return false
	}

	if n < 0 || n > len(d.b)-d.p {
		d.err = io.ErrUnexpectedEOF

		return false
	}

	return true
}

func (d *decoder) capCount(n int) int {
	if n <= 0 {
		return 0
	}

	return min(n, len(d.b)-d.p)
}

func (d *decoder) u8() byte {
	if !d.need(1) {
		return 0
	}

	v := d.b[d.p]
	d.p++

	return v
}

func (d *decoder) i32() int32 {
	if !d.need(4) {
		return 0
	}

	var v int32
	if _, err := binary.Decode(d.b[d.p:d.p+4], binary.BigEndian, &v); err != nil {
		d.err = err

		return 0
	}

	d.p += 4

	return v
}

func (d *decoder) u32() uint32 {
	if !d.need(4) {
		return 0
	}

	v := binary.BigEndian.Uint32(d.b[d.p:])
	d.p += 4

	return v
}

// count reads a non-negative int32 length.
func (d *decoder) count() int {
	n := int(d.i32())
	if n < 0 {
		d.err = io.ErrUnexpectedEOF

		return 0
	}

	return n
}

func (d *decoder) u64() uint64 { return d.id(8) }

func (d *decoder) str() string {
	n := d.count()
	if !d.need(n) {
		return ""
	}

	s := string(d.b[d.p : d.p+n])
	d.p += n

	return s
}

func (d *decoder) id(size int) uint64 {
	if size < 0 || size > 8 || !d.need(size) {
		if d.err == nil {
			d.err = io.ErrUnexpectedEOF
		}

		return 0
	}

	var tmp [8]byte

	copy(tmp[8-size:], d.b[d.p:d.p+size])
	d.p += size

	return binary.BigEndian.Uint64(tmp[:])
}

func (d *decoder) obj() ObjectID            { return ObjectID(d.id(d.ids.ObjectID)) }
func (d *decoder) refType() ReferenceTypeID { return ReferenceTypeID(d.id(d.ids.ReferenceTypeID)) }
func (d *decoder) method() MethodID         { return MethodID(d.id(d.ids.MethodID)) }
func (d *decoder) field() FieldID           { return FieldID(d.id(d.ids.FieldID)) }
func (d *decoder) frame() FrameID           { return FrameID(d.id(d.ids.FrameID)) }

func (d *decoder) location() Location {
	return Location{TypeTag: d.u8(), Class: d.refType(), Method: d.method(), Index: d.u64()}
}

func (d *decoder) untagged(tag byte) Value {
	if IsObjectTag(tag) {
		return Value{Tag: tag, Obj: d.obj()}
	}

	v := Value{Tag: tag}
	if tag == TagVoid {
		return v
	}

	n := primSize(tag)
	if n == 0 {
		if d.err == nil {
			d.err = fmt.Errorf("jdwp: unknown value tag %d", tag)
		}

		return v
	}

	if d.need(n) {
		copy(v.Raw[8-n:], d.b[d.p:d.p+n])
		d.p += n
	}

	return v
}

func (d *decoder) value() Value { return d.untagged(d.u8()) }
