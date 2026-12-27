package parser

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"testing"
)

// TestMappingsAreReadHoweverTheyAreSet: each source sets "/x" to the
// application's lib folder.
func TestMappingsAreReadHoweverTheyAreSet(t *testing.T) {
	app := filepath.FromSlash("/w/site/sub")
	lib := filepath.Join(app, "lib")

	read := func(src string) AppSources {
		return ApplicationSources(filepath.Join(app, "Application.cfc"), nil, func(string) ([]byte, error) {
			return []byte("component {\n" + src + "\n}"), nil
		}, func(string, string) string { return "" })
	}

	for _, src := range []string{
		`root = expandPath( "./lib" ); root &= "/../lib"; this.mappings[ "/x" ] = root;`,
		`this.mappings[ "/x" ] = expandPath( "./" ); this.mappings[ "/x" ] &= "lib";`,
		`this.mappings[ "/x" ] = expandPath( "/lib" );`,
		`this.mappings[ "/x" ] = expandPath( expandPath( "./" ) & "lib" );`,
		`structAppend( this.mappings, { "/x": expandPath( "lib" ) } );`,
		`this.mappings[ "/x" ] = expandPath( "lib" ); structAppend( this.mappings, { "/x": "/other" }, false );`,
		`this.mappings.append( { "/x": expandPath( "lib" ) } );`,
		`structInsert( this.mappings, "/x", expandPath( "lib" ) );`,
		`this.mappings.insert( "/x", expandPath( "lib" ) );`,
		`this[ "mappings" ][ "/x" ] = expandPath( "lib" );`,
		`this[ "mappings" ] = { "/x": expandPath( "lib" ) };`,
		`name = "x"; this.mappings[ "/#name#" ] = expandPath( "lib" );`,
		`name = "x"; this.mappings[ "/" & name ] = expandPath( "lib" );`,
		`this.mappings[ "/x" ] = { physical: expandPath( "lib" ), primary: "physical" };`,
		`this.mappings = { "/x": { "physical": expandPath( "lib" ) } };`,
		`variables.root = expandPath( "./" ); this.mappings[ "/x" ] = variables[ "root" ] & "lib";`,
		`this.mappings[ "/x" ] = trim( " lib " );`,
		`this.mappings[ "/x" ] = replaceNoCase( "/w/site/sub/OLD/OLD", "old/old", "lib" );`,
		`this.mappings[ "/x" ] = replace( "/w-site/sub-lib", "-", "/", "all" );`,
		`this.mappings[ "/x" ] = replace( "//w/site/sub/lib/../lib", "//", "/" );`,
		`this.mappings[ "/x" ] = replace( "/w/old/old/../lib", "old", "site/sub" );`,
		`root = "/w/site/sub/here/"; root = listDeleteAt( root, listLen( root, "/" ), "/" ); this.mappings[ "/x" ] = root & "lib";`,
	} {
		if got := read(src).Mappings; got["x"] != lib {
			t.Errorf("%s\n\tmappings %v, want x = %s", src, got, lib)
		}
	}

	for _, src := range []string{
		`this.mappings[ "/x" ] = "/a"; structDelete( this.mappings, "/x" );`,
		`this.mappings[ "/x" ] = "/a"; this.mappings.delete( "/x" );`,
		`root = "/a"; root &= url.x; this.mappings[ "/x" ] = root;`,
		`this.mappings[ "/x" ] = { archive: "a.lar", primary: "archive" };`,
		`structAppend( other, { "/x": "/a" } );`,
		`this.mappings[ "/x" ] = listDeleteAt( "/a/b", 1, "/" );`,
	} {
		if got := read(src).Mappings; len(got) > 0 {
			t.Errorf("%s\n\tmappings %v, want none", src, got)
		}
	}

	for _, src := range []string{
		`this.customTagPaths = [ { physical: expandPath( "lib" ) } ];`,
		`arrayAppend( this.customTagPaths, expandPath( "lib" ) );`,
		`this.customTagPaths = []; this.customTagPaths.append( expandPath( "lib" ) );`,
	} {
		if got := read(src).CustomTagPaths; !slices.Equal(got, []string{lib}) {
			t.Errorf("%s\n\tcustom tag paths %v, want %s", src, got, lib)
		}
	}
}

// TestExpandPathOfASitePathIsUnderTheApplicationRead: a parent in another
// folder expands "/lib" as the application that extends it does.
func TestExpandPathOfASitePathIsUnderTheApplicationRead(t *testing.T) {
	file, parent := filepath.FromSlash("/w/site/Application.cfc"), filepath.FromSlash("/w/shared/Base.cfc")
	files := map[string]string{
		file:   `component extends="shared.Base" {}`,
		parent: `component { this.mappings[ "/x" ] = expandPath( "/lib" ); }`,
	}

	got := MappingSourcesWithParent(file, nil, func(name string) ([]byte, error) {
		if text, ok := files[name]; ok {
			return []byte(text), nil
		}

		return nil, errors.New("no such file")
	}, func(string, string) string { return parent })

	if want := filepath.FromSlash("/w/site/lib"); got["x"] != want {
		t.Errorf("mappings %v, want x = %s", got, want)
	}
}

// TestFW1SettingsNameTheBeanFolders: in each form FW/1's own examples write
// them.
func TestFW1SettingsNameTheBeanFolders(t *testing.T) {
	const fw1 = `component extends="framework.one" { `

	for _, tc := range []struct {
		src  string
		want map[string]string
	}{
		{fw1 + `variables.framework = { diLocations = "beans, services" }; }`, map[string]string{"beans": "/app/beans", "services": "/app/services"}},
		{fw1 + `variables.framework = { "diLocations": [ "beans", "services" // both
			] }; }`, map[string]string{"beans": "/app/beans", "services": "/app/services"}},
		{fw1 + `variables.framework[ "diLocations" ] = "beans"; }`, map[string]string{"": "/app/beans"}},
		{fw1 + "// variables.framework.diLocations = \"old\"\n variables.framework = { diLocations: \"beans\" }; }", map[string]string{"": "/app/beans"}},
		{fw1 + `variables.framework = { subsystems: { admin: { diLocations: "adm" } }, diLocations: "beans" }; }`, map[string]string{"": "/app/beans"}},
		{fw1 + `variables.framework = { diLocations: "/admin/model,/shop/model" }; }`, map[string]string{"model": "/app/admin/model", "/shop/model": "/app/shop/model"}},
		{fw1 + `variables.framework = { diLocations: "beans," & more }; }`, map[string]string{"model": "/app/model", "controllers": "/app/controllers"}},
		{`<cfcomponent extends="framework.one"><cfset variables.framework = { diLocations = "beans" }></cfcomponent>`, map[string]string{"": "/app/beans"}},
		{`component { function fw() { return new framework.one( { diLocations = [ "beans" ] } ); } }`, map[string]string{"": "/app/beans"}},
		{`component { function fw() { return new framework.one(); } }`, map[string]string{"model": "/app/model", "controllers": "/app/controllers"}},
		{`component extends="/framework/one" {}`, map[string]string{"model": "/app/model", "controllers": "/app/controllers"}},
		{`component extends="other.one" {}`, nil},
	} {
		want := map[string]string{}
		for ns, dir := range tc.want {
			want[ns] = filepath.FromSlash(dir)
		}

		if got := ParseAppBeanPaths(tc.src, filepath.FromSlash("/app")); !maps.Equal(got, want) {
			t.Errorf("%s\n\t%v, want %v", tc.src, got, want)
		}
	}
}
