package resolve

import (
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
)

// handlerParses counts the parses handlerParse runs, for the test that holds
// a self-referring file to a few of them.
var (
	handlerParses       atomic.Int64
	activeHandlerParses atomic.Int64
)

// A handler parse asks this resolver what functions return, and answering can
// need the parse of the very file being parsed: Preside's PageTypesService
// returns an element of what _getRegisteredPageTypes() returns, reading that
// function's body takes the file's parse (fnBody, builtCollectionElement), and
// that parse types `getPageType( id )` by asking getPageType's return again.
// The file is cached only once its parse finishes, so each ask parsed it anew:
// a 50-line cut of that file took ten seconds and the whole checkout never
// finished. A parse asked for while the same goroutine is already parsing that
// file is the plain parse instead (as elementReturn reads it), which holds the
// text, its scopes and its declarations, and asks nothing.
//
// Which parse a lookup answers from must not depend on which file the scan
// happened to reach first, or the report changes between runs. A parse is
// therefore cached only when everything it read was its own: one that met an
// outer file's parse in progress, and so read that file's plain parse, is used
// by the parse that asked for it and then dropped. What is cached is always the
// file parsed with itself at the root, whoever asked.

// handlerParseFrame is one handler parse in progress on a goroutine.
type handlerParseFrame struct {
	key string
	// borrowed is set when the parse, or one it started, met a file further
	// out on the goroutine that was still being parsed.
	borrowed bool
}

var handlerParsing = struct {
	sync.Mutex
	stacks    map[uint64][]*handlerParseFrame
	reentries map[uint64]uint64
}{
	stacks:    map[uint64][]*handlerParseFrame{},
	reentries: map[uint64]uint64{},
}

// enterHandlerParse records that the current goroutine starts parsing key. It
// reports nil and true when the goroutine is already parsing key, marking
// every parse begun since as having read an unfinished file.
func enterHandlerParse(key string) (*handlerParseFrame, bool) {
	id := goroutineID()

	handlerParsing.Lock()
	defer handlerParsing.Unlock()

	stack := handlerParsing.stacks[id]

	for i, f := range slices.Backward(stack) {
		if f.key != key {
			continue
		}

		for _, f := range stack[i+1:] {
			f.borrowed = true
		}

		handlerParsing.reentries[id]++

		return nil, true
	}

	frame := &handlerParseFrame{key: key}
	handlerParsing.stacks[id] = append(stack, frame)

	activeHandlerParses.Add(1)

	return frame, false
}

// leaveHandlerParse records that the current goroutine finished frame's parse.
func leaveHandlerParse(frame *handlerParseFrame) {
	id := goroutineID()

	handlerParsing.Lock()
	defer handlerParsing.Unlock()

	activeHandlerParses.Add(-1)

	stack := handlerParsing.stacks[id]
	if n := len(stack); n > 0 && stack[n-1] == frame {
		stack = stack[:n-1]
	}

	if len(stack) == 0 {
		delete(handlerParsing.stacks, id)
		delete(handlerParsing.reentries, id)

		return
	}

	handlerParsing.stacks[id] = stack
}

// inHandlerParse reports whether the current goroutine is inside a handler or
// scan parse. Callers that spawn worker goroutines (parseCallers) run inline
// while this holds so the goroutine's parse stack and flight ownership stay
// visible to reentry and deadlock checks.
func inHandlerParse() bool {
	if activeHandlerParses.Load() == 0 {
		return false
	}

	id := goroutineID()

	handlerParsing.Lock()
	defer handlerParsing.Unlock()

	return len(handlerParsing.stacks[id]) > 0
}

// reentryMark snapshots whether the current goroutine's handler parse has
// already read a reentrant plain parse, and how many reentries had occurred
// before a cacheable computation began.
type reentryMark struct {
	reentries uint64
	borrowed  bool
}

func markHandlerReentry() reentryMark {
	if activeHandlerParses.Load() == 0 {
		return reentryMark{}
	}

	id := goroutineID()

	handlerParsing.Lock()
	defer handlerParsing.Unlock()

	stack := handlerParsing.stacks[id]

	return reentryMark{
		reentries: handlerParsing.reentries[id],
		borrowed:  len(stack) > 0 && stack[len(stack)-1].borrowed,
	}
}

// tainted reports whether a computation started at m observed a reentrant
// plain parse — either because it was already inside a borrowed parse frame or
// because a new reentry occurred during the computation. Tainted answers depend
// on which file sat at the root of the parse and must not populate shared
// caches.
func (m reentryMark) tainted() bool {
	if m.borrowed {
		return true
	}

	if activeHandlerParses.Load() == 0 {
		return false
	}

	id := goroutineID()

	handlerParsing.Lock()
	defer handlerParsing.Unlock()

	stack := handlerParsing.stacks[id]

	return handlerParsing.reentries[id] != m.reentries || len(stack) > 0 && stack[len(stack)-1].borrowed
}

// goroutineID is the running goroutine's number, read from the header of its
// stack trace ("goroutine 18 [running]:"). It is asked only when a handler
// parse misses the cache, once per file.
func goroutineID() uint64 {
	var buf [64]byte

	n := runtime.Stack(buf[:], false)

	const prefix = "goroutine "

	var id uint64

	for _, c := range buf[min(len(prefix), n):n] {
		if c < '0' || c > '9' {
			break
		}

		id = id*10 + uint64(c-'0')
	}

	return id
}
