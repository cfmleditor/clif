// Package supervise keeps an editor's language server session alive across a
// crash of the server. Go recovers a panic only on the goroutine that raised
// it, and a stack overflow, a concurrent map write or running out of memory is
// not recoverable at all, so the one thing that survives every failure is a
// separate process. The editor talks to the supervisor; the supervisor runs
// the server as a child, relays every message both ways and remembers what a
// new server needs to carry on: the initialize request, the configuration and
// workspace folders the editor sent, and the current text of every open
// document. When the child exits without having been asked to, the
// supervisor starts another, replays that state to it, fails the requests the
// dead one left unanswered (ContentModified, which an editor retries or drops
// quietly), and tells the user.
package supervise

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/lspdoc"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

// ExitBrokenPipe is the code a Child's Wait reports for a server that a broken
// pipe killed (SIGPIPE), by the shell's convention of 128 and the signal's
// number. A server that writes to its output after the supervisor has closed
// the pipe, as the session ends, dies this way, and that is the end of the
// session, not a crash.
const ExitBrokenPipe = 128 + 13

// ExitReload is the code a server exits with to be restarted on purpose: its
// configuration changed in a way it cannot apply in place, and a new server
// reads it afresh. The supervisor restarts it at once, replays the session as
// after a crash, and neither counts the restart against MaxRestarts nor tells
// the user the server stopped, since nothing went wrong.
const ExitReload = 75

// ExitDaemonGone is the code a server exits with when the daemon it had joined
// closed with the editor still there, taking the session with it. It is
// restarted and the session replayed as after a crash, and counted against
// MaxRestarts so that a daemon refusing every server cannot loop, but the
// user is not told the server stopped: nothing is in the crash log.
const ExitDaemonGone = 76

// SettingsField is the field the supervisor adds to the initialize it replays
// to a restarted server: the editor's settings as it last gave them, in the
// shape of workspace/didChangeConfiguration's params (the last such
// notification, or the server's section of the last answer to its
// workspace/configuration). The editor gave those settings after initialize,
// so the initialize it sent does not carry them; a server that started
// without them would find them a change when they came again, and restart to
// apply them, for ever.
const SettingsField = "clifSettings"

// Child is one running language server.
type Child interface {
	// Stream is the server's stdio as an LSP stream.
	Stream() jsonrpc2.Stream
	// Wait blocks until the server exits and returns its exit code.
	Wait() int
	// Kill ends a server that has stopped answering.
	Kill()
}

// Options configures Run.
type Options struct {
	// Start starts a language server.
	Start func() (Child, error)
	// Editor is the editor's end of the session.
	Editor jsonrpc2.Stream
	// Log records one line about the supervisor's own work (a restart);
	// nil for none.
	Log func(msg string)
	// MaxRestarts within Window, past which the supervisor gives up and
	// exits as the server did, so a server that crashes at once every time
	// is not restarted forever. Zero values take 5 and three minutes.
	MaxRestarts int
	Window      time.Duration
	// ReplayTimeout bounds how long a new server may take to answer the
	// replayed initialize. Zero takes a minute.
	ReplayTimeout time.Duration
	// ExitGrace bounds how long the supervisor waits for the child to exit
	// after the editor closes stdin before killing it, unless the child closes
	// its stdout to say the session has ended. Zero takes 5 seconds.
	ExitGrace time.Duration
}

// contentModified is LSP's ContentModified: an editor retries the request or
// drops its answer, rather than showing an error.
const contentModified jsonrpc2.Code = -32801

type document struct {
	languageID string
	version    int32
	text       string
}

type exitEvent struct {
	gen  int
	code int
}

// notificationKind is what a notification from the editor is to the replay.
type notificationKind int

const (
	relayed  notificationKind = iota // passed on as it is
	replayed                         // state the replay sends as it stands: initialized, configuration, folders, document sync
)

type supervisor struct {
	opts Options

	// mu guards every field below. No write to either stream is made while
	// it is held: relaying the server's output takes it, so a write to the
	// server blocked on a full pipe while holding it stopped the server's
	// output being read, and a server that then wrote a pipe's worth before
	// reading again waited on the supervisor as the supervisor waited on it.
	mu         sync.Mutex
	child      Child
	stream     jsonrpc2.Stream
	dead       chan struct{} // closed when the current server's output ends
	gen        int
	restarting bool
	snapshot   bool // the replay has taken its snapshot of the session
	initRead   bool // replay has read initParams for this restart
	queue      []jsonrpc2.Message

	initID       jsonrpc2.ID
	initParams   jsonrpc2.RawMessage
	initAnswered bool
	initialized  bool
	config       jsonrpc2.RawMessage
	// settings is the editor's settings as it last gave them, in the shape of
	// workspace/didChangeConfiguration's params: that notification's, or the
	// server's own section of an answer to its workspace/configuration
	// (configuring holds those requests until the editor answers).
	settings    jsonrpc2.RawMessage
	configuring map[jsonrpc2.ID]bool
	folders     []jsonrpc2.RawMessage
	docs        map[string]*document
	order       []string // docs' URIs in the order they were opened
	notice      string   // a restart notice held until the editor's initialize is answered

	registered    map[string]bool                   // registration ids the editor has accepted
	registering   map[jsonrpc2.ID][]string          // registration ids sent to the editor, by rewritten request ID, until it answers
	editorPending map[jsonrpc2.ID]string            // editor requests the server has not answered
	serverPending map[jsonrpc2.ID]pendingServerCall // server requests the editor has not answered, by rewritten ID
	serverSeq     uint64                            // monotonic counter for unique rewritten server-to-client IDs
	replayID      jsonrpc2.ID
	replayDone    chan struct{}

	shutdown     bool
	editorClosed bool
	restarts     []time.Time
	exits        chan exitEvent
}

type pendingServerCall struct {
	gen    int
	origID jsonrpc2.ID
}

// Run relays the session until it ends, restarting the server when it dies
// unasked, and returns the exit code the process should end with.
func Run(ctx context.Context, opts Options) int {
	if opts.MaxRestarts == 0 {
		opts.MaxRestarts = 5
	}

	if opts.Window == 0 {
		opts.Window = 3 * time.Minute
	}

	if opts.ReplayTimeout == 0 {
		opts.ReplayTimeout = time.Minute
	}

	if opts.ExitGrace == 0 {
		opts.ExitGrace = 5 * time.Second
	}

	s := &supervisor{
		opts:          opts,
		docs:          map[string]*document{},
		editorPending: map[jsonrpc2.ID]string{},
		serverPending: map[jsonrpc2.ID]pendingServerCall{},
		registered:    map[string]bool{},
		registering:   map[jsonrpc2.ID][]string{},
		configuring:   map[jsonrpc2.ID]bool{},
		exits:         make(chan exitEvent, 4),
	}

	child, err := opts.Start()
	if err != nil {
		s.logf("cannot start the language server: %v", err)

		return 1
	}

	s.adopt(child)

	editorDone := make(chan struct{})

	go func() {
		s.pumpEditor(ctx)
		close(editorDone)
	}()

	return s.watch(ctx, editorDone)
}

// watch waits for the server to exit, and restarts it while the session goes
// on.
func (s *supervisor) watch(ctx context.Context, editorDone <-chan struct{}) (code int) {
	defer func() {
		if r := recover(); r != nil {
			s.logf("recovered from a panic restarting the language server: %v", r)

			code = 1
		}
	}()

	for {
		var ev exitEvent

		select {
		case ev = <-s.exits:
		case <-ctx.Done():
			s.closeChild()

			_ = s.awaitExit()

			return 0
		case <-editorDone:
			// The editor has gone: let the server see its stdin close and
			// end as it would have with no supervisor. If it ignores stdin
			// EOF, kill it after ExitGrace rather than hanging forever.
			//
			// One that closes its own output has seen the session end and
			// goes on for its own reasons: a daemon still serving the
			// editors that joined it. Killing that cut them all off.
			s.closeChild()

			ev = s.awaitExit()
		}

		s.mu.Lock()
		current, ended := ev.gen == s.gen, s.shutdown || s.editorClosed
		s.mu.Unlock()

		if !current {
			continue
		}

		if ended {
			s.answerShutdown(ctx)

			// A server that was still writing when the session ended died of
			// the pipe the supervisor closed: it ended, as it was asked to.
			// The daemon closed on the editor's "exit" before the editor did.
			if ev.code == ExitDaemonGone {
				return 0
			}

			if ev.code == ExitBrokenPipe {
				s.logf("the server ended of a broken pipe after the session ended; taking that as its end")

				return 0
			}

			return ev.code
		}

		if !s.restart(ctx, editorDone, ev.code) {
			if ctx.Err() != nil {
				return 0
			}

			select {
			case <-editorDone:
				return 0
			default:
			}

			return max(ev.code, 1)
		}
	}
}

// answerShutdown answers a shutdown the server died before answering: the
// session is over either way, and the editor otherwise waits for its own
// timeout.
func (s *supervisor) answerShutdown(ctx context.Context) {
	s.mu.Lock()

	var ids []jsonrpc2.ID

	for id, method := range s.editorPending {
		if method == protocol.MethodShutdown {
			ids = append(ids, id)
			delete(s.editorPending, id)
		}
	}

	s.mu.Unlock()

	for _, id := range ids {
		_, _ = s.opts.Editor.Write(ctx, jsonrpc2.NewResponse(id, jsonrpc2.RawMessage("null"), nil))
	}
}

// adopt makes child the server the session talks to.
func (s *supervisor) adopt(child Child) {
	dead := make(chan struct{})

	s.mu.Lock()
	s.gen++
	gen := s.gen
	s.child, s.stream, s.dead = child, child.Stream(), dead
	s.mu.Unlock()

	go s.pumpChild(child, gen, dead)
}

func (s *supervisor) closeChild() {
	s.mu.Lock()
	stream := s.stream
	s.mu.Unlock()

	_ = stream.Close()
}

// awaitExit waits for a server whose stdin has been closed to exit, killing one
// that has not acknowledged the end of the session within ExitGrace.
func (s *supervisor) awaitExit() exitEvent {
	s.mu.Lock()
	acknowledged := s.dead
	s.mu.Unlock()

	timer := time.NewTimer(s.opts.ExitGrace)
	defer timer.Stop()

	select {
	case ev := <-s.exits:
		return ev
	case <-acknowledged:
	case <-timer.C:
		s.killChild()
	}

	return <-s.exits
}

func (s *supervisor) killChild() {
	s.mu.Lock()
	child := s.child
	s.mu.Unlock()

	if child != nil {
		child.Kill()
	}
}

// restart starts a new server after one exited with code, and replays the
// session to it; it reports false when the supervisor gives up.
func (s *supervisor) restart(ctx context.Context, editorDone <-chan struct{}, code int) bool {
	if ctx.Err() != nil {
		return false
	}

	now := time.Now()

	s.mu.Lock()
	s.restarts = append(s.restarts, now)

	for len(s.restarts) > 0 && now.Sub(s.restarts[0]) > s.opts.Window {
		s.restarts = s.restarts[1:]
	}

	// A reload is asked for, once per saved config change: counting it would
	// leave a user who saves .clif.json a few times in a row with no server.
	if code == ExitReload {
		s.restarts = s.restarts[:len(s.restarts)-1]
	}

	tooMany := len(s.restarts) > s.opts.MaxRestarts
	s.restarting, s.snapshot, s.initRead = true, false, false
	s.queue = withoutReplayedState(s.queue)
	s.mu.Unlock()

	s.failPending(ctx)

	if tooMany {
		s.logf("the language server exited %d times in %v; not restarting it", len(s.restarts), s.opts.Window)
		s.notify(ctx, protocol.MessageTypeError, fmt.Sprintf("clif's language server stopped %d times in %v and was not restarted. The crash log has the details.", len(s.restarts), s.opts.Window))

		return false
	}

	child, err := s.opts.Start()
	if err != nil {
		s.logf("cannot restart the language server: %v", err)

		return false
	}

	s.adopt(child)

	switch code {
	case ExitReload:
		s.logf("the language server restarted to apply a configuration change")
	case ExitDaemonGone:
		s.logf("the shared server this one had joined stopped; started another")
	default:
		s.logf("the language server exited (code %d); restarted it", code)
	}

	ok, abort := s.replay(ctx, editorDone, child)
	if abort {
		return false
	}

	if !ok {
		// The new server died, or was killed for not answering, during
		// the replay: its exit restarts it again, within the limit.
		return true
	}

	if code != 0 && code != ExitReload && code != ExitDaemonGone {
		s.noticeOnce(ctx, "clif's language server stopped after an internal error and was restarted. The crash log has the details.")
	}

	return true
}

// withoutReplayedState is queue without the notifications a replay's snapshot
// carries: queued after one replay's snapshot, they are in the tracked state
// too, and a server dying before the queue was flushed had the next replay
// send them twice, a folder change adding the folder twice.
func withoutReplayedState(queue []jsonrpc2.Message) []jsonrpc2.Message {
	out := queue[:0]

	for _, m := range queue {
		if _, ok := m.(*jsonrpc2.Response); ok {
			continue
		}

		if n, ok := m.(*jsonrpc2.Notification); ok && replayedMethod(n.Method()) {
			continue
		}

		out = append(out, m)
	}

	return out
}

// replayedMethod reports whether the replay carries a notification of method
// as state (track's replayed kind).
func replayedMethod(method string) bool {
	switch method {
	case protocol.MethodInitialized, protocol.MethodWorkspaceDidChangeConfiguration,
		protocol.MethodWorkspaceDidChangeWorkspaceFolders, protocol.MethodTextDocumentDidOpen,
		protocol.MethodTextDocumentDidChange, protocol.MethodTextDocumentDidClose:
		return true
	}

	return false
}

// noticeOnce tells the user, or holds the notice until the editor's
// initialize is answered: before that a server may send it nothing.
func (s *supervisor) noticeOnce(ctx context.Context, message string) {
	s.mu.Lock()
	answered := s.initAnswered

	if !answered {
		s.notice = message
	}
	s.mu.Unlock()

	if answered {
		s.notify(ctx, protocol.MessageTypeWarning, message)
	}
}

// replay brings the new server to where the old one was, then sends what the
// editor said meanwhile. The writes are made without s.mu (see its comment);
// pumpEditor queues while s.restarting holds, and skips the state the
// snapshot already carries.
func (s *supervisor) replay(ctx context.Context, editorDone <-chan struct{}, child Child) (ok, abort bool) {
	stream := child.Stream()

	s.mu.Lock()
	gen := s.gen
	answered, params, initID := s.initAnswered, s.initParams, s.initID
	s.initRead = true
	s.mu.Unlock()

	if params != nil && !answered {
		// The editor's initialize was never answered: send it again as it
		// was, and let the answer through.
		_, _ = stream.Write(ctx, jsonrpc2.NewCall(initID, protocol.MethodInitialize, params))
	}

	if params != nil && answered {
		if initOK, initAbort := s.replayInitialize(ctx, editorDone, child, gen); !initOK {
			return false, initAbort
		}
	}

	for _, m := range s.takeSnapshot() {
		_, _ = stream.Write(ctx, m)
	}

	for {
		s.mu.Lock()

		if gen != s.gen {
			s.mu.Unlock()

			return false, false
		}

		queued := s.queue
		s.queue = nil

		if len(queued) == 0 {
			s.restarting, s.snapshot, s.initRead = false, false, false
			s.mu.Unlock()

			return true, false
		}

		s.mu.Unlock()

		for _, m := range queued {
			_, _ = stream.Write(ctx, m)

			// As pumpEditor does: the server ends when its stdin does.
			if n, ok := m.(*jsonrpc2.Notification); ok && n.Method() == protocol.MethodExit {
				_ = stream.Close()
			}
		}
	}
}

// replayInitialize sends the editor's initialize to the new server under an
// id of the supervisor's own and waits for, and swallows, its answer. A server
// that does not answer in time is killed, and its exit restarts it.
func (s *supervisor) replayInitialize(ctx context.Context, editorDone <-chan struct{}, child Child, gen int) (ok, abort bool) {
	done := make(chan struct{})

	s.mu.Lock()
	s.replayID, s.replayDone = jsonrpc2.NewStringID(fmt.Sprintf("clif-supervisor-initialize-%d", gen)), done
	id, params, dead := s.replayID, withSettings(s.initParams, s.settings), s.dead
	s.mu.Unlock()

	_, _ = child.Stream().Write(ctx, jsonrpc2.NewCall(id, protocol.MethodInitialize, params))

	timer := time.NewTimer(s.opts.ReplayTimeout)
	defer timer.Stop()

	select {
	case <-done:
		return true, false
	case <-dead:
		// It died before answering: its exit restarts it now, not after
		// the timeout.
		return false, false
	case <-timer.C:
		s.logf("the restarted language server did not answer initialize in %v; ending it", s.opts.ReplayTimeout)
		child.Kill()

		return false, false
	case <-editorDone:
		s.closeChild()
		_ = s.awaitExit()

		return false, true
	case <-ctx.Done():
		child.Kill()

		_ = s.awaitExit()

		return false, true
	}
}

// withSettings is the initialize params with the editor's last
// didChangeConfiguration under SettingsField; params as they are when there
// is none or they are not an object.
func withSettings(params, config jsonrpc2.RawMessage) jsonrpc2.RawMessage {
	if len(config) == 0 {
		return params
	}

	var fields map[string]jsontext.Value
	if json.Unmarshal(params, &fields) != nil || fields == nil {
		return params
	}

	fields[SettingsField] = jsontext.Value(config)

	out, err := json.Marshal(fields, json.Deterministic(true))
	if err != nil {
		return params
	}

	return out
}

// takeSnapshot is the session as the new server needs it, and marks the
// moment: replayed state the editor sends after it is queued, not skipped.
func (s *supervisor) takeSnapshot() []jsonrpc2.Message {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []jsonrpc2.Message

	if s.initialized {
		out = append(out, jsonrpc2.NewNotification(protocol.MethodInitialized, jsonrpc2.RawMessage("{}")))
	}

	if s.config != nil {
		out = append(out, jsonrpc2.NewNotification(protocol.MethodWorkspaceDidChangeConfiguration, s.config))
	}

	for _, f := range s.folders {
		out = append(out, jsonrpc2.NewNotification(protocol.MethodWorkspaceDidChangeWorkspaceFolders, f))
	}

	for _, u := range s.order {
		d := s.docs[u]

		params, err := json.Marshal(map[string]any{"textDocument": map[string]any{
			"uri": u, "languageId": d.languageID, "version": d.version, "text": d.text,
		}})
		if err != nil {
			s.logf("marshal didOpen replay for %s: %v", u, err)

			continue
		}

		out = append(out, jsonrpc2.NewNotification(protocol.MethodTextDocumentDidOpen, params))
	}

	s.snapshot = true

	return out
}

// failPending answers every editor request the dead server left unanswered,
// except an initialize not yet answered, which the replay sends again, a
// shutdown, which answerShutdown answers, and one still queued.
func (s *supervisor) failPending(ctx context.Context) {
	s.mu.Lock()
	ids := make([]jsonrpc2.ID, 0, len(s.editorPending))

	// A request still in the queue reached no server: it goes to the next
	// one, and failing it as well gave the editor two answers to it.
	queued := map[jsonrpc2.ID]bool{}

	for _, m := range s.queue {
		if c, ok := m.(*jsonrpc2.Call); ok {
			queued[c.ID()] = true
		}
	}

	for id, method := range s.editorPending {
		if method == protocol.MethodInitialize && !s.initAnswered || method == protocol.MethodShutdown || queued[id] {
			continue
		}

		ids = append(ids, id)
		delete(s.editorPending, id)
	}

	// registering is kept: the editor may yet accept a dead server's
	// registration, and then holds its ids when the next server asks again.
	s.serverPending = map[jsonrpc2.ID]pendingServerCall{}
	s.mu.Unlock()

	for _, id := range ids {
		_, _ = s.opts.Editor.Write(ctx, jsonrpc2.NewResponse(id, nil,
			jsonrpc2.NewError(contentModified, "clif's language server restarted; try again")))
	}
}

func (s *supervisor) notify(ctx context.Context, kind protocol.MessageType, message string) {
	params, err := json.Marshal(map[string]any{"type": kind, "message": message})
	if err != nil {
		s.logf("marshal showMessage notification: %v", err)

		return
	}

	_, _ = s.opts.Editor.Write(ctx, jsonrpc2.NewNotification(protocol.MethodWindowShowMessage, params))
}

// recovered runs fn, and records a panic in it rather than ending the
// process: the supervisor exists to outlive what ends a server, and a panic
// of its own (applying an edit to its copy of a document, say) ended the
// editor's session with no restart at all.
func (s *supervisor) recovered(what string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			s.logf("recovered from a panic %s: %v", what, r)
		}
	}()

	fn()
}

func (s *supervisor) logf(format string, args ...any) {
	if s.opts.Log != nil {
		s.opts.Log(fmt.Sprintf(format, args...))
	}
}

// pumpEditor relays the editor's messages to the server, noting what a new
// server would need, until the editor closes the session. It is the one
// writer of editor messages to the server, which keeps them in order though
// each write is made without s.mu.
func (s *supervisor) pumpEditor(ctx context.Context) {
	for {
		msg, _, err := s.opts.Editor.Read(ctx)
		if errors.Is(err, jsonrpc2.ErrParse) || errors.Is(err, jsonrpc2.ErrInvalidRequest) {
			// The message was read whole and is not JSON-RPC, so the next
			// one still starts where it should: one bad message ended the
			// session for good.
			s.logf("dropped a message from the editor that cannot be read: %v", err)

			continue
		}

		if err != nil {
			s.mu.Lock()
			s.editorClosed = true
			s.mu.Unlock()

			return
		}

		var (
			out        jsonrpc2.Message
			stream     jsonrpc2.Stream
			closeAfter bool
		)

		s.recovered("relaying the editor's message", func() { out, stream, closeAfter = s.fromEditor(msg) })

		if out == nil {
			continue
		}

		_, _ = stream.Write(ctx, out)

		// The server ends when its stdin does, not on exit itself; the
		// editor may keep the pipe open after exit, and then nothing would.
		if closeAfter {
			_ = stream.Close()
		}
	}
}

// fromEditor notes what msg changes and returns what to send the server and
// on which stream, or nil when it is queued or dropped.
func (s *supervisor) fromEditor(msg jsonrpc2.Message) (out jsonrpc2.Message, stream jsonrpc2.Stream, closeAfter bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// What a full restart queue may drop: a request nobody has answered yet, or
	// a notification that leaves nothing behind.
	droppable := false

	switch m := msg.(type) {
	case *jsonrpc2.Call:
		method := strings.Clone(m.Method())
		s.editorPending[m.ID()] = method
		droppable = method != protocol.MethodShutdown

		switch method {
		case protocol.MethodInitialize:
			s.initID, s.initParams = m.ID(), clone(m.Params())
			if s.restarting && !s.initRead {
				// replay() has not read s.initParams yet and will send this
				// initialize directly once; queuing it too would send it twice.
				return nil, nil, false
			}
		case protocol.MethodShutdown:
			s.shutdown = true
		}

		msg = jsonrpc2.NewCall(m.ID(), method, clone(m.Params()))
	case *jsonrpc2.Notification:
		method := strings.Clone(m.Method())
		params := clone(m.Params())

		kind := s.track(method, params)
		droppable = kind == relayed && method != protocol.MethodExit

		if kind == replayed && s.restarting && !s.snapshot {
			// The replay's snapshot, still to be taken, carries it.
			return nil, nil, false
		}

		msg = jsonrpc2.NewNotification(method, params)
		closeAfter = method == protocol.MethodExit
	case *jsonrpc2.Response:
		// The settings it gave the server's own request are the latest.
		if s.configuring[m.ID()] {
			delete(s.configuring, m.ID())

			if settings, ok := answeredSettings(m.Result()); ok && m.Err() == nil {
				s.settings = settings
			}
		}

		// The editor holds what it accepted whichever server asked.
		if ids, ok := s.registering[m.ID()]; ok {
			delete(s.registering, m.ID())

			if m.Err() == nil {
				for _, id := range ids {
					s.registered[id] = true
				}
			}
		}

		pending, ok := s.serverPending[m.ID()]
		if !ok || pending.gen != s.gen {
			return nil, nil, false // an answer for a server that has gone
		}

		delete(s.serverPending, m.ID())

		msg = jsonrpc2.NewResponse(pending.origID, clone(m.Result()), m.Err())
	}

	if s.restarting {
		if len(s.queue) < maxRestartQueue || !droppable {
			s.queue = append(s.queue, msg)

			return nil, nil, false
		}

		// Queue is full while restarting: fail excess editor calls with
		// ContentModified (removing them from editorPending) and drop excess
		// notifications. One that changes the session is queued even so: the
		// snapshot the replay sends was taken before it, and with an edit
		// dropped the new server's text would no longer be the editor's.
		if call, ok := msg.(*jsonrpc2.Call); ok {
			delete(s.editorPending, call.ID())

			reply := jsonrpc2.NewResponse(call.ID(), nil, jsonrpc2.NewError(contentModified, "language server restarting"))

			return reply, s.opts.Editor, false
		}

		return nil, nil, false
	}

	return msg, s.stream, closeAfter
}

// maxRestartQueue bounds how many editor messages are buffered while the
// supervisor waits for a restarted language server to initialize, beyond which
// only those that change the session are.
const maxRestartQueue = 1024

// track notes what a notification changes in the session, and says whether
// the replay carries it.
func (s *supervisor) track(method string, params jsonrpc2.RawMessage) notificationKind {
	switch method {
	case protocol.MethodInitialized:
		s.initialized = true
	case protocol.MethodExit:
		s.shutdown = true

		return relayed
	case protocol.MethodWorkspaceDidChangeConfiguration:
		s.config, s.settings = params, params
	case protocol.MethodWorkspaceDidChangeWorkspaceFolders:
		s.folders = append(s.folders, params)
	case protocol.MethodTextDocumentDidOpen:
		s.trackOpen(params)
	case protocol.MethodTextDocumentDidChange:
		var p protocol.DidChangeTextDocumentParams
		if json.Unmarshal(params, &p) == nil {
			if d := s.docs[string(p.TextDocument.URI)]; d != nil {
				s.applyChange(string(p.TextDocument.URI), d, p)
			}
		}
	case protocol.MethodTextDocumentDidClose:
		s.trackClose(params)
	default:
		return relayed
	}

	return replayed
}

// applyChanges is lspdoc.ApplyChanges; a test replaces it.
var applyChanges = lspdoc.ApplyChanges

// applyChange applies a didChange to the supervisor's copy of the document.
// A change it cannot apply drops the document instead, so the replay omits it
// rather than sending a new server text that is not the editor's; s.mu is held.
func (s *supervisor) applyChange(u string, d *document, p protocol.DidChangeTextDocumentParams) {
	defer func() {
		if r := recover(); r != nil {
			s.logf("cannot follow the edits to %s (%v); a restart will not reopen it", u, r)
			s.forget(u)
		}
	}()

	d.text, d.version = applyChanges(d.text, p.ContentChanges), p.TextDocument.Version
}

func (s *supervisor) trackOpen(params jsonrpc2.RawMessage) {
	var p protocol.DidOpenTextDocumentParams
	if json.Unmarshal(params, &p) != nil {
		return
	}

	u := string(p.TextDocument.URI)
	if _, open := s.docs[u]; !open {
		s.order = append(s.order, u)
	}

	s.docs[u] = &document{languageID: string(p.TextDocument.LanguageID), version: p.TextDocument.Version, text: p.TextDocument.Text}
}

func (s *supervisor) trackClose(params jsonrpc2.RawMessage) {
	var p protocol.DidCloseTextDocumentParams
	if json.Unmarshal(params, &p) != nil {
		return
	}

	s.forget(string(p.TextDocument.URI))
}

// forget stops tracking a document; s.mu is held.
func (s *supervisor) forget(u string) {
	delete(s.docs, u)

	for i, o := range s.order {
		if o == u {
			s.order = append(s.order[:i], s.order[i+1:]...)

			break
		}
	}
}

// pumpChild relays the server's messages to the editor until the server's
// stdout closes, then reports its exit.
func (s *supervisor) pumpChild(child Child, gen int, dead chan struct{}) {
	ctx := context.Background()
	stream := child.Stream()

	for {
		msg, _, err := stream.Read(ctx)
		if err != nil {
			if errors.Is(err, jsonrpc2.ErrParse) || errors.Is(err, jsonrpc2.ErrInvalidRequest) {
				s.logf("ignoring malformed message from language server: %v", err)

				continue
			}

			if !errors.Is(err, io.EOF) {
				s.mu.Lock()
				kill := !s.shutdown && !s.editorClosed
				s.mu.Unlock()

				if kill {
					s.logf("language server stream read failed (%v); terminating server", err)
					child.Kill()
				}
			}

			break
		}

		s.recovered("relaying the server's output", func() { s.fromChild(ctx, msg, gen, stream) })
	}

	close(dead)

	s.exits <- exitEvent{gen: gen, code: child.Wait()}
}

func (s *supervisor) fromChild(ctx context.Context, msg jsonrpc2.Message, gen int, stream jsonrpc2.Stream) {
	out, toServer, notice := s.routeFromChild(msg, gen)

	if toServer != nil {
		// From a goroutine of its own: this one drains the server's output,
		// and blocking it on a write to a server busy writing would wait on
		// a server waiting on it.
		go func() { _, _ = stream.Write(ctx, toServer) }()
	}

	if out != nil {
		if _, err := s.opts.Editor.Write(ctx, out); err != nil && !errors.Is(err, context.Canceled) {
			s.logf("cannot write to the editor: %v", err)
		}
	}

	if notice != "" {
		s.notify(ctx, protocol.MessageTypeWarning, notice)
	}
}

// routeFromChild decides what a message from the server becomes: out for the
// editor, toServer answered on its behalf, and a held restart notice to send
// once the editor's initialize has been answered.
func (s *supervisor) routeFromChild(msg jsonrpc2.Message, gen int) (out, toServer jsonrpc2.Message, notice string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// To an editor that has gone nothing is relayed: its end of the pipe may be
	// closed, and writing there would end this process.
	if gen != s.gen || s.editorClosed {
		return nil, nil, ""
	}

	switch m := msg.(type) {
	case *jsonrpc2.Response:
		if s.replayDone != nil && m.ID() == s.replayID {
			close(s.replayDone)
			s.replayDone = nil

			return nil, nil, ""
		}

		if method, ok := s.editorPending[m.ID()]; ok {
			delete(s.editorPending, m.ID())

			if method == protocol.MethodInitialize {
				s.initAnswered = true
				notice, s.notice = s.notice, ""
			}
		}

		return msg, nil, notice
	case *jsonrpc2.Call:
		method := strings.Clone(m.Method())

		if method == protocol.MethodClientRegisterCapability {
			ids := registrationIDs(m.Params())
			if len(ids) > 0 && s.allRegistered(ids) {
				// A restarted server registering what the editor holds
				// from the first: registering an id twice is an error to
				// an editor.
				return nil, jsonrpc2.NewResponse(m.ID(), jsonrpc2.RawMessage("null"), nil), ""
			}

			s.serverSeq++
			wireID := jsonrpc2.NewStringID(fmt.Sprintf("clif-srv-%d-%d", gen, s.serverSeq))
			s.registering[wireID] = ids
			s.serverPending[wireID] = pendingServerCall{gen: gen, origID: m.ID()}

			return jsonrpc2.NewCall(wireID, method, clone(m.Params())), nil, ""
		}

		s.serverSeq++
		wireID := jsonrpc2.NewStringID(fmt.Sprintf("clif-srv-%d-%d", gen, s.serverSeq))

		if method == protocol.MethodWorkspaceConfiguration && asksForSettings(m.Params()) {
			s.configuring[wireID] = true
		}

		s.serverPending[wireID] = pendingServerCall{gen: gen, origID: m.ID()}

		return jsonrpc2.NewCall(wireID, method, clone(m.Params())), nil, ""
	case *jsonrpc2.Notification:
		return jsonrpc2.NewNotification(strings.Clone(m.Method()), clone(m.Params())), nil, ""
	}

	return msg, nil, ""
}

// SettingsSection is the section of the editor's settings that is the
// server's: what its workspace/configuration asks for, and what a
// workspace/didChangeConfiguration carrying every server's settings names.
const SettingsSection = "clif"

// asksForSettings reports whether a workspace/configuration asks, first, for
// the server's own section.
func asksForSettings(params jsonrpc2.RawMessage) bool {
	var p struct {
		Items []struct {
			Section string `json:"section"`
		} `json:"items"`
	}

	return json.Unmarshal(params, &p) == nil && len(p.Items) > 0 && p.Items[0].Section == SettingsSection
}

// answeredSettings is the editor's answer to a workspace/configuration for the
// server's section, as the params of a workspace/didChangeConfiguration that
// carried it.
func answeredSettings(result jsonrpc2.RawMessage) (jsonrpc2.RawMessage, bool) {
	var items []jsontext.Value
	if json.Unmarshal(result, &items) != nil || len(items) == 0 {
		return nil, false
	}

	out, err := json.Marshal(map[string]any{"settings": map[string]jsontext.Value{SettingsSection: items[0]}})
	if err != nil {
		return nil, false
	}

	return out, true
}

// registrationIDs is the ids a client/registerCapability registers.
func registrationIDs(params jsonrpc2.RawMessage) []string {
	var p struct {
		Registrations []struct {
			ID string `json:"id"`
		} `json:"registrations"`
	}

	if json.Unmarshal(params, &p) != nil {
		return nil
	}

	ids := make([]string, 0, len(p.Registrations))
	for _, r := range p.Registrations {
		ids = append(ids, r.ID)
	}

	return ids
}

// allRegistered reports whether the editor accepted every one of ids from an
// earlier server; s.mu is held.
func (s *supervisor) allRegistered(ids []string) bool {
	for _, id := range ids {
		if !s.registered[id] {
			return false
		}
	}

	return true
}

// clone copies params out of the stream's read buffer, which the next Read
// reuses.
func clone(p jsonrpc2.RawMessage) jsonrpc2.RawMessage {
	if p == nil {
		return nil
	}

	return append(jsonrpc2.RawMessage(nil), p...)
}
