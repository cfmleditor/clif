package parser

import (
	"fmt"
	"hash/maphash"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
)

// Argument represents a parameter of a user-defined function.
type Argument struct {
	Name      string
	Type      string // empty if untyped
	Hint      string // hint attribute value (used as supplemental type when Type is generic)
	Component string // inferred setter dependency; separate from the declared CFML type
	Required  bool
	// Default is the argument's default value as a CFML expression, `1`, `"x"`,
	// `[]`, `now()`; nil when it has none. A tag's default="..." is read into
	// the same spelling (tagDefaultExpression). A pointer, not a string: most
	// arguments have none, and a nil pointer is half the size of a string.
	Default *string
}

// DefaultExpr is the argument's default as a CFML expression, "" when it has none.
func (a *Argument) DefaultExpr() string {
	if a.Default == nil {
		return ""
	}

	return *a.Default
}

// ReturnSource is a component value, optionally produced by method calls.
// Collection getters retain these small contracts for closed-file lookup.
type ReturnSource struct {
	Component string
	Methods   []string
}

// CollectionValues describes the values of a whole returned struct. It is
// separate from ReturnSources, which describes the returned object itself.
type CollectionValues struct {
	Sources []ReturnSource
}

// ReturnCall is a call whose return a function returns: Method on Component.
type ReturnCall struct {
	Component, Method string
}

// FunctionDef represents a user-defined function found in a CFC file.
type FunctionDef struct {
	Name             string
	URI              uri.URI
	Arguments        []Argument
	ReturnType       string            // declared return type (e.g. "query", "models.User")
	ReturnSources    []ReturnSource    // uniform collection element sources, resolved on demand
	CollectionValues *CollectionValues // closed source contract for struct values
	ReturnComponent  string            // inferred component from return statements (e.g. "services.Foo")
	// ElementComponent is the entity each element of the collection a
	// generated getter returns holds: a persistent entity's one-to-many or
	// many-to-many property names it in its cfc attribute. The getter itself
	// returns an array or struct, so it has no ReturnComponent.
	ElementComponent string
	// DocReturn is the dotted component the doc comment's @return names —
	// ColdBox documents most return types and declares few. It is a claim,
	// not a declaration: the resolver takes it only where it names a file.
	DocReturn string
	// ReturnVia is how the function's returned variable was last assigned
	// when the parse could not finish typing it: `x = recv.m()` with recv
	// holding ReturnVia.Component and m not looked up, which a parse without
	// FuncLookup (the index's) cannot do. The resolver finishes it.
	ReturnVia *ReturnCall
	returnVar string // unexported: variable name from "return varName" for deferred resolution

	Line uint32
	// NameLine, NameCol and NameEndCol locate the declared function name in
	// UTF-16 code units, so closed-file go-to-definition can highlight the
	// identifier (including across multiline headers) without re-reading the
	// file. NameEndCol == 0 means no name range was recorded.
	NameLine   uint32
	NameCol    uint32
	NameEndCol uint32
	// returnLine is the line of the return returnVar came from. The
	// variable's type is what its latest assignment at or before that line
	// gave it, not its first.
	returnLine uint32
	Generated  bool // synthetic property/relationship accessor, not a source function
	Private    bool // declared private: only its own component, and those extending it, may call it
	// Unscanned is the index's to set: only a lookup has read the function's
	// file, no scan (Index.IndexOnDemand), so no search by name offers it.
	Unscanned bool
	// ReturnsUntyped is set when a branch reaching a return assigned the
	// returned variable a value no component can be (a string, a number, an
	// argument passed through), which is why ReturnComponent is "$any". The
	// "$any" a parse without FuncLookup gives a chain it could not walk is
	// not that, and only this one is a fact about every call.
	ReturnsUntyped bool
	// returnsStruct: some return is a struct literal or structNew(). A
	// function declared struct that also returns a component returns
	// either, so it is not typed by the component — see componentReturnFor.
	returnsStruct bool
}

// HasNameRange reports whether def carries the declared identifier's range.
func (def *FunctionDef) HasNameRange() bool {
	return def != nil && def.NameEndCol > def.NameCol
}

// linePrefixUTF16 is the UTF-16 column where offset sits on its line, or 0
// when offset is at the start of a line.
func linePrefixUTF16(src string, offset int) uint32 {
	if offset <= 0 || offset > len(src) || src[offset-1] == '\n' {
		return 0
	}

	lineStart := strings.LastIndexByte(src[:offset], '\n') + 1

	return conv.Uint32(lex.UTF16Len(src[lineStart:offset]))
}

// Scope represents the CFML variable scope.
type Scope int

// Scope enumerates variable scope qualifiers.
const (
	ScopeLocal     Scope = iota // var x or local.x
	ScopeArguments              // arguments.x
	ScopeThis                   // this.x
	ScopeVariables              // variables.x or unscoped assignment

	// The request and shared scopes. They carry no component types — which is
	// why the script parser's component-ref dispatch deliberately leaves most of
	// them out — but an assignment into one is still a declaration, and
	// go-to-definition on `application.x` has to have somewhere to land.

	ScopeURL
	ScopeForm
	ScopeCGI
	ScopeCookie
	ScopeClient
	ScopeApplication
	ScopeRequest
	ScopeSession
	ScopeServer
)

// readOnlyScopePrefixes maps a scope keyword to its Scope. These are the scopes
// with no behaviour beyond recording the name: unlike `local.`/`var` they seed no
// local-variable set, and unlike `this.`/`variables.` they force nothing global.
//
// A table rather than a case each, because the list has to agree with
// ScopeName's and with the definition handler's, and three hand-maintained
// copies of one list is the shape that rots. TestScopeTablesAgree fails if they
// diverge.
var readOnlyScopePrefixes = map[string]Scope{
	"url":         ScopeURL,
	"form":        ScopeForm,
	"cgi":         ScopeCGI,
	"cookie":      ScopeCookie,
	"client":      ScopeClient,
	"application": ScopeApplication,
	"request":     ScopeRequest,
	"session":     ScopeSession,
	"server":      ScopeServer,
}

// ScopeForPrefix returns the scope a leading keyword names, and whether it named
// one at all. It covers every scope, not only the read-only ones, so a caller
// reading a qualifier from source has one answer to consult.
func ScopeForPrefix(name string) (Scope, bool) {
	var buf foldScratch

	lowered := buf.lowerFold(name)

	switch string(lowered) {
	case "local", "var":
		return ScopeLocal, true
	case "arguments":
		return ScopeArguments, true
	case "this":
		return ScopeThis, true
	case "variables":
		return ScopeVariables, true
	}

	sc, ok := readOnlyScopePrefixes[string(lowered)]

	return sc, ok
}

// ScopeName is the keyword a scope is written with, for diagnostics.
func ScopeName(s Scope) string {
	switch s {
	case ScopeLocal:
		return "local"
	case ScopeArguments:
		return "arguments"
	case ScopeThis:
		return "this"
	case ScopeVariables:
		return "variables"
	case ScopeURL:
		return "url"
	case ScopeForm:
		return "form"
	case ScopeCGI:
		return "cgi"
	case ScopeCookie:
		return "cookie"
	case ScopeClient:
		return "client"
	case ScopeApplication:
		return "application"
	case ScopeRequest:
		return "request"
	case ScopeSession:
		return "session"
	case ScopeServer:
		return "server"
	}

	return ""
}

// VarDef represents a variable declaration in source.
type VarDef struct {
	Name      string
	Scope     Scope
	Line      uint32
	NameStart int // byte offset of the identifier, or zero when unknown
	FuncStart int // -1 if file-scope
	FuncEnd   int // -1 if file-scope
}

// FuncScope represents a function's line range.
type FuncScope struct {
	Name       string
	Access     string
	ReturnType string
	Start      int
	End        int

	// span is where the script walk found the function, carried from the
	// walk to the parse's FunctionSpans and cleared before the scope is
	// kept, so a kept scope is its lines alone.
	span *FunctionSpan
}

// FunctionKind is how a function the parse found is written.
type FunctionKind uint8

// FunctionKind values.
const (
	// FunctionDeclared is `function f() {}` written as a statement of the
	// component, or of a template's script: a method.
	FunctionDeclared FunctionKind = iota + 1
	// FunctionNested is a named function written inside another's body,
	// which CFML hoists into the component.
	FunctionNested
	// FunctionValue is a function assigned to a name outside any function:
	// `this.f = function() {}`, `variables.f = (a) => a`.
	FunctionValue
	// FunctionTag is a <cffunction>.
	FunctionTag
)

// FunctionSpan is where a function the parse found is written, by byte
// offset in the parsed text. It is the parse's answer to "which functions
// does this file declare, and where", for a reader that needs the text of a
// declaration rather than its signature: the walk that fills Funcs and
// Scopes finds it, so the two cannot disagree.
type FunctionSpan struct {
	Name string
	// Access is the access the declaration states: a script function's
	// modifier, or its access= attribute, which wins; a <cffunction>'s
	// access attribute. "" when it states none.
	Access string
	// Defaults are a script function's literal argument defaults, by the
	// argument's lowercased name: the contents of a default written as one
	// string. nil when it has none. A <cffunction>'s
	// are its <cfargument> tags, inside its body.
	Defaults map[string]string
	Kind     FunctionKind
	// Line is the line the declaration starts on, its FuncScope's Start.
	Line int
	// Start is the declaration's first byte: its first modifier or return
	// type word before `function`, the name a function value is assigned
	// to, or the `<` of <cffunction>. End is just past its last: past the
	// body's `}`, or past </cffunction>.
	Start, End int
	// Params and ParamsEnd bound a script function's parameter list, just
	// inside its parentheses; both -1 for a <cffunction>.
	Params, ParamsEnd int
	// Body and BodyEnd bound the body's text: between a script function's
	// braces, or between the <cffunction> tag and </cffunction>. Both -1 for
	// a declaration with no body (`;`, an unclosed tag).
	Body, BodyEnd int
}

// BodyText is the span's body in content, the text it was found in; "" when
// it has none.
func (s *FunctionSpan) BodyText(content string) string {
	if s.Body < 0 || s.BodyEnd > len(content) || s.Body > s.BodyEnd {
		return ""
	}

	return content[s.Body:s.BodyEnd]
}

// ParamsText is the span's parameter list in content, inside its
// parentheses; "" for a <cffunction>.
func (s *FunctionSpan) ParamsText(content string) string {
	if s.Params < 0 || s.ParamsEnd > len(content) || s.Params > s.ParamsEnd {
		return ""
	}

	return content[s.Params:s.ParamsEnd]
}

// ComponentRef represents a reference to a component instance.
type ComponentRef struct {
	Variable  string
	Component string
	URI       uri.URI
	Line      uint32

	// This is set when the assignment was made through `this.`: this scope
	// and variables scope are separate stores, and `this.SCOPES = new
	// Scopes()` says nothing about `variables.scopes`. A receiver written
	// with either qualifier is looked up among its own scope's refs only; an
	// unqualified one still sees both.
	This bool
	// Rebinds is set when the assignment's right-hand side is a call on the
	// variable it assigns: `x = x.next()`. That call is made on what x held
	// before the line, so a receiver on the ref's own line does not read
	// this ref; see resolve's funcScopedRef.
	Rebinds bool
	// BaseGuess is set when Component is the receiver's own, given by
	// `x = base.m()` in a parse that could not look m up: a guess for a
	// fluent component, which a parse with FuncLookup replaces by m's
	// return. Mura's `variables.$ = variables.event.getValue("muraScope")`
	// is not an event; a reader wanting what the source states skips it.
	BaseGuess      bool
	HasClosureSpan bool
	// New factory chains require a concrete result, not dynamic acceptance
	// when a suffix method has an unknown return.
	strictChain bool
	// Col places the assignment on its line: a 1-based byte column past its
	// target and no later than its statement's end, so of several on one line
	// the order, and which come before a call, are known. 0 when it is not
	// known. It is a column, not an offset, so an edit elsewhere
	// in the file leaves it right.
	Col uint32

	// ChainBase and ChainMethod record the receiver.method() shape that produced
	// this ref (e.g. "var x = jss.getInstance()" → ChainBase "jss", ChainMethod
	// "getInstance"). Empty unless Component came from a receiver.method(...) call.
	// Used by applyChainedReturnLookup to prefer the callee's own declared return
	// type (verified via FuncLookup) over a componentResolver guess on the RHS text.
	ChainBase   string
	ChainMethod string

	// ChainRest lists the method calls chained after the one that produced
	// Component, in order: "x = b.width(1).height(2).build()" records the ref
	// from width with ChainRest ["height", "build"], and
	// "x = createObject(...).builder().build()" the created component with
	// ["builder", "build"]. applyChainedReturnLookup walks it, so x is typed
	// by the last call rather than the first, and then drops it: nothing after
	// the parse reads it, and the index keeps refs for the life of a workspace.
	ChainRest []string

	// VisibleFrom and VisibleTo are the lines of the closure that declared
	// this ref, when a closure did: `it( "x", () => { var t = new Foo(); } )`
	// makes a `t` that exists only inside the closure. Zero for a ref the
	// whole function (or file) sees. FuncComponentRefs leaves ranged refs out
	// and FuncComponentRefsAt includes the ones in force at a line.
	VisibleFrom, VisibleTo uint32
	ClosureFrom, ClosureTo uint32 // source bytes, end exclusive
}

// VisibleAt reports whether the ref is in force at line: always, unless a
// closure declared it and line is outside that closure.
func (r *ComponentRef) VisibleAt(line uint32) bool {
	return !r.HasClosureSpan && r.VisibleTo == 0 || line >= r.VisibleFrom && line <= r.VisibleTo
}

// VisibleAtCall additionally distinguishes same-line and nested closure stores.
func (r *ComponentRef) VisibleAtCall(line uint32, call *CallSite) bool {
	if !r.VisibleAt(line) {
		return false
	}

	return !r.HasClosureSpan || call == nil || !call.HasSpan || call.StartByte >= r.ClosureFrom && call.StartByte < r.ClosureTo
}

// DocumentLink represents a file path reference in source (cfinclude, href, etc.).
type DocumentLink struct {
	Path  string // the raw path string
	Line  uint32
	Start uint32 // character offset of path start
	End   uint32 // character offset of path end
}

// Instantiation is a component the source builds: `new X()` or
// createObject("component", "X"), wherever it is written. It is what the code
// map's instantiates edge comes from; a ComponentRef says what a variable
// holds, which a call's return or a resolver may decide as well.
type Instantiation struct {
	Component string
	Line      uint32

	at int // where it is written, relative to the parse that found it: two on one line differ
}

// OwnScope is which of the component's own scopes a call recorded as the bare
// f() was written on.
type OwnScope uint8

// OwnScope values.
const (
	OwnNone      OwnScope = iota // f(), or a call on anything else
	OwnThis                      // this.f()
	OwnVariables                 // variables.f()
)

// OnThis reports whether the call was written `this.f()`.
func (c *CallSite) OnThis() bool { return c.Own == OwnThis }

// CallSite represents a location where a function is called.
type CallSite struct {
	FuncName  string // the function being called
	Component string // resolved component (from variable ref), empty if unresolved
	Variable  string // the variable/qualifier before the dot (empty if bare call)
	Line      uint32
	Resolved  bool // true if qualified (obj.func), false if bare call
	HasSpan   bool
	Own       OwnScope // the scope f() was written on, or the call a hop is chained on was; see onScope
	Static    bool     // a hop chained on a static call, `Foo::bar().f()`
	Caller    string   // enclosing function name (empty if global)
	Text      string   // the trimmed line text
	// StartByte identifies the called method token, EndByte the byte after
	// its argument list. HasSpan distinguishes an unknown origin from byte 0.
	StartByte, EndByte uint32

	// Chain lists the method-name hops between the resolved base (Variable or
	// Component) and this call, for calls chained off a prior call's return value
	// rather than a plain variable (e.g. "kpg.generateKeyPair().getPublic().getParams()":
	// the getParams CallSite has Variable "kpg" and Chain []string{"generateKeyPair",
	// "getPublic"}). Empty for a plain "x.method()" call. CanResolveCall walks Chain
	// via ResolveFunc, applying each hop's declared return type in turn, before
	// checking FuncName against the final component.
	//
	// A hop is a bare name, a PropertyHop, or a CallHop carrying the call with
	// its arguments (`$call:generateKeyPair( 2048 )`) wherever the parser read
	// them, which is what an argument-sensitive return is specialised from.
	// Read a hop's method through CallHopName, never verbatim.
	Chain []string
}

// RegionKind classifies a span of CFC content.
type RegionKind int

// RegionKind values.
const (
	RegionScript RegionKind = iota
	RegionTag
	// RegionSkip is opaque content — currently a literal <script>...</script>
	// block containing no CFML of its own — that is deliberately left
	// unparsed. See findScriptSkipSpans in cfparser.go.
	RegionSkip
)

// Region is a contiguous span of source with a single kind.
type Region struct {
	Kind      RegionKind
	StartLine int
	Text      string
	// Offset is Text's byte offset in the file. A tag region is a slice cut
	// around <cfscript> blocks, and a <cfoutput> opened before one closes
	// after it, so whether text is in an output context is a question about
	// the file, answered at Offset plus the region-local position.
	Offset int
	// Island is set on a tag region cut from a script's ```…``` template (a
	// Lucee tag island): it lies inside the script region before it, which
	// holds it as blanks, and its code belongs to the script function around
	// it (splitTagIslands).
	Island bool
}

// Resolver maps a call pattern to a component path.
type Resolver struct {
	Match    string
	Resolve  string
	Prefix   string
	NoFollow bool // if true, skip method verification when this resolver matches
	// Anchored requires Prefix to sit at the very start of the expression rather
	// than anywhere inside it. See findPrefixPos.
	Anchored bool
	// DynamicIfMissing treats a component this resolver produces that names no
	// file as a dynamic value rather than a missing component. It is for a
	// broad pattern — `get$1()` → `app.$1` — that is right for the factories it
	// was written for and invents a path for every other getter.
	DynamicIfMissing bool
	// NameOnly types a variable by its name and says nothing about what a
	// call on it returns. The tag parser's bare-name fallback types
	// `<cfset style = document.loadStylesheet()>` as document's component,
	// which a project whose one stub answers every call relies on; a framework
	// preset's `event` resolver must not make event.getValue() a request
	// context too.
	NameOnly bool
	// Matcher, when set, is the match instead of Match: a built-in rule reads
	// the expression in code (Matcher), where a configuration's own is a string.
	Matcher Matcher
	re      *regexp.Regexp // compiled regex, lazily initialized
	glob    Matcher        // the pattern's placeholders read as a glob, lazily initialized
	simple  bool           // true if pattern is a plain string (no regex, no $N)
	reOnce  sync.Once
	// Precomputed for simple matches
	simplePrefix   string // part before $1
	simpleSuffix   string // part after $1
	normPrefix     string // prefix with " replaced by '
	normSuffix     string // suffix with " replaced by '
	hasPlaceholder bool
}

// isRegexPattern returns true if the pattern contains backslash escapes (definitive regex indicator).
func isRegexPattern(s string) bool {
	return strings.Contains(s, `\`)
}

// IsRegexMatch reports whether a configuration's `match` is written as a
// regular expression: it holds a backslash. Any other match is a plain string,
// with `$N` placeholders where it captures, and is read without one.
func IsRegexMatch(pattern string) bool { return isRegexPattern(pattern) }

// CheckRegexMatch is why a match IsRegexMatch reports cannot be compiled, and so
// matches nothing, or nil.
func CheckRegexMatch(pattern string) error {
	_, err := regexp.Compile("(?i)" + withoutPlaceholders(pattern))

	return err
}

// compiledRe ensures the resolver's regex/simple-match fields are initialized.
// Sets r.simple=true if the pattern needs no regex.
func (r *Resolver) compiledRe() {
	r.reOnce.Do(func() {
		pattern := r.Match
		hasPlaceholder := hasPlaceholder(pattern)
		r.hasPlaceholder = hasPlaceholder

		switch {
		case !hasPlaceholder && !isRegexPattern(pattern):
			r.simple = true
		case hasPlaceholder && !isRegexPattern(pattern) && !strings.Contains(pattern, "$2"):
			r.simple = true
			before, after, _ := strings.Cut(pattern, "$1")
			r.simplePrefix = before
			r.simpleSuffix = after
			r.normPrefix = strings.ReplaceAll(before, `"`, `'`)
			r.normSuffix = strings.ReplaceAll(after, `"`, `'`)
		case !hasPlaceholder:
			re, err := regexp.Compile("(?i)" + pattern)
			if err == nil {
				r.re = re
			}
		case strings.Contains(pattern, `\`):
			reStr := "(?i)" + withoutPlaceholders(pattern)

			re, err := regexp.Compile(reStr)
			if err == nil {
				r.re = re
			}
		default:
			r.glob = &placeholderGlob{parts: splitPlaceholders(pattern)}
		}
	})
}

// PropertyResolver maps a property attribute value to a component path.
type PropertyResolver struct {
	Match     string // pattern to match against the attribute value, $1 is capture placeholder
	Resolve   string // component dot-path template, $1 replaced with captured value
	Attribute string // property attribute to inspect (e.g. "inject")
}

// ResolveProperty matches a property's attributes against property resolvers
// and returns the resolved component dot-path, or empty string.
func ResolveProperty(attrs map[string]string, resolvers []PropertyResolver) string {
	for _, r := range resolvers {
		val, ok := attrs[strings.ToLower(r.Attribute)]
		if !ok || val == "" {
			continue
		}

		if resolved := matchPropertyPattern(val, r.Match, r.Resolve); resolved != "" {
			return resolved
		}
	}

	return ""
}

func matchPropertyPattern(value, pattern, resolve string) string {
	before, after, ok := strings.Cut(pattern, "$1")
	if !ok {
		// Exact match
		if strings.EqualFold(value, pattern) {
			return resolve
		}

		return ""
	}

	prefix := before
	suffix := after

	if len(value) < len(prefix)+len(suffix) {
		return ""
	}

	if !strings.EqualFold(value[:len(prefix)], prefix) {
		return ""
	}

	if !strings.EqualFold(value[len(value)-len(suffix):], suffix) {
		return ""
	}

	// An empty capture names nothing: `$1DAO` is a DAO property named for
	// its entity, and a property called just DAO is not one called "".
	captured := value[len(prefix) : len(value)-len(suffix)]
	if captured == "" {
		return ""
	}

	resolved := substitutePlaceholder(resolve, 1, captured)
	resolved = strings.TrimSuffix(resolved, ".cfc")
	resolved = strings.ReplaceAll(resolved, "/", ".")

	return resolved
}

// ResolverSet groups resolvers by the first byte of their prefix for fast rejection.
type ResolverSet struct {
	resolvers []Resolver
	byByte    *[256][]int // lowercase first byte → resolver indices
	built     bool

	// soft holds the components a DynamicIfMissing resolver produced during
	// the parse this set belongs to. The parser cannot tell whether a
	// component names a file, so it records where one came from and the
	// resolve step, which can, decides.
	softMu sync.Mutex
	soft   map[string]bool

	// memo holds what Resolve gave each expression. The answer is a pure
	// function of the expression and the resolvers, and a reparse asks the
	// same set about every assignment and call in the file again; on a
	// 65,000-line component that search was a fifth of a reparse. Sets made
	// by ForParse share it, so a batch run's parses do not each match the
	// same expressions afresh. It is emptied when it reaches
	// maxResolverAnswers, so text typed and deleted cannot grow it without
	// bound.
	memo *resolverMemo
}

// resolverMemo is split into shards by expression, each with its own lock:
// every parse worker of a batch run shares the memo, a miss takes the write
// lock, and one lock for all of it was the most contended in an acmeweb scan,
// four seconds of workers waiting. A set built for one parse shares its memo
// with no other parse and gets a single shard (newPrivateResolverSet): 64
// would be 8KB per parse for nothing.
type resolverMemo struct {
	shards []resolverMemoShard
}

// resolverMemoShard fills a cache line: a hit's RLock writes the reader
// count, and two shards sharing a line would contend on it. The line is taken
// as 128 bytes, which is arm64's (Apple Silicon); on amd64 that is two 64-byte
// lines, which also keeps the adjacent-line prefetcher from pairing shards.
// The pad is worked out from the fields, so it stays right if their sizes
// change, and fails to compile if they outgrow the line.
type resolverMemoShard struct {
	mu      sync.RWMutex // read-locked for a hit
	answers map[string]resolverAnswer
	_       [cacheLine - unsafe.Sizeof(sync.RWMutex{}) - unsafe.Sizeof(map[string]resolverAnswer(nil))]byte
}

const cacheLine = 128

const resolverMemoShards = 64

func newResolverMemo(shards int) *resolverMemo {
	return &resolverMemo{shards: make([]resolverMemoShard, shards)}
}

var resolverMemoSeed = maphash.MakeSeed()

// shard is the part of the memo that holds expr. A single shard is not
// hashed for: the map lookup that follows hashes expr anyway.
func (m *resolverMemo) shard(expr string) *resolverMemoShard {
	if len(m.shards) == 1 {
		return &m.shards[0]
	}

	return &m.shards[maphash.String(resolverMemoSeed, expr)%uint64(len(m.shards))]
}

// limit is how many answers one shard holds before it is emptied.
func (m *resolverMemo) limit() int {
	return maxResolverAnswers / len(m.shards)
}

// ForParse is a set for one parse: rs's index and memo of answers, shared,
// and a soft set of its own, which belongs to the parse that asked. Building
// a set per parse threw both away with every file of a batch run.
func (rs *ResolverSet) ForParse() *ResolverSet {
	return &ResolverSet{resolvers: rs.resolvers, byByte: rs.byByte, built: true, memo: rs.memo}
}

// Serves reports whether rs was built from exactly resolvers, the same slice,
// so a parse given resolvers may use it.
func (rs *ResolverSet) Serves(resolvers []Resolver) bool {
	return rs != nil && len(rs.resolvers) == len(resolvers) && (len(resolvers) == 0 || &rs.resolvers[0] == &resolvers[0])
}

type resolverAnswer struct {
	component string
	resolver  *Resolver
}

const maxResolverAnswers = 1 << 16

// IsSoft reports whether a missing component produced by r should be accepted
// as dynamic rather than reported as missing: resolvers marked DynamicIfMissing,
// and Java stub resolvers (`createObject("java", "...")`), which overlay
// optional local stub CFCs onto JDK/Java classes.
func (r *Resolver) IsSoft() bool {
	if r == nil {
		return false
	}

	if r.DynamicIfMissing {
		return true
	}

	if _, ok := r.Matcher.(javaClassMatcher); ok {
		return true
	}

	if !strings.EqualFold(r.Prefix, "createObject") {
		return false
	}

	return namesJava(strings.ToLower(r.Match))
}

// namesJava reports whether match holds "java" as a word of its own, as a
// type argument does, written literally or as a regular expression
// (`['\"]java['\"]`). In "javaloader.$1" and "model.java.$1" it is part of a
// component's path.
func namesJava(match string) bool {
	part := func(i int) bool { return i >= 0 && i < len(match) && (match[i] == '.' || lex.IsIdent(match[i])) }

	for i := 0; ; i += len("java") {
		at := strings.Index(match[i:], "java")
		if at < 0 {
			return false
		}

		i += at
		if !part(i-1) && !part(i+len("java")) {
			return true
		}
	}
}

// noteSoft records comp as produced by r, when r is soft.
func (rs *ResolverSet) noteSoft(r *Resolver, comp string) {
	if rs == nil || !r.IsSoft() || comp == "" {
		return
	}

	rs.softMu.Lock()
	defer rs.softMu.Unlock()

	if rs.soft == nil {
		rs.soft = make(map[string]bool)
	}

	rs.soft[strings.ToLower(comp)] = true
}

// isSoft reports whether a DynamicIfMissing resolver produced comp.
func (rs *ResolverSet) isSoft(comp string) bool {
	if rs == nil {
		return false
	}

	rs.softMu.Lock()
	defer rs.softMu.Unlock()

	return rs.soft[strings.ToLower(comp)]
}

// BuildResolverSet creates an optimized resolver set from a slice of
// resolvers, with a memo sharded for the parse workers that share it through
// ForParse.
func BuildResolverSet(resolvers []Resolver) *ResolverSet {
	return buildResolverSet(resolvers, resolverMemoShards)
}

// newPrivateResolverSet is a set for one parse: no other parse shares its
// memo, so it is a single shard. It is still locked, because the parse's lazy
// per-function work can run on whichever goroutine holds the result.
func newPrivateResolverSet(resolvers []Resolver) *ResolverSet {
	return buildResolverSet(resolvers, 1)
}

func buildResolverSet(resolvers []Resolver, shards int) *ResolverSet {
	rs := &ResolverSet{resolvers: resolvers, byByte: &[256][]int{}, memo: newResolverMemo(shards)}
	for i := range resolvers {
		if resolvers[i].Prefix == "" {
			continue
		}

		seenByte := [256]bool{}

		for _, alt := range splitPrefix(resolvers[i].Prefix) {
			if alt == "" {
				continue
			}

			b := alt[0]
			if b >= 'A' && b <= 'Z' {
				b += 32
			}

			if seenByte[b] {
				continue
			}

			seenByte[b] = true
			rs.byByte[b] = append(rs.byByte[b], i)
		}
	}

	rs.built = true

	return rs
}

// splitPrefix splits a `prefix` field on `|` into its alternatives, allowing a single
// resolver to share one match/resolve pair across multiple fast-check prefixes
// (e.g. "getToolkit|getLockManager") instead of requiring a separate resolver entry
// per prefix. A prefix with no `|` returns a single-element slice unchanged.
func splitPrefix(prefix string) []string {
	if !strings.Contains(prefix, "|") {
		return []string{prefix}
	}

	return strings.Split(prefix, "|")
}

// prefixContainsFold reports whether expr contains any of prefix's pipe-delimited
// alternatives as a case-insensitive substring. Used by the quick-rejection checks
// that don't need the match position, only a yes/no signal.
func prefixContainsFold(expr, prefix string) bool {
	for alt := range strings.SplitSeq(prefix, "|") {
		if alt != "" && indexFold(expr, alt) >= 0 {
			return true
		}
	}

	return false
}

// prefixEqualFold reports whether expr case-insensitively equals any of prefix's
// pipe-delimited alternatives.
func prefixEqualFold(expr, prefix string) bool {
	for alt := range strings.SplitSeq(prefix, "|") {
		if alt != "" && strings.EqualFold(expr, alt) {
			return true
		}
	}

	return false
}

// findPrefixPos returns the position of the first matching prefix alternative in expr,
// or -1 if none match. Which alternative matched doesn't affect the subsequent
// Match/Resolve step, since only the matched position (not the matched text) is used
// to slice expr for matching.
//
// Unanchored (the default) finds the prefix anywhere in expr, which is why a resolver
// with prefix "document" also fires on "domobject_document", and why a catch-all like
// prefix "get" fires on the "get" inside "VARIABLES._document.getDirectContent()".
// Both slice expr from the prefix position, so the short pattern then matches exactly
// and produces a confidently wrong component.
//
// Anchored requires an alternative at position 0, so a resolver only ever claims an
// expression that genuinely starts with its prefix. It also makes the order of
// pipe-delimited alternatives irrelevant: every alternative that matches matches at 0,
// so a shorter alternative can no longer fix the slice position ahead of a longer one.
func findPrefixPos(expr, prefix string, anchored bool) int {
	for alt := range strings.SplitSeq(prefix, "|") {
		if alt == "" {
			continue
		}

		if anchored {
			if len(expr) >= len(alt) && strings.EqualFold(expr[:len(alt)], alt) {
				return 0
			}

			continue
		}

		if idx := indexFold(expr, alt); idx >= 0 {
			return idx
		}
	}

	return -1
}

// ResolveFromCallFull matches an expression against resolvers and returns the component dot-path
// and whether the matching resolver has NoFollow set.
func ResolveFromCallFull(expr string, resolvers []Resolver) (string, bool) {
	comp, noFollow, _ := ResolveFromCallMatch(expr, resolvers)

	return comp, noFollow
}

// ResolveFromCallMatch is ResolveFromCallFull plus the index of the resolver that matched
// (-1 when none did). A wrong component produced by a resolver firing on a substring of an
// unrelated identifier is indistinguishable from a correct one in the result alone, so the
// explain trace needs to be able to name which entry claimed the expression.
func ResolveFromCallMatch(expr string, resolvers []Resolver) (string, bool, int) {
	expr = strings.TrimSpace(expr)

	for i := range resolvers {
		r := &resolvers[i]
		if r.Prefix == "" {
			continue
		}
		// Find prefix position and only match from there, limited forward
		idx := findPrefixPos(expr, r.Prefix, r.Anchored)
		if idx < 0 {
			continue
		}

		sub := expr[idx:]
		if len(sub) > 200 {
			sub = sub[:200]
		}

		if resolved := matchResolverWithCache(sub, r); resolved != "" {
			return resolved, r.NoFollow, i
		}
	}

	return "", false, -1
}

// ResolveCallHop matches a chained call's own expression, `name( args )`,
// against resolvers, accepting only one whose prefix the call itself starts
// with: a factory call a rule describes, such as getBean( "content" ).
//
// ResolveFromCallMatch looks for a prefix anywhere in the expression, which
// for a hop reaches into its arguments: in
// createObject("java", "Config").builder().setPriority(createObject("java", "Config$Priority").valueOf("HIGH"))
// the javaStubsPath rule matched the createObject inside setPriority's
// argument, and the variable assigned the chain was typed as the priority
// rather than the builder setPriority returns.
//
// expr is the call as written. A rule is written without padding, so a call it
// does not match is tried again as plainCall writes it.
func ResolveCallHop(expr string, resolvers []Resolver) string {
	expr = strings.TrimSpace(expr)
	if comp := resolveCallHop(expr, resolvers); comp != "" {
		return comp
	}

	if plain := plainCall(expr); plain != expr {
		return resolveCallHop(plain, resolvers)
	}

	return ""
}

// plainCall is a call without its comments, or the space just inside its
// parentheses: `getBean("x")` of `getBean( /* the one */ "x" )`.
func plainCall(expr string) string {
	open := strings.IndexByte(expr, '(')
	if open < 0 || open+1 == len(expr) || expr[len(expr)-1] != ')' {
		return expr
	}

	if inner := expr[open+1 : len(expr)-1]; strings.TrimSpace(inner) == inner && !strings.ContainsAny(inner, "/<") {
		return expr
	}

	var b strings.Builder

	last, prev := 0, TokEOF
	sc := NewScanner(expr)

	for tok := sc.NextSkipComments(); tok.Kind != TokEOF; tok = sc.NextSkipComments() {
		if tok.Kind == TokNewline {
			continue
		}

		if tok.Offset > last && prev != TokLParen && tok.Kind != TokRParen {
			b.WriteByte(' ')
		}

		b.WriteString(expr[tok.Offset:sc.Pos()])

		last, prev = sc.Pos(), tok.Kind
	}

	return b.String()
}

func resolveCallHop(expr string, resolvers []Resolver) string {
	for i := range resolvers {
		r := &resolvers[i]
		if r.Prefix == "" || findPrefixPos(expr, r.Prefix, true) != 0 {
			continue
		}

		sub := expr
		if len(sub) > 200 {
			sub = sub[:200]
		}

		if resolved := matchResolverWithCache(sub, r); resolved != "" {
			return resolved
		}
	}

	return ""
}

// Describe renders a resolver as its config fields, for trace output that has to identify
// which entry of componentResolvers fired.
func (r *Resolver) Describe() string {
	desc := fmt.Sprintf("match %q, prefix %q", r.Match, r.Prefix)
	if r.Matcher != nil {
		desc = fmt.Sprintf("match %s, prefix %q", r.Matcher, r.Prefix)
	}

	if r.Anchored {
		desc += ", anchored"
	}

	return desc
}

// ResolveFromCall matches an expression against resolvers and returns the component dot-path.
func ResolveFromCall(expr string, resolvers []Resolver) string {
	comp, _ := ResolveFromCallFull(expr, resolvers)

	return comp
}

// Resolve matches an expression against the pre-grouped resolvers.
func (rs *ResolverSet) Resolve(expr string) string {
	comp, _ := rs.ResolveFull(expr)

	return comp
}

// ResolveFull is Resolve that also says whether the resolver that matched is
// noFollow, as ResolveFromCallFull does for the array-order path.
func (rs *ResolverSet) ResolveFull(expr string) (string, bool) {
	if rs == nil {
		return "", false
	}

	expr = strings.TrimSpace(expr)
	if expr == "" {
		return "", false
	}

	m := rs.memo.shard(expr)

	m.mu.RLock()
	a, ok := m.answers[expr]
	m.mu.RUnlock()

	if !ok {
		a = rs.resolve(expr)

		m.mu.Lock()
		if m.answers == nil || len(m.answers) >= rs.memo.limit() {
			m.answers = make(map[string]resolverAnswer)
		}

		// The answer is cloned with the key: a resolver can answer with a
		// slice of the expression, which is a slice of the whole document,
		// and kept here it would keep every edit's copy of the document.
		a.component = strings.Clone(a.component)
		m.answers[strings.Clone(expr)] = a
		m.mu.Unlock()
	}

	// Noted on every answer, not only the first: the soft set belongs to the
	// parse that asked.
	rs.noteSoft(a.resolver, a.component)

	return a.component, a.resolver != nil && a.resolver.NoFollow
}

// resolve is Resolve without the memo.
func (rs *ResolverSet) resolve(expr string) resolverAnswer {
	// Collect unique resolver indices whose prefix first-byte appears in expr.
	// candidates stays on the stack for the usual few dozen: Resolve runs for
	// every assignment and call a parse meets, and growing a slice per call was
	// a fifth of what a reparse of a large tag component allocated.
	var (
		seen       [256]bool
		buf        [64]int
		candidates = buf[:0]
	)

	for i := range len(expr) {
		b := expr[i]
		if b >= 'A' && b <= 'Z' {
			b += 32
		}

		if seen[b] {
			continue
		}

		seen[b] = true
		candidates = append(candidates, rs.byByte[b]...)
	}

	// Back into configuration order. The byte index is a fast-rejection
	// mechanism — it decides which resolvers are worth trying, and must not
	// decide which one wins. Collected as above, candidates come out ordered by
	// where each resolver's prefix first byte happens to appear in expr, so for
	// resolvers whose prefixes start with different letters the array order
	// documented in .ai/docs/guide/resolvers.md ("whichever is listed earlier wins") was decided
	// by the call site's spelling instead. Given
	//
	//	[{prefix "svc", match "svc.$1"}, {prefix "app", match "app$1"}]
	//
	// the expression "appsvc.foo()" resolved through the array-order path
	// (ResolveFromCallMatch, behind CanResolveCall) but through this one — the
	// path completion and hover use — it resolved to the second. Same
	// expression, same config, two different components depending on which
	// feature asked.
	//
	// Sorting also collapses the duplicates a pipe-delimited prefix produces:
	// alternatives with different first bytes register the resolver in two
	// buckets, and an expression containing both bytes collected it twice.
	slices.Sort(candidates)

	prev := -1

	for _, idx := range candidates {
		if idx == prev {
			continue
		}

		prev = idx
		r := &rs.resolvers[idx]

		pos := findPrefixPos(expr, r.Prefix, r.Anchored)
		if pos < 0 {
			continue
		}

		sub := expr[pos:]
		if len(sub) > 200 {
			sub = sub[:200]
		}

		if resolved := matchResolverWithCache(sub, r); resolved != "" {
			return resolverAnswer{component: resolved, resolver: r}
		}
	}

	return resolverAnswer{}
}

func indexFold(s, substr string) int {
	return indexFoldFrom(s, substr, 0)
}

// IndexFold is strings.Index, case-insensitive, without lowercasing s.
func IndexFold(s, substr string) int { return lex.IndexFold(s, substr) }

// IndexFoldFrom is IndexFold starting at byte offset from.
func IndexFoldFrom(s, substr string, from int) int { return lex.IndexFoldFrom(s, substr, from) }

func indexFoldFrom(s, substr string, from int) int { return lex.IndexFoldFrom(s, substr, from) }

func isASCII(s string) bool { return lex.IsASCII(s) }

type placeholderTokens struct {
	plain string
	lower string
	upper string
}

var smallPlaceholders = [...]placeholderTokens{
	1: {"$1", "${1:lower}", "${1:upper}"},
	2: {"$2", "${2:lower}", "${2:upper}"},
	3: {"$3", "${3:lower}", "${3:upper}"},
	4: {"$4", "${4:lower}", "${4:upper}"},
	5: {"$5", "${5:lower}", "${5:upper}"},
	6: {"$6", "${6:lower}", "${6:upper}"},
	7: {"$7", "${7:lower}", "${7:upper}"},
	8: {"$8", "${8:lower}", "${8:upper}"},
	9: {"$9", "${9:lower}", "${9:upper}"},
}

// substitutePlaceholder replaces $N and its case-folded ${N:lower}/${N:upper} variants in
// result with captured. The case-folded forms let a resolver normalize a captured call-site
// value — typically written in whatever case the caller used — to match a lowercase (or
// uppercase) file/package naming convention, e.g. `resolve: "packages.acme.${1:lower}"` for
// `match: "get$1()"` turns `getToolkit()` into `packages.acme.toolkit`.
func substitutePlaceholder(result string, n int, captured string) string {
	if strings.IndexByte(result, '$') < 0 {
		return result
	}

	var toks placeholderTokens
	if n >= 1 && n < len(smallPlaceholders) {
		toks = smallPlaceholders[n]
	} else {
		num := strconv.Itoa(n)
		toks = placeholderTokens{
			plain: "$" + num,
			lower: "${" + num + ":lower}",
			upper: "${" + num + ":upper}",
		}
	}

	if strings.Contains(result, "${") {
		// As a route's template writes it.
		result = strings.ReplaceAll(result, "${"+toks.plain[1:]+"}", captured)

		if strings.Contains(result, toks.lower) {
			result = strings.ReplaceAll(result, toks.lower, strings.ToLower(captured))
		}

		if strings.Contains(result, toks.upper) {
			result = strings.ReplaceAll(result, toks.upper, strings.ToUpper(captured))
		}
	}

	return strings.ReplaceAll(result, toks.plain, captured)
}

func matchResolverWithCache(expr string, r *Resolver) string {
	if r.Matcher != nil {
		captures, ok := r.Matcher.Match(expr)
		if !ok {
			return ""
		}

		return filledResolve(r.Resolve, captures)
	}

	r.compiledRe() // ensure reOnce has run

	if r.simple {
		return simpleMatch(expr, r)
	}

	if r.glob != nil {
		captures, ok := r.glob.Match(expr)
		if !ok {
			return ""
		}

		return filledResolve(r.Resolve, captures)
	}

	if r.re == nil {
		return ""
	}

	m := r.re.FindStringSubmatch(expr)
	if m == nil {
		return ""
	}

	return filledResolve(r.Resolve, m[1:])
}

// filledResolve is a resolver's template with what its match captured put in:
// each capture without its quotes for its `$N`, and, when anything was
// captured, a trailing .cfc taken off and a slash made a dot.
func filledResolve(template string, captures []string) string {
	result := template

	for i, captured := range captures {
		result = substitutePlaceholder(result, i+1, strings.Trim(captured, "\"'"))
	}

	if result == template && len(captures) == 0 {
		return result
	}

	result = strings.TrimSuffix(result, ".cfc")
	result = strings.ReplaceAll(result, "/", ".")

	return result
}

func foldNormQuoteASCII(b byte) byte {
	if b == '"' {
		return '\''
	}

	return lex.LowerASCII(b)
}

// equalFoldNormQuotes reports whether a equals normB case-insensitively with
// '"' treated as '\” (normB must already have '"' normalized to '\”).
func equalFoldNormQuotes(a, normB string) bool {
	if strings.IndexByte(a, '"') < 0 {
		return strings.EqualFold(a, normB)
	}

	if len(a) == len(normB) && isASCII(a) && isASCII(normB) {
		for i := range len(a) {
			if foldNormQuoteASCII(a[i]) != lex.LowerASCII(normB[i]) {
				return false
			}
		}

		return true
	}

	return strings.EqualFold(strings.ReplaceAll(a, `"`, `'`), normB)
}

// indexFoldNormQuotes returns the first index of normSub in s, matching
// case-insensitively with '"' treated as '\” (normSub must already have '"'
// normalized to '\”).
func indexFoldNormQuotes(s, normSub string) int {
	if strings.IndexByte(s, '"') < 0 {
		return indexFold(s, normSub)
	}

	if normSub == "" {
		return 0
	}

	if isASCII(normSub) {
		limit := len(s) - len(normSub)
		if limit < 0 {
			return -1
		}

		first := lex.LowerASCII(normSub[0])
		for i := 0; i <= limit; i++ {
			if foldNormQuoteASCII(s[i]) != first {
				continue
			}

			matched := true

			for j := 1; j < len(normSub); j++ {
				if foldNormQuoteASCII(s[i+j]) != lex.LowerASCII(normSub[j]) {
					matched = false

					break
				}
			}

			if matched {
				return i
			}
		}

		return -1
	}

	return indexFold(strings.ReplaceAll(s, `"`, `'`), normSub)
}

// simpleMatch handles patterns with $1 placeholder or exact match using string ops only.
// Quote characters (" and ') in the pattern match either quote type in the expression.
func simpleMatch(expr string, r *Resolver) string {
	if !r.hasPlaceholder {
		// Exact match — also accept match() or match(...) form for method-call patterns
		if strings.EqualFold(expr, r.Match) {
			return r.Resolve
		}

		if len(expr) > len(r.Match) && expr[len(r.Match)] == '(' && strings.EqualFold(expr[:len(r.Match)], r.Match) {
			// Only allow match(...) when the pattern contains a dot (method call).
			// Plain variable names like "document" should not match "document(args)"
			// because prefix matching may have found it inside "createDocument(args)".
			if strings.ContainsRune(r.Match, '.') {
				return r.Resolve
			}

			// For patterns without a dot, only allow empty parens
			if expr[len(r.Match)+1:] == ")" || strings.HasPrefix(expr[len(r.Match):], "()") {
				return r.Resolve
			}
		}

		return ""
	}

	prefix := r.simplePrefix
	suffix := r.simpleSuffix
	normPrefix := r.normPrefix
	normSuffix := r.normSuffix

	if len(expr) < len(prefix)+len(suffix) {
		return ""
	}

	if !equalFoldNormQuotes(expr[:len(prefix)], normPrefix) {
		return ""
	}

	var captured string

	if normSuffix != "" {
		// Find first occurrence of suffix after prefix (not last)
		rest := expr[len(prefix):]

		suffixIdx := indexFoldNormQuotes(rest, normSuffix)
		if suffixIdx < 0 {
			return ""
		}

		captured = rest[:suffixIdx]
	} else {
		captured = expr[len(prefix):]
	}

	captured = strings.Trim(captured, "\"'")
	result := substitutePlaceholder(r.Resolve, 1, captured)
	result = strings.TrimSuffix(result, ".cfc")
	result = strings.ReplaceAll(result, "/", ".")

	return result
}

// isComponentType returns true if a type string looks like a genuine dotted
// component path (e.g. "models.User") rather than a primitive type or free
// text. Used both for explicit type/returntype attributes and for hint
// promotion — where a prose hint that merely ends in a sentence "." (e.g.
// "Get Reference to Java Utilities.") must NOT be mistaken for a component
// path, so this requires every dot-separated segment to be a valid
// identifier, not just "contains a dot somewhere".
func isComponentType(t string) bool {
	if t == "" || !strings.Contains(t, ".") {
		return false
	}

	for seg := range strings.SplitSeq(t, ".") {
		if !isIdentifier(seg) {
			return false
		}
	}

	return true
}

// IsComponentType reports whether a declared type names a component rather
// than a CFML type: isComponentType, for the resolver.
func IsComponentType(t string) bool { return isComponentType(t) }

// FormatHover returns a markdown-formatted hover string for the function definition.
func (def *FunctionDef) FormatHover() string {
	var b strings.Builder

	b.WriteString("```cfs\n")

	returnType := def.ReturnType
	if returnType == "" {
		returnType = def.DocReturn
	}

	if returnType == "" {
		returnType = "any"
	}

	b.WriteString(returnType)
	b.WriteString(" function ")
	b.WriteString(def.Name)
	b.WriteString("(")

	for i := range def.Arguments {
		arg := &def.Arguments[i]
		if i > 0 {
			b.WriteString(", ")
		}

		if arg.Required {
			b.WriteString("required ")
		}

		if arg.Type != "" {
			b.WriteString(arg.Type)
			b.WriteString(" ")
		} else {
			b.WriteString("any ")
		}

		b.WriteString(arg.Name)
	}

	b.WriteString(")\n```")

	return b.String()
}
