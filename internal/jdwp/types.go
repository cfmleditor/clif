// Package jdwp is a small client for the Java Debug Wire Protocol, the
// protocol a JVM started with -agentlib:jdwp speaks to its debugger.
//
// Adobe ColdFusion compiles each CFML template to JVM bytecode, so JDWP is
// all a CFML debugger needs: internal/cfdebug builds breakpoints by template
// line, stepping and scope inspection on top of this package. It holds only
// the commands that needs, and imports nothing but the standard library and
// internal/conv.
//
// Values cross the wire as raw big-endian bytes. They are decoded with
// encoding/binary into the width they were sent at rather than converted
// between integer types, so nothing here narrows a number.
package jdwp

import (
	"encoding/binary"
	"errors"
	"strconv"
)

type (
	// ObjectID identifies an object in the target VM.
	ObjectID uint64
	// ThreadID identifies a thread; threads are objects.
	ThreadID = ObjectID
	// ReferenceTypeID identifies a loaded class, interface or array type.
	ReferenceTypeID uint64
	// MethodID identifies a method within its declaring type.
	MethodID uint64
	// FieldID identifies a field within its declaring type.
	FieldID uint64
	// FrameID identifies a stack frame while its thread is suspended.
	FrameID uint64
)

// IDSizes are the widths, in bytes, the target VM encodes each kind of ID at.
type IDSizes struct {
	FieldID, MethodID, ObjectID, ReferenceTypeID, FrameID int
}

// Value tags.
const (
	TagArray       = '['
	TagByte        = 'B'
	TagChar        = 'C'
	TagObject      = 'L'
	TagFloat       = 'F'
	TagDouble      = 'D'
	TagInt         = 'I'
	TagLong        = 'J'
	TagShort       = 'S'
	TagVoid        = 'V'
	TagBoolean     = 'Z'
	TagString      = 's'
	TagThread      = 't'
	TagThreadGroup = 'g'
	TagClassLoader = 'l'
	TagClassObject = 'c'
)

// Event kinds.
const (
	EventSingleStep     = 1
	EventBreakpoint     = 2
	EventException      = 4
	EventThreadStart    = 6
	EventThreadDeath    = 7
	EventClassPrepare   = 8
	EventClassUnload    = 9
	EventMethodEntry    = 40
	EventMethodExit     = 41
	EventVMStart        = 90
	EventVMDeath        = 99
	EventVMDisconnected = 100
)

// Suspend policies.
const (
	SuspendNone        = 0
	SuspendEventThread = 1
	SuspendAll         = 2
)

// Step sizes and depths.
const (
	StepMin  = 0
	StepLine = 1

	StepInto = 0
	StepOver = 1
	StepOut  = 2
)

// Invoke options.
const (
	InvokeSingleThreaded = 0x01
	InvokeNonvirtual     = 0x02
)

// TypeTagClass is the type tag of a class in a Location.
const TypeTagClass = 1

// Member modifier bits.
const (
	ModStatic   = 0x0008
	ModAbstract = 0x0400
)

// ClassStatusPrepared is set once a class's methods and fields can be read.
const ClassStatusPrepared = 2

// IsObjectTag reports whether a tag denotes a reference value.
func IsObjectTag(t byte) bool {
	switch t {
	case TagArray, TagObject, TagString, TagThread, TagThreadGroup, TagClassLoader, TagClassObject:
		return true
	}

	return false
}

// primSize is the encoded width of a primitive tag.
func primSize(tag byte) int {
	switch tag {
	case TagByte, TagBoolean:
		return 1
	case TagChar, TagShort:
		return 2
	case TagInt, TagFloat:
		return 4
	case TagLong, TagDouble:
		return 8
	}

	return 0
}

// Value is a tagged JDWP value. A primitive keeps the bytes it was sent as,
// right-aligned in Raw; a reference keeps its object ID.
type Value struct {
	Tag byte
	Raw [8]byte
	Obj ObjectID
}

// IsObject reports whether v is a reference (possibly null).
func (v Value) IsObject() bool { return IsObjectTag(v.Tag) }

// IsNull reports whether v is a null reference.
func (v Value) IsNull() bool { return IsObjectTag(v.Tag) && v.Obj == 0 }

// ObjectValue wraps an object ID.
func ObjectValue(tag byte, id ObjectID) Value { return Value{Tag: tag, Obj: id} }

// IntValue makes an int value.
func IntValue(i int32) Value {
	v := Value{Tag: TagInt}
	copy(v.Raw[4:], appendBE(nil, i))

	return v
}

// DoubleValue makes a double value.
func DoubleValue(f float64) Value {
	v := Value{Tag: TagDouble}
	copy(v.Raw[:], appendBE(nil, f))

	return v
}

// BooleanValue makes a boolean value.
func BooleanValue(b bool) Value {
	v := Value{Tag: TagBoolean}
	if b {
		v.Raw[7] = 1
	}

	return v
}

func (v Value) bytes() []byte { return v.Raw[8-primSize(v.Tag):] }

// decodeAs reads the primitive's bytes into out, which has the tag's width.
func (v Value) decodeAs(out any) {
	if _, err := binary.Decode(v.bytes(), binary.BigEndian, out); err != nil {
		panic(err) // the width always matches the tag
	}
}

// Int returns an integral primitive as an int64, and whether it was one.
func (v Value) Int() (int64, bool) {
	switch v.Tag {
	case TagByte:
		var n int8
		v.decodeAs(&n)

		return int64(n), true
	case TagShort:
		var n int16
		v.decodeAs(&n)

		return int64(n), true
	case TagChar:
		var n uint16
		v.decodeAs(&n)

		return int64(n), true
	case TagInt:
		var n int32
		v.decodeAs(&n)

		return int64(n), true
	case TagLong:
		var n int64
		v.decodeAs(&n)

		return n, true
	}

	return 0, false
}

// Int32 returns an int primitive, and whether v is one.
func (v Value) Int32() (int32, bool) {
	if v.Tag != TagInt {
		return 0, false
	}

	var n int32
	v.decodeAs(&n)

	return n, true
}

// PrimitiveString formats a primitive value as Java would print it.
func (v Value) PrimitiveString() string {
	switch v.Tag {
	case TagBoolean:
		if v.Raw[7] != 0 {
			return "true"
		}

		return "false"
	case TagChar:
		var c uint16
		v.decodeAs(&c)

		return string(rune(c))
	case TagFloat:
		var f float32
		v.decodeAs(&f)

		return strconv.FormatFloat(float64(f), 'g', -1, 32)
	case TagDouble:
		var f float64
		v.decodeAs(&f)

		return strconv.FormatFloat(f, 'g', -1, 64)
	case TagVoid:
		return "void"
	}

	if n, ok := v.Int(); ok {
		return strconv.FormatInt(n, 10)
	}

	return "<tag " + string(rune(v.Tag)) + ">"
}

// Location identifies a code position.
type Location struct {
	TypeTag byte
	Class   ReferenceTypeID
	Method  MethodID
	Index   uint64
}

// Error is a JDWP error reply.
type Error struct {
	Cmd  string
	Code uint16
}

var errorNames = map[uint16]string{
	10: "INVALID_THREAD", 11: "INVALID_THREAD_GROUP", 13: "THREAD_NOT_SUSPENDED",
	20: "INVALID_OBJECT", 21: "INVALID_CLASS", 22: "CLASS_NOT_PREPARED",
	23: "INVALID_METHODID", 24: "INVALID_LOCATION", 25: "INVALID_FIELDID",
	30: "INVALID_FRAMEID", 31: "NO_MORE_FRAMES", 32: "OPAQUE_FRAME",
	33: "NOT_CURRENT_FRAME", 34: "TYPE_MISMATCH", 35: "INVALID_SLOT",
	40: "DUPLICATE", 41: "NOT_FOUND", 99: "NOT_IMPLEMENTED", 100: "NULL_POINTER",
	101: "ABSENT_INFORMATION", 102: "INVALID_EVENT_TYPE", 103: "ILLEGAL_ARGUMENT",
	110: "OUT_OF_MEMORY", 111: "ACCESS_DENIED", 112: "VM_DEAD", 113: "INTERNAL",
	115: "UNATTACHED_THREAD", 500: "INVALID_TAG", 502: "ALREADY_INVOKING",
	503: "INVALID_INDEX", 504: "INVALID_LENGTH", 506: "INVALID_STRING",
	508: "INVALID_ARRAY", 511: "NATIVE_METHOD", 512: "INVALID_COUNT",
}

// Error codes callers test for.
const (
	ErrThreadNotSuspended = 13
	ErrInvalidObject      = 20
	ErrAbsentInformation  = 101
)

// Error names the command and the error code.
func (e *Error) Error() string {
	name := errorNames[e.Code]
	if name == "" {
		name = "error " + strconv.Itoa(int(e.Code))
	}

	return "jdwp " + e.Cmd + ": " + name
}

// IsCode reports whether err is a JDWP error with the given code.
func IsCode(err error, code uint16) bool {
	var je *Error

	return errors.As(err, &je) && je.Code == code
}
