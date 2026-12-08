package jdwp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestValuesDecodeAtTheirOwnWidth(t *testing.T) {
	ids := &IDSizes{ObjectID: 8}

	cases := []struct {
		raw  []byte
		want string
		tag  byte
	}{
		{tag: TagByte, raw: []byte{0xff}, want: "-1"},
		{tag: TagShort, raw: []byte{0x80, 0x00}, want: "-32768"},
		{tag: TagChar, raw: []byte{0x00, 'A'}, want: "A"},
		{tag: TagInt, raw: []byte{0xff, 0xff, 0xff, 0xfe}, want: "-2"},
		{tag: TagLong, raw: []byte{0, 0, 0, 1, 0, 0, 0, 0}, want: "4294967296"},
		{tag: TagBoolean, raw: []byte{1}, want: "true"},
		{tag: TagFloat, raw: []byte{0x3f, 0xc0, 0, 0}, want: "1.5"},
		{tag: TagDouble, raw: []byte{0x40, 0x09, 0x21, 0xfb, 0x54, 0x44, 0x2d, 0x18}, want: "3.141592653589793"},
	}

	for _, c := range cases {
		d := &decoder{b: append([]byte{c.tag}, c.raw...), ids: ids}
		v := d.value()

		if d.err != nil || v.PrimitiveString() != c.want {
			t.Errorf("%c % x: got %q (%v), want %q", c.tag, c.raw, v.PrimitiveString(), d.err, c.want)
		}

		e := &encoder{ids: ids}
		e.value(v)

		if !bytes.Equal(e.b, d.b) {
			t.Errorf("%c: re-encoded as % x, want % x", c.tag, e.b, d.b)
		}
	}

	if n, ok := IntValue(-7).Int(); !ok || n != -7 {
		t.Errorf("IntValue(-7).Int() = %d, %v", n, ok)
	}
}

func TestIDsUseTheVMsSizes(t *testing.T) {
	ids := &IDSizes{ObjectID: 4, ReferenceTypeID: 8, MethodID: 2, FieldID: 8, FrameID: 8}
	e := &encoder{ids: ids}

	e.obj(0x01020304)
	e.method(0x0506)

	if want := []byte{1, 2, 3, 4, 5, 6}; !bytes.Equal(e.b, want) {
		t.Fatalf("encoded % x, want % x", e.b, want)
	}

	d := &decoder{b: e.b, ids: ids}
	if o, m := d.obj(), d.method(); o != 0x01020304 || m != 0x0506 || d.err != nil {
		t.Fatalf("decoded %x %x (%v)", o, m, d.err)
	}

	d.u8()

	if d.err == nil {
		t.Error("reading past the end did not fail")
	}
}

// fakeVM accepts one connection, completes the handshake and answers
// commands with reply, which returns the error code and body.
func fakeVM(t *testing.T, reply func(set, cmd byte, body []byte) (uint16, []byte), events [][]byte) string {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}

		defer func() { _ = c.Close() }()

		buf := make([]byte, len(handshake))
		if _, err := io.ReadFull(c, buf); err != nil {
			return
		}

		_, _ = c.Write([]byte(handshake))

		for _, ev := range events {
			_, _ = c.Write(packet(0, 0, 64, 100, ev))
		}

		hdr := make([]byte, headerLen)

		for {
			if _, err := io.ReadFull(c, hdr); err != nil {
				return
			}

			body := make([]byte, binary.BigEndian.Uint32(hdr)-headerLen)
			if _, err := io.ReadFull(c, body); err != nil {
				return
			}

			code, out := reply(hdr[9], hdr[10], body)
			_, _ = c.Write(packet(binary.BigEndian.Uint32(hdr[4:]), 0x80, byte(code>>8), byte(code), out))
		}
	}()

	return ln.Addr().String()
}

func packet(id uint32, flags, a, b byte, body []byte) []byte {
	p := binary.BigEndian.AppendUint32(nil, uint32(headerLen+len(body)))
	p = binary.BigEndian.AppendUint32(p, id)
	p = append(p, flags, a, b)

	return append(p, body...)
}

func i32s(vals ...int32) []byte {
	var b []byte
	for _, v := range vals {
		b = appendBE(b, v)
	}

	return b
}

func str(s string) []byte {
	return append(i32s(int32(len(s))), s...)
}

func TestConnRoutesRepliesAndEvents(t *testing.T) {
	// A breakpoint event: policy, count, kind, request id, thread, location.
	ev := []byte{SuspendEventThread}
	ev = append(ev, i32s(1)...)
	ev = append(ev, EventBreakpoint)
	ev = append(ev, i32s(7)...)
	ev = binary.BigEndian.AppendUint64(ev, 42) // thread
	ev = append(ev, TypeTagClass)
	ev = binary.BigEndian.AppendUint64(ev, 3)  // class
	ev = binary.BigEndian.AppendUint64(ev, 4)  // method
	ev = binary.BigEndian.AppendUint64(ev, 16) // index

	addr := fakeVM(t, func(set, cmd byte, _ []byte) (uint16, []byte) {
		switch {
		case set == 1 && cmd == 7:
			return 0, i32s(8, 8, 8, 8, 8)
		case set == 1 && cmd == 1:
			b := append(str("desc"), i32s(17, 0)...)
			b = append(b, str("21.0.1")...)

			return 0, append(b, str("Fake VM")...)
		}

		return ErrAbsentInformation, nil
	}, [][]byte{ev})

	c, err := Dial(t.Context(), addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = c.Close() }()

	v, err := c.Version()
	if err != nil || v.VMName != "Fake VM" || v.Major != 17 {
		t.Fatalf("Version = %+v, %v", v, err)
	}

	if _, err := c.SourceFile(1); !IsCode(err, ErrAbsentInformation) {
		t.Fatalf("SourceFile error = %v, want ABSENT_INFORMATION", err)
	}

	select {
	case es := <-c.Events():
		if len(es.Events) != 1 {
			t.Fatalf("events = %+v", es)
		}

		e := es.Events[0]
		if e.Kind != EventBreakpoint || e.RequestID != 7 || e.Thread != 42 || e.Location.Index != 16 {
			t.Fatalf("event = %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
}

func TestConnFailsPendingCallsWhenTheVMGoes(t *testing.T) {
	addr := fakeVM(t, func(set, cmd byte, _ []byte) (uint16, []byte) {
		if set == 1 && cmd == 7 {
			return 0, i32s(8, 8, 8, 8, 8)
		}

		select {} // never answer
	}, nil)

	c, err := Dial(t.Context(), addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)

	go func() {
		_, err := c.Version()
		done <- err
	}()

	time.Sleep(50 * time.Millisecond)

	_ = c.Close()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a call outlived the connection")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a pending call hung after the connection closed")
	}
}

// A null object reference is never sent: OpenJDK 21's libjdwp on aarch64
// segfaults on one, taking the whole server down.
func TestNullObjectsAreNeverSent(t *testing.T) {
	sent := make(chan [2]byte, 8)

	addr := fakeVM(t, func(set, cmd byte, _ []byte) (uint16, []byte) {
		if set == 1 && cmd == 7 {
			return 0, i32s(8, 8, 8, 8, 8)
		}

		sent <- [2]byte{set, cmd}

		return 0, nil
	}, nil)

	c, err := Dial(t.Context(), addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = c.Close() }()

	_, errType := c.ObjectType(0)
	_, errVals := c.ObjectValues(0, []FieldID{1})
	_, errStr := c.StringValue(0)
	_, errLen := c.ArrayLength(0)
	_, errArr := c.ArrayValues(0, 0, 1)
	_, _, errInv := c.InvokeMethod(&Invocation{Thread: 1})
	_, _, errStatic := c.InvokeStatic(&Invocation{Thread: 1})
	_, errFrames := c.Frames(0, 0, -1)
	_, errFV := c.FrameValues(0, 1, nil)
	_, errThis := c.ThisObject(0, 1)

	for name, err := range map[string]error{
		"ObjectType": errType, "ObjectValues": errVals, "StringValue": errStr,
		"ArrayLength": errLen, "ArrayValues": errArr, "InvokeMethod": errInv, "InvokeStatic": errStatic,
		"Frames": errFrames, "FrameValues": errFV, "ThisObject": errThis,
	} {
		if !errors.Is(err, ErrNullObject) {
			t.Errorf("%s(null) = %v, want ErrNullObject", name, err)
		}
	}

	select {
	case m := <-sent:
		t.Errorf("a command reached the VM: set %d cmd %d", m[0], m[1])
	default:
	}
}

func TestDecoderRejectsUnknownTag(t *testing.T) {
	d := &decoder{b: []byte{0x01, 0x02}, ids: &IDSizes{ObjectID: 8}}
	_ = d.untagged(0xff)

	if d.err == nil {
		t.Fatal("expected error for unknown zero-width tag")
	}
}
