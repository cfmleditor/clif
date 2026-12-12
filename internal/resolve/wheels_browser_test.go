package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/frameworkapi"
)

func TestWheelsBrowserPage(t *testing.T) {
	const (
		setup = `variables.$page = variables.$context.newPage();
 this.browser = new wheels.wheelstest.BrowserClient().init(page=variables.$page, context=variables.$context);`
		path = "wheels/wheelstest/BrowserClient.cfc"
	)

	for _, tc := range []struct {
		name, factory, extra string
		enabled, known       bool
	}{
		{"page", setup, "", true, true},
		{"no preset", setup, "", false, false},
		{"different source", strings.Replace(setup, "newPage", "other", 1), "", true, false},
		{"overwritten", setup, "variables.page = arguments.other;", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"wheels/wheelstest/BrowserTest.cfc": `component {function $startBrowserContext(){` + tc.factory + `}}`,
				path: `component {
 variables.page = "";
 function init(any page="",any other=""){
 variables.page = arguments.page;
 ` + tc.extra + `
 return this;
 }
 function run(){
 variables.page.navigate("/");
 variables.page.locator("input").first().click();
 variables.page.keyboard().press("Enter");
 variables.page.goBackTypo();
 }
 }`,
			})

			r := &Resolver{}
			if tc.enabled {
				r.Stubs = frameworkapi.For([]string{"wheels"})
			}

			got := reasonsWith(t, r, dir, path)
			if tc.known {
				expectReasons(t, got, map[string]string{"variables.page.navigate": "", "variables.page.locator.first.click": "", "variables.page.keyboard.press": ""})

				if !strings.Contains(got["variables.page.goBackTypo"], "not found") {
					t.Errorf("expected typo to be checked: %v", got)
				}
			} else if got["variables.page.navigate"] == "" {
				t.Errorf("unexpected page inference: %v", got)
			}
		})
	}
}
