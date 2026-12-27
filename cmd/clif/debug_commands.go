//go:build !wasip1

package main

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

// debugCommands is clif debug's command table, aliases included.
func debugCommands() map[string]debugCommand {
	cmds := map[string]debugCommand{
		"break":       {(*debugREPL).cmdBreak, "break <file>:<line> | function <name> [if <expr>] [hit <n>] [log <message>]  set a breakpoint, on a line or a function; hit stops on the nth, log writes {expr}s without stopping"},
		"delete":      {(*debugREPL).cmdDelete, "delete <id>|all     remove breakpoints"},
		"breakpoints": {(*debugREPL).cmdBreakpoints, "breakpoints         list breakpoints"},
		"continue":    {(*debugREPL).cmdContinue, "continue [all]      resume the current (or every) stopped thread"},
		"pause":       {(*debugREPL).cmdPause, "pause [name|id]     stop a running request where it is (no argument: the only running one)"},
		"next":        {stepCommand(cfdebug.StepOver), "next                step over to the next line"},
		"step":        {stepCommand(cfdebug.StepInto), "step                step into a call (an include, a function, a component)"},
		"out":         {stepCommand(cfdebug.StepOut), "out                 run until the current function returns"},
		"threads":     {(*debugREPL).cmdThreads, "threads [all]       list stopped threads (all: every thread; * stopped, > running)"},
		"thread":      {(*debugREPL).cmdThread, "thread <n>          switch to stopped thread n"},
		"bt":          {(*debugREPL).cmdBacktrace, "bt [all]            CFML stack trace (all: Java frames too)"},
		"frame":       {(*debugREPL).cmdFrame, "frame <n>           select a frame"},
		"up":          {frameMove(1), "up                  select the caller's frame"},
		"down":        {frameMove(-1), "down                select the callee's frame"},
		"list":        {(*debugREPL).cmdList, "list [line]         show source around the current line"},
		"print":       {(*debugREPL).cmdPrint, "print <expr>        show a value: url.id, variables.user.name, local.items[1]"},
		"dump":        {(*debugREPL).cmdDump, "dump <expr> [depth] show a value and what it holds (default depth 2)"},
		"scopes":      {(*debugREPL).cmdScopes, "scopes              summarise the CF scopes in this frame"},
		"locals":      {(*debugREPL).cmdLocals, "locals              JVM locals or arguments of this frame"},
		"set":         {(*debugREPL).cmdSet, "set <expr> = <value> assign a struct key or array element: 5 is a number, true a boolean, \"5\" or text a string"},
		"watch":       {(*debugREPL).cmdWatch, "watch <expr> [if <expr>] [hit <n>]  stop where a variable changes (no argument: list); unwatch <id>|all removes"},
		"unwatch":     {(*debugREPL).cmdUnwatch, ""},
		"catch":       {(*debugREPL).cmdCatch, "catch <class>|off   stop when an exception of a Java class is thrown"},
		"templates":   {(*debugREPL).cmdTemplates, "templates [filter]  list the compiled templates the server has loaded"},
		"help":        {(*debugREPL).cmdHelp, "help                this list"},
		"quit":        {func(*debugREPL, string) error { return errQuit }, "quit                detach, resuming everything, and exit"},
	}

	for alias, name := range map[string]string{
		"b": "break", "d": "delete", "bl": "breakpoints", "c": "continue", "n": "next",
		"s": "step", "finish": "out", "t": "threads", "where": "bt", "f": "frame",
		"l": "list", "p": "print", "q": "quit", "exit": "quit", "detach": "quit", "?": "help",
	} {
		c := cmds[name]
		c.help = ""
		cmds[alias] = c
	}

	return cmds
}

func (r *debugREPL) cmdHelp(string) error {
	var lines []string

	for _, c := range debugCommands() {
		if c.help != "" {
			lines = append(lines, "  "+c.help)
		}
	}

	sort.Strings(lines)
	r.printf("%s\n\nAliases: b d bl c n s finish t where f l p q.\n"+
		"Expressions are CFML paths, looked up case-insensitively; an unscoped name is\n"+
		"searched as CFML does (local, arguments, variables, cgi, url, form, cookie).\n", strings.Join(lines, "\n"))

	return nil
}

// splitBreak reads "<file>:<line> [if <cond>]". The line is after the last
// colon, so a Windows drive letter survives.
func splitBreak(arg string) (file string, line int, cond string, err error) {
	spec, cond, _ := strings.Cut(arg, " if ")
	spec = strings.TrimSpace(spec)

	i := strings.LastIndex(spec, ":")
	if i < 0 {
		line, err = strconv.Atoi(spec)
		if err != nil {
			return "", 0, "", errors.New("usage: break <file>:<line> [if <condition>]")
		}

		return "", line, strings.TrimSpace(cond), nil
	}

	line, err = strconv.Atoi(spec[i+1:])
	if err != nil {
		return "", 0, "", fmt.Errorf("%q is not a line number", spec[i+1:])
	}

	return spec[:i], line, strings.TrimSpace(cond), nil
}

// cutFunctionPrefix reports whether a break command names a function
// (`function getName`, `fn User.getName`), and what follows the word.
func cutFunctionPrefix(rest string) (string, bool) {
	for _, w := range []string{"function ", "fn "} {
		if after, ok := strings.CutPrefix(strings.TrimSpace(rest), w); ok {
			return strings.TrimSpace(after), true
		}
	}

	return "", false
}

// splitBreakOptions peels `hit <n>` and `log <message>` off a break command,
// in that order after any `if`; what is left is splitBreak's. A word is only
// a keyword where it cannot be part of a condition: `hit` must be followed by
// a hit condition (digits and > < = %), and `log` is taken after an `if` only
// when its message is quoted (break a.cfm:3 if x eq 1 log "x is {x}").
func splitBreakOptions(arg string) (rest string, o cfdebug.BreakpointOptions) {
	rest = arg

	if i := strings.Index(rest, " log "); i >= 0 {
		msg := strings.TrimSpace(rest[i+len(" log "):])
		quoted := len(msg) >= 2 && msg[0] == '"' && msg[len(msg)-1] == '"'

		if quoted {
			msg = msg[1 : len(msg)-1]
		}

		if quoted || !strings.Contains(rest[:i], " if ") || hitSuffix(rest[:i]) {
			o.LogMessage, rest = msg, rest[:i]
		}
	}

	if i := strings.LastIndex(rest, " hit "); i >= 0 {
		n := strings.TrimSpace(rest[i+len(" hit "):])
		if n != "" && strings.Trim(n, "0123456789<>=% ") == "" {
			o.HitCondition, rest = n, rest[:i]
		}
	}

	return rest, o
}

// hitSuffix reports whether s ends in a ` hit <hit condition>` clause.
func hitSuffix(s string) bool {
	_, after, ok := strings.CutLast(s, " hit ")
	if !ok {
		return false
	}

	n := strings.TrimSpace(after)

	return n != "" && strings.Trim(n, "0123456789<>=% ") == ""
}

func (r *debugREPL) cmdBreak(arg string) error {
	rest, opts := splitBreakOptions(arg)

	// break function User.getName [if <expr>] ...: a component's function, at
	// its first statement, wherever it is called from.
	if name, ok := cutFunctionPrefix(rest); ok {
		spec, cond, _ := strings.Cut(name, " if ")
		opts.Condition = strings.TrimSpace(cond)

		bi, err := r.s.SetFunctionBreakpoint(strings.TrimSpace(spec), opts)
		if err != nil {
			return err
		}

		if len(bi.Sources) == 0 {
			r.printf("Breakpoint %d on function %s, pending until its component is compiled\n", bi.ID, spec)
		} else {
			r.printf("Breakpoint %d on function %s at %s:%d\n", bi.ID, spec, bi.File, bi.ActualLine)
		}

		return nil
	}

	file, line, cond, err := splitBreak(rest)
	if err != nil {
		return err
	}

	opts.Condition = cond

	if file == "" { // "break 12": the current template
		loc, err := r.currentLocation()
		if err != nil {
			return errors.New("not stopped: give the template, as break <file>:<line>")
		}

		file = loc.Source
	}

	bi, err := r.s.SetBreakpointWith(file, line, opts)
	if err != nil {
		return err
	}

	switch {
	case len(bi.Sources) == 0:
		r.printf("Breakpoint %d at %s:%d, pending until the template is compiled\n", bi.ID, file, line)
	case r.s.Engine() == cfdebug.EngineLucee:
		// The Adobe session reports each template it resolves in; Lucee's
		// debugger only answers.
		r.printf("Breakpoint %d at %s:%d\n", bi.ID, file, bi.ActualLine)
	}

	return nil
}

func (r *debugREPL) cmdDelete(arg string) error {
	id := 0

	if arg != "all" {
		n, err := strconv.Atoi(arg)
		if err != nil || n < 1 { // 0 would remove every one
			return errors.New("usage: delete <id>|all")
		}

		id = n
	}

	r.printf("Deleted %d breakpoint(s)\n", r.s.DeleteBreakpoint(id))

	return nil
}

func (r *debugREPL) cmdBreakpoints(string) error {
	bps := r.s.Breakpoints()
	if len(bps) == 0 {
		r.printf("No breakpoints.\n")

		return nil
	}

	for i := range bps {
		bp := &bps[i]

		where := "pending"
		if len(bp.Sources) > 0 {
			where = strings.Join(bp.Sources, ", ")
		}

		line := strconv.Itoa(bp.Line)
		if bp.ActualLine != bp.Line {
			line += "→" + strconv.Itoa(bp.ActualLine)
		}

		if bp.Function != "" {
			line = bp.Function + " @" + line
		}

		cond := ""
		if bp.Condition != "" {
			cond = " if " + bp.Condition
		}

		if bp.HitCondition != "" {
			cond += " hit " + bp.HitCondition
		}

		if bp.LogMessage != "" {
			cond += " log " + bp.LogMessage
		}

		r.printf("%3d  %s:%s%s  hits %d  [%s]\n", bp.ID, bp.File, line, cond, bp.Hits, where)
	}

	return nil
}

func (r *debugREPL) cmdContinue(arg string) error {
	if arg == "all" {
		r.printf("Resumed %d thread(s)\n", r.s.ContinueAll())

		return nil
	}

	t, _ := r.cur()
	if err := r.s.Continue(t); err != nil {
		return err
	}

	r.afterResume()

	return nil
}

// afterResume moves to another stopped thread, if one is waiting.
func (r *debugREPL) afterResume() {
	stops := r.s.Stopped()
	if len(stops) == 0 {
		r.mu.Lock()
		r.thread, r.frame, r.running = 0, 0, true
		r.mu.Unlock()

		return
	}

	last := &stops[len(stops)-1]
	r.setCur(last.Thread, last.Frame)
	r.printf("%d other thread(s) stopped; now in thread %q at %s\n", len(stops), last.ThreadName, last.Location)
}

func stepCommand(kind cfdebug.StepKind) func(*debugREPL, string) error {
	return func(r *debugREPL, _ string) error {
		t, _ := r.cur()
		if err := r.s.Step(t, kind); err != nil {
			return err
		}

		r.afterResume()

		return nil
	}
}

// cmdPause stops a running request: the thread named (or numbered), or the
// only one running.
func (r *debugREPL) cmdPause(arg string) error {
	ts, err := r.s.Threads()
	if err != nil {
		return err
	}

	var running []cfdebug.ThreadInfo

	for _, t := range ts {
		if t.Running {
			running = append(running, t)
		}
	}

	arg = strings.TrimSpace(arg)

	var pick []cfdebug.ThreadInfo

	for _, t := range running {
		if arg == "" || strings.Contains(strings.ToLower(t.Name), strings.ToLower(arg)) || strconv.FormatUint(uint64(t.ID), 10) == arg {
			pick = append(pick, t)
		}
	}

	// With no name, the requests being served come first: a scheduler worker
	// can look busy for a moment, and is still there to name.
	if arg == "" && len(pick) > 1 {
		var reqs []cfdebug.ThreadInfo

		for _, t := range pick {
			if strings.Contains(t.Name, "-exec-") {
				reqs = append(reqs, t)
			}
		}

		if len(reqs) > 0 {
			pick = reqs
		}
	}

	switch len(pick) {
	case 0:
		return errors.New("no running request matches; threads all shows what is running (marked >)")
	case 1:
		if err := r.s.Pause(pick[0].ID); err != nil {
			return err
		}

		r.printf("Pausing %s\n", pick[0].Name)

		return nil
	}

	r.printf("%d threads are running; say which to pause:\n", len(pick))

	for _, t := range pick {
		r.printf("  %s  (%d)\n", t.Name, t.ID)
	}

	return nil
}

func (r *debugREPL) cmdThreads(arg string) error {
	if arg == "all" {
		ts, err := r.s.Threads()
		if err != nil {
			return err
		}

		for _, t := range ts {
			mark := " "

			switch {
			case t.Stopped:
				mark = "*"
			case t.Running:
				mark = ">"
			}

			r.printf("%s %s\n", mark, t.Name)
		}

		return nil
	}

	stops := r.s.Stopped()
	if len(stops) == 0 {
		r.printf("No thread is stopped.\n")

		return nil
	}

	cur, _ := r.cur()

	for i := range stops {
		st := &stops[i]

		mark := " "
		if st.Thread == cur {
			mark = "*"
		}

		r.printf("%s %d  %-30q %s at %s\n", mark, i+1, st.ThreadName, st.Reason, st.Location)
	}

	return nil
}

func (r *debugREPL) cmdThread(arg string) error {
	n, err := strconv.Atoi(arg)
	stops := r.s.Stopped()

	if err != nil || n < 1 || n > len(stops) {
		return fmt.Errorf("usage: thread <1-%d>", len(stops))
	}

	r.setCur(stops[n-1].Thread, stops[n-1].Frame)
	r.printf("Thread %q at %s\n", stops[n-1].ThreadName, stops[n-1].Location)

	return nil
}

func (r *debugREPL) cmdBacktrace(arg string) error {
	t, cur := r.cur()

	frames, err := r.s.Frames(t)
	if err != nil {
		return err
	}

	hidden := 0

	for _, f := range frames {
		if !f.Location.CFML && arg != "all" {
			hidden++

			continue
		}

		mark := " "
		if f.Index == cur {
			mark = "*"
		}

		r.printf("%s #%-3d %s  (%s.%s)\n", mark, f.Index, f.Location, f.Location.Class, f.Location.Method)
	}

	if hidden > 0 {
		r.printf("  (%d Java frames hidden; bt all shows them)\n", hidden)
	}

	return nil
}

func (r *debugREPL) selectFrame(n int) error {
	t, _ := r.cur()

	frames, err := r.s.Frames(t)
	if err != nil {
		return err
	}

	if n < 0 || n >= len(frames) {
		return fmt.Errorf("no frame %d", n)
	}

	r.setCur(t, n)
	loc := frames[n].Location
	r.printf("#%d %s\n%s", n, loc, r.snippet(loc, loc.Line, 0))

	return nil
}

func (r *debugREPL) cmdFrame(arg string) error {
	n, err := strconv.Atoi(arg)
	if err != nil {
		return errors.New("usage: frame <n>")
	}

	return r.selectFrame(n)
}

// frameMove moves to the next CFML frame in a direction.
func frameMove(dir int) func(*debugREPL, string) error {
	return func(r *debugREPL, _ string) error {
		t, cur := r.cur()

		frames, err := r.s.Frames(t)
		if err != nil {
			return err
		}

		for i := cur + dir; i >= 0 && i < len(frames); i += dir {
			if frames[i].Location.CFML {
				return r.selectFrame(i)
			}
		}

		return errors.New("no further CFML frame that way")
	}
}

func (r *debugREPL) currentLocation() (cfdebug.Location, error) {
	t, cur := r.cur()

	frames, err := r.s.Frames(t)
	if err != nil {
		return cfdebug.Location{}, err
	}

	if cur >= len(frames) {
		return cfdebug.Location{}, errors.New("no such frame")
	}

	return frames[cur].Location, nil
}

func (r *debugREPL) cmdList(arg string) error {
	loc, err := r.currentLocation()
	if err != nil {
		return err
	}

	line := loc.Line
	if arg != "" {
		if line, err = strconv.Atoi(arg); err != nil {
			return errors.New("usage: list [line]")
		}
	}

	text := r.snippet(loc, line, 5)
	if text == "" {
		return fmt.Errorf("cannot find %s locally; use --map or --src", loc.Source)
	}

	r.printf("%s", text)

	return nil
}

func (r *debugREPL) cmdPrint(arg string) error {
	if arg == "" {
		return errors.New("usage: print <expr>")
	}

	t, frame := r.cur()

	v, err := r.s.Evaluate(t, frame, arg)
	if err != nil {
		return err
	}

	r.printf("%s = %s\n", v.Name, v.Value)

	return nil
}

func (r *debugREPL) cmdDump(arg string) error {
	f := strings.Fields(arg)
	if len(f) == 0 {
		return errors.New("usage: dump <expr> [depth]")
	}

	depth := 2

	if len(f) > 1 {
		if n, err := strconv.Atoi(f[len(f)-1]); err == nil {
			depth, f = n, f[:len(f)-1]
		}
	}

	t, frame := r.cur()

	v, err := r.s.Evaluate(t, frame, strings.Join(f, " "))
	if err != nil {
		return err
	}

	text, err := r.s.Dump(t, &v, depth)
	if err != nil {
		return err
	}

	r.printf("%s", text)

	return nil
}

func (r *debugREPL) cmdScopes(string) error {
	t, frame := r.cur()

	for _, name := range cfdebug.Scopes {
		v, err := r.s.Scope(t, frame, name)
		if err != nil {
			continue
		}

		r.printf("  %-12s %s\n", name, v.Value)
	}

	return nil
}

func (r *debugREPL) cmdLocals(string) error {
	t, frame := r.cur()

	vars, err := r.s.Locals(t, frame)
	if err != nil {
		return err
	}

	if len(vars) == 0 {
		r.printf("No JVM locals; try scopes, or print variables.\n")
	}

	for i := range vars {
		r.printf("  $%s = %s\n", vars[i].Name, vars[i].Value)
	}

	return nil
}

func (r *debugREPL) cmdSet(arg string) error {
	expr, value, ok := cutAssignment(arg)
	if !ok {
		return errors.New("usage: set <expr> = <value>")
	}

	// The value is a CFML literal as typed: quotes make it a string.
	value = strings.TrimSpace(value)

	t, frame := r.cur()
	if err := r.s.SetValue(t, frame, strings.TrimSpace(expr), value); err != nil {
		return err
	}

	return r.cmdPrint(strings.TrimSpace(expr))
}

// cutAssignment splits "<expr> = <value>" at the first = outside quotes: a key
// may hold one (x["a=b"] = 5).
func cutAssignment(arg string) (expr, value string, ok bool) {
	quote := byte(0)

	for i := range len(arg) {
		switch c := arg[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '=':
			return arg[:i], arg[i+1:], true
		}
	}

	return "", "", false
}

func (r *debugREPL) watcher() (cfdebug.Watcher, error) {
	w, ok := r.s.(cfdebug.Watcher)
	if !ok {
		return nil, errors.New("data breakpoints are not supported by this engine's debugger")
	}

	return w, nil
}

func (r *debugREPL) cmdWatch(arg string) error {
	w, err := r.watcher()
	if err != nil {
		return err
	}

	if strings.TrimSpace(arg) == "" {
		list := w.Watches()
		if len(list) == 0 {
			r.printf("No data breakpoints. watch <expr> sets one while a request is stopped.\n")
		}

		for i := range list {
			r.printf("%3d  %s = %s  changes %d\n", list[i].ID, list[i].Expr, list[i].Value, list[i].Changes)
		}

		return nil
	}

	rest, opts := splitBreakOptions(arg)
	if opts.LogMessage != "" {
		return errors.New("a data breakpoint stops; it takes no log message")
	}

	expr, cond, _ := strings.Cut(rest, " if ")
	opts.Condition = strings.TrimSpace(cond)

	t, frame := r.cur()

	info, err := w.SetWatch(t, frame, strings.TrimSpace(expr), opts)
	if err != nil {
		return err
	}

	if info.Value == "" {
		r.printf("Watching %s (%d): it does not exist yet; stops when it is set\n", info.Expr, info.ID)
	} else {
		r.printf("Watching %s (%d), now %s\n", info.Expr, info.ID, info.Value)
	}

	return nil
}

func (r *debugREPL) cmdUnwatch(arg string) error {
	w, err := r.watcher()
	if err != nil {
		return err
	}

	id := 0

	if arg != "all" {
		n, err := strconv.Atoi(arg)
		if err != nil || n < 1 {
			return errors.New("usage: unwatch <id>|all")
		}

		id = n
	}

	r.printf("Removed %d data breakpoint(s)\n", w.DeleteWatch(id))

	return nil
}

func (r *debugREPL) cmdCatch(arg string) error {
	switch arg {
	case "":
		return errors.New("usage: catch <java.exception.Class>|off")
	case "off":
		r.printf("Cleared %d catchpoint(s)\n", r.s.ClearCatches())

		return nil
	}

	if err := r.s.CatchException(arg); err != nil {
		return err
	}

	r.printf("Stopping on %s and its subclasses\n", arg)

	return nil
}

func (r *debugREPL) cmdTemplates(arg string) error {
	cls := r.s.CompiledClasses(arg)
	for _, c := range cls {
		r.printf("  %s  (%s)\n", c.Source, c.Class)
	}

	r.printf("%d compiled template class(es)\n", len(cls))

	return nil
}
