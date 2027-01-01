package jdwp

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cfmleditor/clif/internal/conv"
)

const handshake = "JDWP-Handshake"

// headerLen is the size of a packet header: length, id, flags and either
// command set and command or an error code.
const headerLen = 11

// ErrClosed is returned once the connection to the VM is gone.
var ErrClosed = errors.New("jdwp: connection closed")

// ErrNullObject is returned for a command given a null object reference,
// which is never sent: some JVMs (OpenJDK 21's libjdwp on aarch64 among them)
// answer one with a segmentation fault, taking the server down, rather than
// with INVALID_OBJECT.
var ErrNullObject = errors.New("jdwp: null object reference")

type reply struct {
	err  error
	data []byte
	code uint16
}

// Conn is a JDWP connection. It is safe for concurrent use: each reply is
// routed to its caller by packet id, and events arrive on Events.
type Conn struct {
	nc      net.Conn
	pending map[uint32]chan reply
	events  chan *EventSet
	// idsReady is closed once ids is known. An event can arrive before
	// that (a VM started with suspend=y sends VMStart on attaching), and
	// cannot be parsed until it is.
	idsReady  chan struct{}
	closing   chan struct{}
	closeOnce sync.Once
	ids       IDSizes
	wmu       sync.Mutex
	mu        sync.Mutex
	seq       atomic.Uint32
	closed    bool
}

// Dial connects to a JVM started with
// -agentlib:jdwp=transport=dt_socket,server=y and completes the handshake.
func Dial(ctx context.Context, addr string, timeout time.Duration) (*Conn, error) {
	dialer := net.Dialer{Timeout: timeout}

	nc, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}

	// Cancel the handshake / IDSizes exchange promptly if ctx is canceled.
	// Using context.AfterFunc avoids a goroutine racing with caller defer cancel().
	stop := context.AfterFunc(ctx, func() { _ = nc.Close() })
	defer stop()

	if err := doHandshake(nc, timeout); err != nil {
		_ = nc.Close()

		return nil, err
	}

	c := &Conn{
		nc: nc, pending: map[uint32]chan reply{}, events: make(chan *EventSet),
		idsReady: make(chan struct{}),
		closing:  make(chan struct{}),
	}
	go c.readLoop()

	idCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := c.loadIDSizes(idCtx); err != nil {
		_ = c.Close()

		return nil, err
	}

	if !stop() {
		_ = c.Close()

		return nil, ctx.Err()
	}

	return c, nil
}

func doHandshake(nc net.Conn, timeout time.Duration) error {
	_ = nc.SetDeadline(time.Now().Add(timeout))
	defer func() { _ = nc.SetDeadline(time.Time{}) }()

	if _, err := nc.Write([]byte(handshake)); err != nil {
		return fmt.Errorf("jdwp handshake: %w", err)
	}

	buf := make([]byte, len(handshake))
	if _, err := io.ReadFull(nc, buf); err != nil {
		return fmt.Errorf("jdwp handshake: %w", err)
	}

	if string(buf) != handshake {
		return fmt.Errorf("jdwp handshake: unexpected reply %q", buf)
	}

	return nil
}

// Events delivers composite event sets from the VM, and is closed when the
// connection ends. Its queue is unbounded, so the reader never waits on a
// slow consumer, which could otherwise hold up the reply that consumer is
// itself waiting for.
func (c *Conn) Events() <-chan *EventSet { return c.events }

// Close closes the socket and unblocks any queued event flush.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() { close(c.closing) })

	return c.nc.Close()
}

func (c *Conn) readLoop() {
	in := make(chan []byte)
	go c.pump(in)

	defer close(in)

	hdr := make([]byte, headerLen)

	for {
		body, err := c.readPacket(hdr)
		if err != nil {
			c.shutdown()

			return
		}

		id := binary.BigEndian.Uint32(hdr[4:])

		if hdr[8]&0x80 != 0 { // a reply
			c.deliver(id, reply{code: binary.BigEndian.Uint16(hdr[9:]), data: body})

			continue
		}

		if hdr[9] == 64 && hdr[10] == 100 { // Event.Composite
			in <- body
		}
	}
}

const maxPacketLen = 64 << 20

func (c *Conn) readPacket(hdr []byte) ([]byte, error) {
	if _, err := io.ReadFull(c.nc, hdr); err != nil {
		return nil, err
	}

	length := binary.BigEndian.Uint32(hdr[0:])
	if length < headerLen || length > maxPacketLen {
		return nil, fmt.Errorf("jdwp: bad packet length %d", length)
	}

	body := make([]byte, length-headerLen)
	if _, err := io.ReadFull(c.nc, body); err != nil {
		return nil, err
	}

	return body, nil
}

func (c *Conn) deliver(id uint32, r reply) {
	c.mu.Lock()
	ch := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()

	if ch != nil {
		ch <- r
	}
}

// pump moves event packets from in to Events through an unbounded queue,
// parsing each once the ID sizes are known.
func (c *Conn) pump(in <-chan []byte) {
	var (
		q     []*EventSet
		raw   [][]byte
		ready = c.idsReady
	)

	for {
		if ready == nil {
			for _, body := range raw {
				if es, err := c.parseEvents(body); err == nil {
					q = append(q, es)
				}
			}

			raw = nil
		}

		var (
			send chan<- *EventSet
			head *EventSet
		)

		if len(q) > 0 {
			send, head = c.events, q[0]
		}

		select {
		case body, ok := <-in:
			if !ok {
				c.flush(q)

				return
			}

			raw = append(raw, body)
		case <-ready:
			ready = nil
		case send <- head:
			q[0] = nil
			q = q[1:]

			if len(q) == 0 {
				q = nil
			}
		}
	}
}

// flush delivers what is queued and closes Events.
func (c *Conn) flush(q []*EventSet) {
	for _, e := range q {
		select {
		case c.events <- e:
		case <-c.closing:
			close(c.events)

			return
		}
	}

	close(c.events)
}

func (c *Conn) shutdown() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return
	}

	c.closed = true

	for id, ch := range c.pending {
		ch <- reply{err: ErrClosed}

		delete(c.pending, id)
	}
}

func (c *Conn) enc() *encoder { return &encoder{ids: &c.ids} }

const defaultCmdTimeout = 60 * time.Second

func (c *Conn) cmd(set, cmd byte, name string, e *encoder) (*decoder, error) {
	ctx, cancel := context.WithTimeout(context.Background(), defaultCmdTimeout)
	defer cancel()

	return c.cmdContext(ctx, set, cmd, name, e)
}

func (c *Conn) cmdContext(ctx context.Context, set, cmd byte, name string, e *encoder) (*decoder, error) {
	var data []byte
	if e != nil {
		data = e.b
	}

	id := c.seq.Add(1)
	ch := make(chan reply, 1)

	c.mu.Lock()

	if c.closed {
		c.mu.Unlock()

		return nil, ErrClosed
	}

	c.pending[id] = ch
	c.mu.Unlock()

	pkt := make([]byte, 0, headerLen+len(data))
	pkt = binary.BigEndian.AppendUint32(pkt, conv.Uint32(headerLen+len(data)))
	pkt = binary.BigEndian.AppendUint32(pkt, id)
	pkt = append(pkt, 0, set, cmd)
	pkt = append(pkt, data...)

	c.wmu.Lock()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.nc.SetWriteDeadline(dl)
	}

	_, err := c.nc.Write(pkt)
	_ = c.nc.SetWriteDeadline(time.Time{})
	c.wmu.Unlock()

	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()

		// A failed write may have sent a partial packet, leaving the framed
		// JDWP stream desynchronized; tear down the connection.
		_ = c.Close()

		return nil, err
	}

	var r reply

	select {
	case r = <-ch:
	case <-c.closing:
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()

		return nil, ErrClosed
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()

		return nil, fmt.Errorf("jdwp %s: %w", name, ctx.Err())
	}

	if r.err != nil {
		return nil, r.err
	}

	if r.code != 0 {
		return nil, &Error{Code: r.code, Cmd: name}
	}

	return &decoder{b: r.data, ids: &c.ids}, nil
}

func (c *Conn) loadIDSizes(ctx context.Context) error {
	d, err := c.cmdContext(ctx, 1, 7, "VM.IDSizes", nil)
	if err != nil {
		return err
	}

	ids := IDSizes{
		FieldID:         int(d.i32()),
		MethodID:        int(d.i32()),
		ObjectID:        int(d.i32()),
		ReferenceTypeID: int(d.i32()),
		FrameID:         int(d.i32()),
	}
	if d.err != nil {
		return d.err
	}

	for _, sz := range []int{ids.FieldID, ids.MethodID, ids.ObjectID, ids.ReferenceTypeID, ids.FrameID} {
		if sz < 1 || sz > 8 {
			return fmt.Errorf("jdwp: invalid VM ID sizes: %+v", ids)
		}
	}

	c.ids = ids
	close(c.idsReady)

	return nil
}
