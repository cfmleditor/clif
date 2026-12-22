package resolve

import "testing"

// TestAnInlineCriteriaListHoldsTheServicesEntity: a query built and run in one
// expression, newCriteria()….list(), hands its callback the entity the service
// is bound to, as a finder returning the same expression already did.
func TestAnInlineCriteriaListHoldsTheServicesEntity(t *testing.T) {
	const (
		missing = "method 'nope' not found in Stat"
		unknown = "variable 's' has no component ref"
	)

	for name, c := range map[string]struct{ expr, want string }{
		"the service's own":     {`newCriteria().isFalse( "x" ).list( sortOrder = "a" )`, missing},
		"another service's":     {`variables.stats.newCriteria().list( max = 5 )`, missing},
		"this":                  {`this.newCriteria().list()`, missing},
		"with a when()":         {`variables.stats.newCriteria().when( a, ( c ) => { c.isEq( "b", 1 ); } ).list()`, missing},
		"asQuery off":           {`newCriteria().list( asQuery = false )`, missing},
		"a query":               {`newCriteria().list( asQuery = true )`, unknown},
		"asQuery computed":      {`newCriteria().list( asQuery = a )`, unknown},
		"a stream":              {`newCriteria().list( asStream = true )`, unknown},
		"structs":               {`newCriteria().asStruct().list()`, unknown},
		"a projection":          {`newCriteria().withProjections( count = "id" ).list()`, unknown},
		"a projection in when":  {`newCriteria().when( a, ( c ) => { c.withProjections( count = "id" ); } ).list()`, unknown},
		"a method not of cborm": {`newCriteria().reshape().list()`, unknown},
		"not run":               {`newCriteria().isFalse( "x" )`, unknown},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"models/VirtualEntityService.cfc": `component { function init( entityName ){} CriteriaBuilder function newCriteria(){} }`,
				"models/Stat.cfc":                 `component persistent="true" entityname="cbStat" { property name="hits"; function touch(){} }`,
				"models/StatService.cfc":          `component extends="VirtualEntityService" { function init(){ super.init( entityName = "cbStat" ); return this; } }`,
				"models/Page.cfc": `component extends="VirtualEntityService" {
	function init(){ super.init( entityName = "cbStat" ); variables.stats = new StatService(); return this; }
	function f( a ){
		` + c.expr + `.each( function( s ){ s.nope(); } );
	}
}`,
			})

			got := reasonsIn(t, dir, "models/Page.cfc")
			expectReasons(t, got, map[string]string{"s.nope": c.want})
		})
	}
}
