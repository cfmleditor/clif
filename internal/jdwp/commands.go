package jdwp

import (
	"fmt"

	"github.com/cfmleditor/clif/internal/conv"
)

// ---- VirtualMachine (command set 1) ----------------------------------------

// VersionInfo is the reply to VirtualMachine.Version.
type VersionInfo struct {
	Description string
	VMVersion   string
	VMName      string
	Major       int32
	Minor       int32
}

// Version describes the target VM.
func (c *Conn) Version() (VersionInfo, error) {
	d, err := c.cmd(1, 1, "VM.Version", nil)
	if err != nil {
		return VersionInfo{}, err
	}

	v := VersionInfo{Description: d.str(), Major: d.i32(), Minor: d.i32(), VMVersion: d.str(), VMName: d.str()}

	return v, d.err
}

// ClassEntry is one loaded type.
type ClassEntry struct {
	Signature string
	ID        ReferenceTypeID
	Status    int32
	Tag       byte
}

// ClassesBySignature returns the loaded types with a JNI signature.
func (c *Conn) ClassesBySignature(sig string) ([]ClassEntry, error) {
	e := c.enc()
	e.str(sig)

	d, err := c.cmd(1, 2, "VM.ClassesBySignature", e)
	if err != nil {
		return nil, err
	}

	n := d.count()
	out := make([]ClassEntry, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		out = append(out, ClassEntry{Tag: d.u8(), ID: d.refType(), Signature: sig, Status: d.i32()})
	}

	return out, d.err
}

// AllClasses returns every loaded type.
func (c *Conn) AllClasses() ([]ClassEntry, error) {
	d, err := c.cmd(1, 3, "VM.AllClasses", nil)
	if err != nil {
		return nil, err
	}

	n := d.count()
	out := make([]ClassEntry, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		out = append(out, ClassEntry{Tag: d.u8(), ID: d.refType(), Signature: d.str(), Status: d.i32()})
	}

	return out, d.err
}

// AllThreads returns every live thread.
func (c *Conn) AllThreads() ([]ThreadID, error) {
	d, err := c.cmd(1, 4, "VM.AllThreads", nil)
	if err != nil {
		return nil, err
	}

	return readObjects(d)
}

// Dispose detaches: the VM clears every event request and resumes every
// thread this connection suspended.
func (c *Conn) Dispose() error {
	_, err := c.cmd(1, 6, "VM.Dispose", nil)

	return err
}

// SuspendVM suspends every thread.
func (c *Conn) SuspendVM() error {
	_, err := c.cmd(1, 8, "VM.Suspend", nil)

	return err
}

// ResumeVM resumes every thread once.
func (c *Conn) ResumeVM() error {
	_, err := c.cmd(1, 9, "VM.Resume", nil)

	return err
}

// CreateString makes a java.lang.String in the target.
func (c *Conn) CreateString(s string) (ObjectID, error) {
	e := c.enc()
	e.str(s)

	d, err := c.cmd(1, 11, "VM.CreateString", e)
	if err != nil {
		return 0, err
	}

	id := d.obj()

	return id, d.err
}

// ---- ReferenceType (2) and ClassType (3) ----------------------------------

func (c *Conn) refTypeString(cmd byte, name string, rt ReferenceTypeID) (string, error) {
	if rt == 0 {
		return "", ErrNullObject
	}

	e := c.enc()
	e.refType(rt)

	d, err := c.cmd(2, cmd, name, e)
	if err != nil {
		return "", err
	}

	s := d.str()

	return s, d.err
}

// Signature returns a type's JNI signature, such as "Ljava/lang/String;".
func (c *Conn) Signature(rt ReferenceTypeID) (string, error) {
	return c.refTypeString(1, "ReferenceType.Signature", rt)
}

// SourceFile returns the type's SourceFile attribute. ColdFusion records the
// template's path there.
func (c *Conn) SourceFile(rt ReferenceTypeID) (string, error) {
	return c.refTypeString(7, "ReferenceType.SourceFile", rt)
}

// SourceDebugExtension returns the type's JSR-45 SMAP, if it has one.
func (c *Conn) SourceDebugExtension(rt ReferenceTypeID) (string, error) {
	return c.refTypeString(12, "ReferenceType.SourceDebugExtension", rt)
}

// FieldInfo describes a declared field.
type FieldInfo struct {
	Name      string
	Signature string
	ID        FieldID
	Mod       int32
}

// Fields returns the fields a type declares.
func (c *Conn) Fields(rt ReferenceTypeID) ([]FieldInfo, error) {
	if rt == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.refType(rt)

	d, err := c.cmd(2, 4, "ReferenceType.Fields", e)
	if err != nil {
		return nil, err
	}

	n := d.count()
	out := make([]FieldInfo, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		out = append(out, FieldInfo{ID: d.field(), Name: d.str(), Signature: d.str(), Mod: d.i32()})
	}

	return out, d.err
}

// MethodInfo describes a declared method.
type MethodInfo struct {
	Name      string
	Signature string
	ID        MethodID
	Mod       int32
}

// Methods returns the methods a type declares.
func (c *Conn) Methods(rt ReferenceTypeID) ([]MethodInfo, error) {
	if rt == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.refType(rt)

	d, err := c.cmd(2, 5, "ReferenceType.Methods", e)
	if err != nil {
		return nil, err
	}

	n := d.count()
	out := make([]MethodInfo, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		out = append(out, MethodInfo{ID: d.method(), Name: d.str(), Signature: d.str(), Mod: d.i32()})
	}

	return out, d.err
}

// StaticValues reads static fields.
func (c *Conn) StaticValues(rt ReferenceTypeID, fields []FieldID) ([]Value, error) {
	if rt == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.refType(rt)
	e.i32(conv.Int32(len(fields)))

	for _, f := range fields {
		e.field(f)
	}

	d, err := c.cmd(2, 6, "ReferenceType.GetValues", e)
	if err != nil {
		return nil, err
	}

	return readValues(d)
}

// Interfaces returns the interfaces a type directly implements.
func (c *Conn) Interfaces(rt ReferenceTypeID) ([]ReferenceTypeID, error) {
	if rt == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.refType(rt)

	d, err := c.cmd(2, 10, "ReferenceType.Interfaces", e)
	if err != nil {
		return nil, err
	}

	n := d.count()
	out := make([]ReferenceTypeID, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		out = append(out, d.refType())
	}

	return out, d.err
}

// Superclass returns a class's superclass (0 for java.lang.Object).
func (c *Conn) Superclass(rt ReferenceTypeID) (ReferenceTypeID, error) {
	if rt == 0 {
		return 0, ErrNullObject
	}

	e := c.enc()
	e.refType(rt)

	d, err := c.cmd(3, 1, "ClassType.Superclass", e)
	if err != nil {
		return 0, err
	}

	s := d.refType()

	return s, d.err
}

// ---- Method (6) -----------------------------------------------------------

// LineEntry maps a bytecode index to a source line.
type LineEntry struct {
	Index uint64
	Line  int32
}

// LineTable returns a method's line number table.
func (c *Conn) LineTable(rt ReferenceTypeID, m MethodID) ([]LineEntry, error) {
	if rt == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.refType(rt)
	e.method(m)

	d, err := c.cmd(6, 1, "Method.LineTable", e)
	if err != nil {
		return nil, err
	}

	d.u64() // start
	d.u64() // end

	n := d.count()
	out := make([]LineEntry, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		out = append(out, LineEntry{Index: d.u64(), Line: d.i32()})
	}

	return out, d.err
}

// VarInfo is one entry in a method's local variable table.
type VarInfo struct {
	Name      string
	Signature string
	Index     uint64
	Length    uint32 // bytecode the variable is live for, from Index
	Slot      int32
}

// VariableTable returns a method's local variables. Code compiled without
// them, as ColdFusion's is, answers ABSENT_INFORMATION.
func (c *Conn) VariableTable(rt ReferenceTypeID, m MethodID) ([]VarInfo, error) {
	if rt == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.refType(rt)
	e.method(m)

	d, err := c.cmd(6, 2, "Method.VariableTable", e)
	if err != nil {
		return nil, err
	}

	d.i32() // argument slot count

	n := d.count()
	out := make([]VarInfo, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		out = append(out, VarInfo{Index: d.u64(), Name: d.str(), Signature: d.str(), Length: d.u32(), Slot: d.i32()})
	}

	return out, d.err
}

// ---- ObjectReference (9) and StringReference (10) --------------------------

// ObjectType returns the runtime type of an object.
func (c *Conn) ObjectType(obj ObjectID) (ReferenceTypeID, error) {
	if obj == 0 {
		return 0, ErrNullObject
	}

	e := c.enc()
	e.obj(obj)

	d, err := c.cmd(9, 1, "ObjectReference.ReferenceType", e)
	if err != nil {
		return 0, err
	}

	d.u8()
	rt := d.refType()

	return rt, d.err
}

// ObjectValues reads instance fields.
func (c *Conn) ObjectValues(obj ObjectID, fields []FieldID) ([]Value, error) {
	if obj == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.obj(obj)
	e.i32(conv.Int32(len(fields)))

	for _, f := range fields {
		e.field(f)
	}

	d, err := c.cmd(9, 2, "ObjectReference.GetValues", e)
	if err != nil {
		return nil, err
	}

	return readValues(d)
}

// Invocation is a method call for InvokeMethod to run.
type Invocation struct {
	Args    []Value
	Object  ObjectID
	Thread  ThreadID
	Class   ReferenceTypeID
	Method  MethodID
	Options int32
}

// InvokeMethod runs an instance method in a thread suspended by an event.
// It returns the result and, if the method threw, the exception.
func (c *Conn) InvokeMethod(inv *Invocation) (Value, ObjectID, error) {
	if inv.Object == 0 || inv.Thread == 0 {
		return Value{}, 0, ErrNullObject
	}

	e := c.enc()
	e.obj(inv.Object)
	e.obj(inv.Thread)
	e.refType(inv.Class)
	e.method(inv.Method)
	e.i32(conv.Int32(len(inv.Args)))

	for _, a := range inv.Args {
		e.value(a)
	}

	e.i32(inv.Options)

	d, err := c.cmd(9, 6, "ObjectReference.InvokeMethod", e)
	if err != nil {
		return Value{}, 0, err
	}

	ret := d.value()
	d.u8()
	exc := d.obj()

	return ret, exc, d.err
}

// InvokeStatic runs a static method of a class (Invocation.Class and .Method;
// Object is ignored) in a thread suspended by an event. It returns the result
// and, if the method threw, the exception.
func (c *Conn) InvokeStatic(inv *Invocation) (Value, ObjectID, error) {
	if inv.Class == 0 || inv.Thread == 0 {
		return Value{}, 0, ErrNullObject
	}

	e := c.enc()
	e.refType(inv.Class)
	e.obj(inv.Thread)
	e.method(inv.Method)
	e.i32(conv.Int32(len(inv.Args)))

	for _, a := range inv.Args {
		e.value(a)
	}

	e.i32(inv.Options)

	d, err := c.cmd(3, 3, "ClassType.InvokeMethod", e)
	if err != nil {
		return Value{}, 0, err
	}

	ret := d.value()
	d.u8()
	exc := d.obj()

	return ret, exc, d.err
}

func (c *Conn) objectCmd(set, cmd byte, name string, obj ObjectID) (*decoder, error) {
	if obj == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.obj(obj)

	return c.cmd(set, cmd, name, e)
}

// DisableCollection keeps an object alive while it is being inspected.
func (c *Conn) DisableCollection(obj ObjectID) error {
	_, err := c.objectCmd(9, 7, "ObjectReference.DisableCollection", obj)

	return err
}

// EnableCollection undoes DisableCollection.
func (c *Conn) EnableCollection(obj ObjectID) error {
	_, err := c.objectCmd(9, 8, "ObjectReference.EnableCollection", obj)

	return err
}

// StringValue returns a java.lang.String's characters.
func (c *Conn) StringValue(obj ObjectID) (string, error) {
	d, err := c.objectCmd(10, 1, "StringReference.Value", obj)
	if err != nil {
		return "", err
	}

	s := d.str()

	return s, d.err
}

// ---- ThreadReference (11) -------------------------------------------------

// ThreadName returns a thread's name.
func (c *Conn) ThreadName(t ThreadID) (string, error) {
	d, err := c.objectCmd(11, 1, "ThreadReference.Name", t)
	if err != nil {
		return "", err
	}

	s := d.str()

	return s, d.err
}

// SuspendThread suspends one thread.
func (c *Conn) SuspendThread(t ThreadID) error {
	_, err := c.objectCmd(11, 2, "ThreadReference.Suspend", t)

	return err
}

// ResumeThread resumes one thread once.
func (c *Conn) ResumeThread(t ThreadID) error {
	_, err := c.objectCmd(11, 3, "ThreadReference.Resume", t)

	return err
}

// ThreadStatus returns a thread's status and suspend status.
func (c *Conn) ThreadStatus(t ThreadID) (status, suspend int32, err error) {
	d, err := c.objectCmd(11, 4, "ThreadReference.Status", t)
	if err != nil {
		return 0, 0, err
	}

	status, suspend = d.i32(), d.i32()

	return status, suspend, d.err
}

// Frame is one stack frame of a suspended thread.
type Frame struct {
	Location Location
	ID       FrameID
}

// Frames returns a suspended thread's frames; length -1 means all.
func (c *Conn) Frames(t ThreadID, start, length int32) ([]Frame, error) {
	if t == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.obj(t)
	e.i32(start)
	e.i32(length)

	d, err := c.cmd(11, 6, "ThreadReference.Frames", e)
	if err != nil {
		return nil, err
	}

	n := d.count()
	out := make([]Frame, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		out = append(out, Frame{ID: d.frame(), Location: d.location()})
	}

	return out, d.err
}

// ---- ArrayReference (13) --------------------------------------------------

// ArrayLength returns an array's length.
func (c *Conn) ArrayLength(a ObjectID) (int, error) {
	d, err := c.objectCmd(13, 1, "ArrayReference.Length", a)
	if err != nil {
		return 0, err
	}

	n := d.count()

	return n, d.err
}

// ArrayValues reads a range of an array.
func (c *Conn) ArrayValues(a ObjectID, first, length int) ([]Value, error) {
	if a == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.obj(a)
	e.i32(conv.Int32(first))
	e.i32(conv.Int32(length))

	d, err := c.cmd(13, 2, "ArrayReference.GetValues", e)
	if err != nil {
		return nil, err
	}

	tag := d.u8()
	n := d.count()

	if d.err != nil {
		return nil, d.err
	}

	if !IsObjectTag(tag) && primSize(tag) == 0 {
		return nil, fmt.Errorf("jdwp: invalid array element tag %d", tag)
	}

	out := make([]Value, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		if IsObjectTag(tag) {
			out = append(out, d.value())
		} else {
			out = append(out, d.untagged(tag))
		}
	}

	return out, d.err
}

// ---- EventRequest (15) ----------------------------------------------------

// Modifier narrows an event request.
type Modifier interface{ encode(e *encoder) }

type (
	// ModCount fires the request once, after N-1 skipped occurrences.
	ModCount struct{ N int32 }
	// ModThreadOnly limits the request to one thread.
	ModThreadOnly struct{ Thread ThreadID }
	// ModClassOnly limits the request to a type and its subtypes.
	ModClassOnly struct{ Class ReferenceTypeID }
	// ModClassMatch limits the request to classes whose name matches a
	// pattern with a leading or trailing "*".
	ModClassMatch struct{ Pattern string }
	// ModClassExclude excludes classes whose name matches a pattern.
	ModClassExclude struct{ Pattern string }
	// ModLocationOnly limits the request to one code location.
	ModLocationOnly struct{ Loc Location }
	// ModInstanceOnly limits the request to events whose "this" is one object.
	ModInstanceOnly struct{ Obj ObjectID }
	// ModExceptionOnly limits an exception request to a type (0 for any).
	ModExceptionOnly struct {
		Class    ReferenceTypeID
		Caught   bool
		Uncaught bool
	}
	// ModStep makes a single-step request for a thread.
	ModStep struct {
		Thread ThreadID
		Size   int32
		Depth  int32
	}
)

func (m ModCount) encode(e *encoder)        { e.u8(1); e.i32(m.N) }
func (m ModThreadOnly) encode(e *encoder)   { e.u8(3); e.obj(m.Thread) }
func (m ModClassOnly) encode(e *encoder)    { e.u8(4); e.refType(m.Class) }
func (m ModClassMatch) encode(e *encoder)   { e.u8(5); e.str(m.Pattern) }
func (m ModClassExclude) encode(e *encoder) { e.u8(6); e.str(m.Pattern) }
func (m ModLocationOnly) encode(e *encoder) { e.u8(7); e.location(m.Loc) }
func (m ModInstanceOnly) encode(e *encoder) { e.u8(11); e.obj(m.Obj) }

func (m ModExceptionOnly) encode(e *encoder) {
	e.u8(8)
	e.refType(m.Class)
	e.u8(boolByte(m.Caught))
	e.u8(boolByte(m.Uncaught))
}

func (m ModStep) encode(e *encoder) {
	e.u8(10)
	e.obj(m.Thread)
	e.i32(m.Size)
	e.i32(m.Depth)
}

func boolByte(b bool) byte {
	if b {
		return 1
	}

	return 0
}

// SetEventRequest asks for events of a kind and returns the request's id.
func (c *Conn) SetEventRequest(kind, policy byte, mods ...Modifier) (int32, error) {
	e := c.enc()
	e.u8(kind)
	e.u8(policy)
	e.i32(conv.Int32(len(mods)))

	for _, m := range mods {
		m.encode(e)
	}

	d, err := c.cmd(15, 1, "EventRequest.Set", e)
	if err != nil {
		return 0, err
	}

	id := d.i32()

	return id, d.err
}

// ClearEventRequest cancels a request.
func (c *Conn) ClearEventRequest(kind byte, id int32) error {
	e := c.enc()
	e.u8(kind)
	e.i32(id)

	_, err := c.cmd(15, 2, "EventRequest.Clear", e)

	return err
}

// ---- StackFrame (16) ------------------------------------------------------

// SlotReq names a local variable slot and the tag of its type.
type SlotReq struct {
	Slot int32
	Tag  byte
}

// FrameValues reads local variables by slot.
func (c *Conn) FrameValues(t ThreadID, f FrameID, slots []SlotReq) ([]Value, error) {
	if t == 0 {
		return nil, ErrNullObject
	}

	e := c.enc()
	e.obj(t)
	e.frame(f)
	e.i32(conv.Int32(len(slots)))

	for _, s := range slots {
		e.i32(s.Slot)
		e.u8(s.Tag)
	}

	d, err := c.cmd(16, 1, "StackFrame.GetValues", e)
	if err != nil {
		return nil, err
	}

	return readValues(d)
}

// ThisObject returns the frame's "this" (null in a static method).
func (c *Conn) ThisObject(t ThreadID, f FrameID) (Value, error) {
	if t == 0 {
		return Value{}, ErrNullObject
	}

	e := c.enc()
	e.obj(t)
	e.frame(f)

	d, err := c.cmd(16, 3, "StackFrame.ThisObject", e)
	if err != nil {
		return Value{}, err
	}

	v := d.value()

	return v, d.err
}

func readValues(d *decoder) ([]Value, error) {
	n := d.count()
	out := make([]Value, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		out = append(out, d.value())
	}

	return out, d.err
}

func readObjects(d *decoder) ([]ObjectID, error) {
	n := d.count()
	out := make([]ObjectID, 0, d.capCount(n))

	for i := 0; i < n && d.err == nil; i++ {
		out = append(out, d.obj())
	}

	return out, d.err
}
