//go:build !wasip1

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode"

	"github.com/cfmleditor/clif/internal/cfdap"
	"github.com/cfmleditor/clif/internal/cfdebug"
	"github.com/cfmleditor/clif/internal/cfdebug/dapsession"
	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/daemon"
)

// debugFlags are clif debug's options.
type debugFlags struct {
	addr   string
	maps   []cfdebug.PathMap
	roots  []string
	breaks []string
	opts   cfdebug.Options
	engine string
	// connect is Lucee's debugger, "host:port", either part optional.
	connect          string
	secret           string
	listen           string
	dap              bool
	allowNonLoopback bool
}

// projectEngine is the cfmlEngine the .clif.json above the working directory
// declares, or "".
func projectEngine() string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}

	return projectEngineAt(cwd)
}

func projectEngineAt(dir string) string {
	cfg, _ := daemon.FindConfig(dir)
	if cfg == nil {
		return ""
	}

	return cfg.Resolved().CFMLEngine
}

// projectPathMaps are the path mappings the "debugger" block of the .clif.json
// above dir declares.
func projectPathMaps(dir string) []cfdebug.PathMap {
	cfg, _ := daemon.FindConfig(dir)
	if cfg == nil {
		return nil
	}

	var out []cfdebug.PathMap
	for _, m := range cfg.Resolved().DebuggerPathMaps {
		out = append(out, cfdebug.PathMap{Remote: m.Remote, Local: m.Local})
	}

	return out
}

func cmdDebug(args []string) {
	fl := parseDebugFlags(args)

	// What the project's .clif.json says about where it is on the server
	// follows whatever the command line or the editor names.
	if cwd, err := os.Getwd(); err == nil {
		defaults := projectPathMaps(cwd)
		fl.maps = append(fl.maps, defaults...)
		cfdap.DefaultPathMaps = defaults
	}

	// The project's cfmlEngine, unless --engine says otherwise. Debugging is
	// engine-specific: a project on another engine is told so before any
	// connection is made.
	if fl.engine == "" {
		fl.engine = projectEngine()
	}

	fl.opts.Engine = cfdebug.DeclaredEngine(fl.engine)

	// Lucee has its own debugger; --dap hands the editor to it.
	if fl.dap && fl.opts.Engine == cfdebug.EngineLucee {
		if err := cfdap.Proxy(os.Stdin, os.Stdout, cfdap.LuceeAddr(fl.connect)); err != nil {
			fmt.Fprintf(os.Stderr, "clif debug --dap: %v\n", err)
			os.Exit(1)
		}

		return
	}

	// Lucee at the prompt is a DAP client to its own debugger, below.
	if fl.opts.Engine != cfdebug.EngineLucee {
		if err := cfdebug.CheckEngine(fl.opts.Engine, cfdebug.EngineUnknown); err != nil {
			fmt.Fprintf(os.Stderr, "clif debug: %v\n", err)
			os.Exit(1)
		}
	}

	if fl.dap && fl.listen != "" {
		if err := listenDAP(&fl); err != nil {
			fmt.Fprintf(os.Stderr, "clif debug --dap --listen: %v\n", err)
			os.Exit(1)
		}

		return
	}

	if fl.dap {
		// stdout carries the protocol, so nothing else may write to it.
		if err := cfdap.Serve(os.Stdin, os.Stdout, fl.engine); err != nil {
			fmt.Fprintf(os.Stderr, "clif debug --dap: %v\n", err)
			os.Exit(1)
		}

		return
	}

	if err := runDebug(&fl); err != nil {
		hint := debugAttachHint
		if fl.opts.Engine == cfdebug.EngineLucee {
			hint = debugLuceeHint
		}

		fmt.Fprintf(os.Stderr, "clif debug: %v\n%s", err, hint)
		os.Exit(1)
	}
}

// validateDAPListenAddr checks that raw is a valid host:port and, unless
// allowNonLoopback is true, restricts it to loopback addresses so an
// unauthenticated DAP server (which grants JDWP code execution) is not
// accidentally exposed on the network.
func validateDAPListenAddr(raw string, allowNonLoopback bool) (string, error) {
	addr := strings.TrimSpace(raw)

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid --listen address %q: %w", raw, err)
	}

	if allowNonLoopback {
		return net.JoinHostPort(host, port), nil
	}

	if host == "" {
		return "", fmt.Errorf("refusing wildcard --listen address %q (use 127.0.0.1:%s or pass --allow-non-loopback)", raw, port)
	}

	if !strings.EqualFold(host, "localhost") {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return "", fmt.Errorf("refusing non-loopback --listen address %q (pass --allow-non-loopback to override)", raw)
		}
	}

	return net.JoinHostPort(host, port), nil
}

// listenDAP serves DAP on a TCP address to one client, attached to the JDWP
// address given as the positional argument (default localhost:5005). It is how
// a client that dials a debug adapter, as Lucee's is dialled, reaches clif's
// own. The adapter lets whoever connects run code in the server, as JDWP does:
// non-loopback addresses are refused unless --allow-non-loopback is set.
func listenDAP(fl *debugFlags) error {
	addr, err := validateDAPListenAddr(fl.listen, fl.allowNonLoopback)
	if err != nil {
		return err
	}

	var lc net.ListenConfig

	ln, err := lc.Listen(context.Background(), "tcp", addr)
	if err != nil {
		return err
	}

	defer func() { _ = ln.Close() }()

	if ta, ok := ln.Addr().(*net.TCPAddr); ok && !ta.IP.IsLoopback() {
		if !fl.allowNonLoopback {
			return fmt.Errorf("refusing non-loopback --listen address %s (pass --allow-non-loopback to override)", ln.Addr())
		}

		fmt.Fprintf(os.Stderr, "clif debug: warning: %s is not a loopback address, and whoever connects first can run code in the server\n", ln.Addr())
	}

	fmt.Fprintf(os.Stderr, "clif debug: DAP on %s, attaching to JDWP at %s\n", ln.Addr(), fl.addr)

	conn, err := ln.Accept()
	if err != nil {
		return err
	}

	defer func() { _ = conn.Close() }()

	return cfdap.ServeConn(conn, fl.addr, fl.engine)
}

// runDebug attaches, runs the prompt until it ends, and detaches. It fills
// in fl.opts, which cmdDebug's own flags are for.
func runDebug(fl *debugFlags) error {
	r := &debugREPL{out: os.Stdout, prompt: "(clif debug) "}
	fl.opts.OnEvent = r.onEvent
	fl.opts.PathMaps, fl.opts.SourceRoots = fl.maps, fl.roots

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var (
		s    cfdebug.Debugger
		addr = fl.addr
		err  error
	)

	if fl.opts.Engine == cfdebug.EngineLucee {
		addr = cfdap.LuceeAddr(fl.connect)

		secret := fl.secret
		if secret != "" {
			fmt.Fprintln(os.Stderr, "clif debug: warning: --secret is visible in process listings; prefer the LUCEE_DAP_SECRET environment variable")
		} else {
			secret = os.Getenv("LUCEE_DAP_SECRET")
		}

		s, err = dapsession.Attach(ctx, &dapsession.Options{
			Addr: addr, Secret: secret, PathMaps: fl.maps, SourceRoots: fl.roots,
			OnEvent: r.onEvent, Engine: cfdebug.EngineLucee,
		})
	} else {
		s, err = cfdebug.Attach(ctx, addr, &fl.opts)
	}

	if err != nil {
		return fmt.Errorf("cannot attach to %s: %w", addr, err)
	}

	r.mu.Lock()
	r.s = s
	r.mu.Unlock()
	r.printf("Attached to %s at %s", s.VM(), addr)

	if n := s.CompiledTemplates(); n > 0 {
		r.printf("; %d compiled templates loaded", n)
	}

	r.printf(".\n")

	for _, b := range fl.breaks {
		r.exec("break " + b)
	}

	r.run(ctx, os.Stdin)
	s.Detach()
	r.printf("Detached; the server is running normally.\n")

	return nil
}

const debugLuceeHint = `
Lucee's debugger must be installed and listening (Lucee 7.1+: the Extension Debugger, with
LUCEE_DAP_SECRET set and LUCEE_DAP_PORT, default 10000). Pass the secret with
LUCEE_DAP_SECRET (preferred) or --secret, and the address with --connect host:port.
`

const debugAttachHint = `
Start ColdFusion with the JDWP agent, for example in cfusion/bin/jvm.config:
  java.args=... -agentlib:jdwp=transport=dt_socket,server=y,suspend=n,address=127.0.0.1:5005
then restart it. (ColdFusion Administrator's Debugger Settings can set this up too.)
`

func parseDebugFlags(args []string) debugFlags {
	fl := debugFlags{addr: "localhost:5005"}

	var rest []string

	for i := 0; i < len(args); i++ {
		a := args[i]

		needValue := func() string {
			if i+1 >= len(args) {
				fmt.Fprintf(os.Stderr, "%s needs a value\n\n%s", a, debugUsage)
				os.Exit(1)
			}

			i++

			return args[i]
		}

		switch a {
		case "--map":
			remote, local, ok := strings.Cut(needValue(), "=")
			if !ok {
				fmt.Fprintf(os.Stderr, "--map takes <server-path>=<local-path>\n\n%s", debugUsage)
				os.Exit(1)
			}

			fl.maps = append(fl.maps, cfdebug.PathMap{Remote: remote, Local: local})
		case "--src":
			fl.roots = append(fl.roots, needValue())
		case "--break", "-b":
			fl.breaks = append(fl.breaks, needValue())
		case "--suspend-all":
			fl.opts.SuspendAll = true
		case "--java":
			fl.opts.JavaFrames = true
		case "--engine":
			e, ok := config.NormalizeCFMLEngine(needValue())
			if !ok || e == "" {
				fmt.Fprintf(os.Stderr, "--engine takes adobe or lucee\n\n%s", debugUsage)
				os.Exit(1)
			}

			fl.engine = e
		case "--listen":
			fl.listen = needValue()
		case "--allow-non-loopback":
			fl.allowNonLoopback = true
		case "--secret":
			fl.secret = needValue()
		case "--connect":
			fl.connect = needValue()
		case "--trace":
			cfdap.TracePath = needValue()
		case "--dap":
			fl.dap = true
		default:
			rest = append(rest, positionalOr(a, debugUsage, 1))
		}
	}

	if len(rest) > 1 {
		fmt.Fprint(os.Stderr, debugUsage)
		os.Exit(1)
	}

	if len(rest) == 1 {
		fl.addr = debugAddr(rest[0])
	}

	return fl
}

// debugAddr accepts host:port or a bare port.
func debugAddr(a string) string {
	if _, err := strconv.Atoi(a); err == nil {
		return "localhost:" + a
	}

	return a
}

// debugREPL is clif debug's command loop. It tracks a current thread and
// frame, which stops set and commands read.
type debugREPL struct {
	out    io.Writer
	s      cfdebug.Debugger
	prompt string
	mu     sync.Mutex
	thread cfdebug.ThreadID
	frame  int
	outMu  sync.Mutex
	// running is set by a command that resumed the last stopped thread: the
	// next prompt comes with the stop that ends the run, not before it.
	running bool
}

func (r *debugREPL) session() cfdebug.Debugger {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.s
}

func (r *debugREPL) printf(format string, a ...any) {
	r.outMu.Lock()
	defer r.outMu.Unlock()

	_, _ = io.WriteString(r.out, printable(fmt.Sprintf(format, a...)))
}

// printable shows control characters as escapes, but for a new line and a tab.
// What the server's variables hold is printed, and a request can put anything
// in one: a terminal's own commands are not to reach the terminal.
func printable(s string) string {
	bad := func(c rune) bool { return c != '\n' && c != '\t' && unicode.IsControl(c) }

	if !strings.ContainsFunc(s, bad) {
		return s
	}

	var b strings.Builder

	for _, c := range s {
		if bad(c) {
			b.WriteString(strings.Trim(strconv.QuoteRune(c), "'"))
		} else {
			b.WriteRune(c)
		}
	}

	return b.String()
}

func (r *debugREPL) onEvent(e cfdebug.Event) {
	switch e.Kind {
	case cfdebug.EventStopped:
		r.mu.Lock()
		r.thread, r.frame = e.Stop.Thread, e.Stop.Frame
		r.mu.Unlock()

		r.printf("\n%s%s", r.describeStop(e.Stop), r.prompt)
	case cfdebug.EventBreakpointResolved, cfdebug.EventExited, cfdebug.EventMessage:
		r.printf("\n%s\n%s", e.Message, r.prompt)
	}
}

func (r *debugREPL) describeStop(st *cfdebug.Stop) string {
	var b strings.Builder

	switch st.Reason {
	case "breakpoint":
		// A debugger that does not say which breakpoint hit leaves the number 0.
		if st.Breakpoint == 0 {
			b.WriteString("* Breakpoint")
		} else {
			fmt.Fprintf(&b, "* Breakpoint %d", st.Breakpoint)
		}
	case "step":
		b.WriteString("* Step")
	case "pause":
		b.WriteString("* Paused")
	case "data breakpoint":
		fmt.Fprintf(&b, "* Data breakpoint %d", st.Breakpoint)
	default:
		b.WriteString("* Exception")
	}

	fmt.Fprintf(&b, " in thread %q\n", st.ThreadName)

	if st.ConditionError != "" {
		fmt.Fprintf(&b, "  (stopped because the condition failed: %s)\n", st.ConditionError)
	}

	if st.Exception != "" {
		fmt.Fprintf(&b, "  %s\n", st.Exception)
	}

	if st.Detail != "" {
		fmt.Fprintf(&b, "  %s\n", st.Detail)
	}

	loc := st.Location

	if st.Frame != 0 {
		if s := r.session(); s != nil {
			if frames, err := s.Frames(st.Thread); err == nil && st.Frame < len(frames) {
				verb := "thrown in"
				if st.Reason == "pause" {
					verb = "stopped in"
				}

				fmt.Fprintf(&b, "  %s %s; nearest CFML frame #%d:\n", verb, loc, st.Frame)
				loc = frames[st.Frame].Location
			}
		}
	}

	fmt.Fprintf(&b, "  at %s\n", loc)
	b.WriteString(r.snippet(loc, loc.Line, 2))

	return b.String()
}

// snippet shows source lines around line, marking it, when the file can be
// found locally.
func (r *debugREPL) snippet(loc cfdebug.Location, line, around int) string {
	s := r.session()
	if s == nil {
		return ""
	}

	local := s.LocalPath(loc.Source)
	if local == "" || line < 1 {
		return ""
	}

	lines, err := s.SourceLines(local)
	if err != nil {
		return ""
	}

	var b strings.Builder

	for n := max(1, line-around); n <= min(len(lines), line+around); n++ {
		mark := "  "
		if n == loc.Line {
			mark = "=>"
		}

		fmt.Fprintf(&b, "  %s %4d  %s\n", mark, n, lines[n-1])
	}

	return b.String()
}

func (r *debugREPL) run(ctx context.Context, in io.Reader) {
	lines := make(chan string)
	done := make(chan struct{})

	defer close(done)

	go func() {
		defer close(lines)

		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)

		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-done:
				return
			}
		}

		if err := sc.Err(); err != nil {
			r.printf("input error: %v\n", err)
		}
	}()

	for {
		if !r.takeRunning() {
			r.printf("%s", r.prompt)
		}

		select {
		case <-ctx.Done():
			r.printf("\n")

			return
		case <-r.s.Done():
			return
		case line, ok := <-lines:
			if !ok {
				r.printf("\n")

				return
			}

			if r.exec(line) {
				return
			}
		}
	}
}

func (r *debugREPL) takeRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	running := r.running
	r.running = false

	return running
}

// cur returns the current thread and frame.
func (r *debugREPL) cur() (cfdebug.ThreadID, int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.thread, r.frame
}

func (r *debugREPL) setCur(t cfdebug.ThreadID, frame int) {
	r.mu.Lock()
	r.thread, r.frame = t, frame
	r.mu.Unlock()
}

type debugCommand struct {
	run  func(r *debugREPL, arg string) error
	help string
}

var errQuit = errors.New("quit")

// exec runs one command line and reports whether the session should end.
func (r *debugREPL) exec(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}

	name, arg, _ := strings.Cut(line, " ")
	arg = strings.TrimSpace(arg)

	cmd, ok := debugCommands()[strings.ToLower(name)]
	if !ok {
		r.printf("unknown command %q; type help\n", name)

		return false
	}

	err := cmd.run(r, arg)
	if errors.Is(err, errQuit) {
		return true
	}

	if err != nil {
		r.printf("%v\n", err)
	}

	return false
}
