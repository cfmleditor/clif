package cfdebug

import "errors"

// ErrUnsupported is returned by a debugger that cannot do what was asked: the
// engine's debugger has no such feature (Lucee's has no JVM locals, say).
var ErrUnsupported = errors.New("not supported by this engine's debugger")

// BreakpointOptions are what a breakpoint carries besides its place.
type BreakpointOptions struct {
	// Condition is a CFML expression; the breakpoint stops only where it holds.
	Condition string
	// HitCondition counts the times the condition held: "5" stops on the fifth,
	// and ">= 5", "> 5", "< 5", "<= 5", "== 5" and "% 3" (every third) say more.
	HitCondition string
	// LogMessage makes it a logpoint: it writes the message, with each
	// {expression} in it filled from the frame, and does not stop.
	LogMessage string
}

// Debugger is what a frontend (the prompt, the MCP tools) needs of a debugger,
// whichever engine's. *Session is Adobe ColdFusion's, reading the JVM over
// JDWP; the dapsession package's is another engine's, speaking DAP to that
// engine's own debugger.
type Debugger interface {
	// Server.
	VM() string
	Engine() Engine
	CompiledTemplates() int
	Done() <-chan struct{}
	Detach()
	// Breakpoints and exceptions.
	SetBreakpoint(file string, line int, cond string) (BreakpointInfo, error)
	SetBreakpointWith(file string, line int, o BreakpointOptions) (BreakpointInfo, error)
	SetFunctionBreakpoint(name string, o BreakpointOptions) (BreakpointInfo, error)
	Breakpoints() []BreakpointInfo
	DeleteBreakpoint(id int) int
	CatchException(class string) error
	ClearCatches() int
	// Running and stopped threads.
	Threads() ([]ThreadInfo, error)
	Stopped() []Stop
	Continue(t ThreadID) error
	ContinueAll() int
	Pause(t ThreadID) error
	Step(t ThreadID, kind StepKind) error
	// A stopped thread's state.
	Frames(t ThreadID) ([]Frame, error)
	Scope(t ThreadID, frame int, name string) (Variable, error)
	Children(t ThreadID, ref uint64, limit int) ([]Variable, error)
	Evaluate(t ThreadID, frame int, expr string) (Variable, error)
	SetValue(t ThreadID, frame int, expr, value string) error
	Locals(t ThreadID, frame int) ([]Variable, error)
	Dump(t ThreadID, v *Variable, depth int) (string, error)
	// Source.
	CompiledClasses(filter string) []ClassInfo
	LocalPath(src string) string
	SourceLines(local string) ([]string, error)
}

var _ Debugger = (*Session)(nil)
