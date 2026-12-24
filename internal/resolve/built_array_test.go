package resolve

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

// An array literal types its elements only while nothing else can have put
// something in it. Each unknown case here was reported as a method missing
// from Other.
func TestABuiltArrayIsTypedOnlyWhileItIsUnchanged(t *testing.T) {
	const (
		notOther = "method 'prod' not found in Other"
		unknown  = "variable 'a[]' has no component ref"
	)

	for name, tc := range map[string]struct{ body, want string }{
		"untouched":                   {`var a = [ new Other() ]; a[ 1 ].prod();`, notOther},
		"read by builtins":            {`var a = [ new Other() ]; if ( arrayLen( a ) && isArray( a ) ) { a[ 1 ].prod(); }`, notOther},
		"looped over":                 {`var a = [ new Other() ]; for ( var o in a ) { o.ok(); } a[ 1 ].prod();`, notOther},
		"read in a loop":              {`var a = [ new Other() ]; for ( var i = 1; i < 3; i++ ) { a[ i ].prod(); }`, notOther},
		"element handed on":           {`var a = [ new Other() ]; fill( a[ 1 ] ); a[ 1 ].prod();`, notOther},
		"another object's member":     {`var a = [ new Other() ]; fill( x.a ); a[ 1 ].prod();`, notOther},
		"handed to a reader":          {`var a = [ new Other() ]; show( a ); x.saveAll( a ); a[ 1 ].prod();`, notOther},
		"assigned in the same branch": {`if ( x ) { var a = [ new Other() ]; a[ 1 ].prod(); }`, notOther},
		"changed after the use":       {`var a = [ new Other() ]; a[ 1 ].prod(); a.append( x );`, notOther},
		"after a call with no semicolon": {
			"setup( x )\n\t\tvar a = [ new Other() ]\n\t\ta[ 1 ].prod();", notOther,
		},

		"handed to a function":           {`var a = [ new Other() ]; fill( a ); a[ 2 ].prod();`, unknown},
		"handed to a method":             {`var a = [ new Other() ]; x.fill( list = a ); a[ 2 ].prod();`, unknown},
		"handed over by scope":           {`var a = [ new Other() ]; fill( local.a ); a[ 2 ].prod();`, unknown},
		"handed on as an argument":       {`var a = [ new Other() ]; put( a ); a[ 2 ].prod();`, unknown},
		"handed to a function in a loop": {`var a = [ new Other() ]; for ( var i = 1; i < 3; i++ ) { a[ i ].prod(); fill( a ); }`, unknown},
		"held by another variable":       {`var a = [ new Other() ]; var b = a; b.append( x ); a[ 2 ].prod();`, unknown},
		"held in a struct":               {`var a = [ new Other() ]; var s = { list: a }; s.list.append( x ); a[ 2 ].prod();`, unknown},
		"replaced in a branch":           {`var a = [ x ]; if ( x ) { a = [ new Other() ]; } a[ 1 ].prod();`, unknown},
		"replaced with no braces":        {`var a = [ x ]; if ( x ) a = [ new Other() ]; a[ 1 ].prod();`, unknown},
		"replaced in a case":             {`var a = [ x ]; switch ( x ) { case 1: a = [ new Other() ]; break; case 2: a[ 1 ].prod(); }`, unknown},
		"changed later in the loop":      {`var a = [ new Other() ]; for ( var i = 1; i < 3; i++ ) { if ( i > 1 ) { a[ i ].prod(); } a.append( x ); }`, unknown},
		"replaced later in the loop":     {`var a = [ new Other() ]; while ( x ) { a[ 1 ].prod(); a = x.list(); }`, unknown},
		"mapped, handed to a function":   {`var a = x.map( function( n ){ return new Other(); } ); fill( a ); a[ 2 ].prod();`, unknown},
		"mapped, replaced in a branch":   {`var a = [ x ]; if ( x ) { a = x.map( function( n ){ return new Other(); } ); } a[ 1 ].prod();`, unknown},
		"mapped, and not touched after":  {`var a = x.map( function( n ){ return new Other(); } ); a[ 2 ].prod();`, notOther},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, inferenceGapComponents("component {\n\tfunction fill( list ) { arrayAppend( list, 1 ); }\n\tfunction put( list ) { arguments.list[ 2 ] = 1; }\n\tfunction show( list ) { return arrayLen( list ); }\n\tfunction run( x ) {\n\t\t"+strings.ReplaceAll(tc.body, "; ", ";\n")+"\n\t}\n}"))
			expectReasons(t, reasonsIn(t, dir, "Page.cfc"), map[string]string{"a[].prod": tc.want})
		})
	}
}

func TestABuiltArrayInTagsIsTypedOnlyWhileItIsUnchanged(t *testing.T) {
	const (
		notOther = "method 'prod' not found in Other"
		unknown  = "variable 'a[]' has no component ref"
	)

	for name, tc := range map[string]struct{ body, want string }{
		"untouched":            {`<cfset var a = [ new Other() ]><cfset a[ 1 ].prod()>`, notOther},
		"same branch":          {`<cfif x><cfset var a = [ new Other() ]><cfset a[ 1 ].prod()></cfif>`, notOther},
		"replaced in a branch": {`<cfset var a = [ x ]><cfif x><cfset a = [ new Other() ]></cfif><cfset a[ 1 ].prod()>`, unknown},
		"the other branch":     {`<cfset var a = [ x ]><cfif x><cfset a = [ new Other() ]><cfelse><cfset a[ 1 ].prod()></cfif>`, unknown},
		"handed to a function": {`<cfset var a = [ new Other() ]><cfset fill( a )><cfset a[ 1 ].prod()>`, unknown},
		"changed in the loop":  {`<cfset var a = [ new Other() ]><cfloop from="1" to="3" index="i"><cfset a[ i ].prod()><cfset a.append( x )></cfloop>`, unknown},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, inferenceGapComponents("<cfcomponent>\n<cffunction name=\"fill\"><cfargument name=\"list\"><cfset arrayAppend( list, 1 )></cffunction>\n<cffunction name=\"run\">\n<cfargument name=\"x\">\n"+strings.ReplaceAll(tc.body, "><", ">\n<")+"\n</cffunction>\n</cfcomponent>"))
			expectReasons(t, reasonsIn(t, dir, "Page.cfc"), map[string]string{"a[].prod": tc.want})
		})
	}
}

// NewResolver reads the workspace's CommandBox tasks once, so what clears the
// path caches must leave them: a save, or clif mcp's refresh, untyped every
// call in a task for good.
func TestInvalidatingPathsKeepsTheCommandBoxTasks(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"box.json":     `{"scripts": {"perf": "task run tools/Perf.cfc"}}`,
		"BaseTask.cfc": `component { function command(){} }`,
	})

	r := NewResolver(vfs.OS{}, index.New(), &Settings{
		WorkspaceFolders: []string{dir},
		ImplicitExtends:  func(string) string { return "" },
	})
	r.commandTasks = map[string]bool{filepath.Join(dir, "tools", "Perf.cfc"): true}

	r.InvalidatePaths()

	if got := r.extendsFor("", filepath.Join(dir, "tools", "Perf.cfc")); got != "commandbox.system.BaseTask" {
		t.Errorf("after InvalidatePaths the task extends %q, want commandbox.system.BaseTask", got)
	}
}
