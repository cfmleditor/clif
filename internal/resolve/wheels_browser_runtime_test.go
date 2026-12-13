package resolve

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

func TestWheelsBrowserRuntime(t *testing.T) {
	const (
		root     = "wheels/wheelstest/"
		launcher = `component {
 function $launchBrowser(){
 var playwrightClass=variables.$classLoader.loadClass("com.microsoft.playwright.Playwright");
 var createMethod=$findZeroArgMethod(klass=playwrightClass,name="create");
 variables.$playwright=createMethod.invoke(javaCast("null",""),javaCast("Object[]",[]));
 var browserType=$getBrowserType(engine=arguments.engine);
 var launchMethod=$findZeroArgMethod(klass=browserType.getClass(),name="launch");
 browser=launchMethod.invoke(browserType,javaCast("Object[]",[]));
 return browser;
 }
 function $getBrowserType(){variables.$playwright.chromium();variables.$playwright.badEngine();}
 function acquireBrowser(){if(ok){return cached;}return $launchBrowserGuarded(engine=arguments.engine,timeoutMs=1);}
 function $launchBrowserGuarded(){live=$launchBrowser(engine=attributes.engine);thread.launchResult=live; return finished.launchResult;}
 }`
		setup = `component{
 variables.$launcher="";variables.$browser="";variables.$context="";
 function beforeAll(){
 variables.$launcher=$ensureLauncher();
 variables.$browser=variables.$launcher.acquireBrowser(engine=this.browserEngine);
 }
 function $ensureLauncher(){if(skip){return application.$wheelsBrowserLauncher;} var l=new wheels.wheelstest.BrowserLauncher();application.$wheelsBrowserLauncher=l;return application.$wheelsBrowserLauncher;}
 function $startBrowserContext(){
 variables.$context=variables.$browser.newContext();
 variables.$context.newPage();
 variables.$browser.badContext();
 }
 }`
		consumer = `component{function accept(required any dialog){
 arguments.dialog.message();
 arguments.dialog.dismiss();
 arguments.dialog.badDialog();
 }}`
		client = `component{function $registerDialogListener(){
 var consumer=new wheels.wheelstest.DialogConsumer(state=state,action=action);
 variables.$dialogProxy=createDynamicProxy(consumer,["java.util.function.Consumer"]);
 variables.page.onDialog(variables.$dialogProxy);
 }}`
	)

	for _, tc := range []struct{ name, file, call, bad, from, to string }{
		{"launcher", "BrowserLauncher", "variables.$playwright.chromium", "variables.$playwright.badEngine", "com.microsoft.playwright.Playwright", "another.Playwright"},
		{"browser", "BrowserTest", "variables.$browser.newContext", "variables.$browser.badContext", "acquireBrowser(", "other("},
		{"worker", "BrowserTest", "variables.$browser.newContext", "variables.$browser.badContext", "return finished.launchResult;", "return other;"},
		{"context", "BrowserTest", "variables.$context.newPage", "variables.$browser.badContext", "variables.$context=variables.$browser.newContext();", "variables.$context=other();"},
		{"dialog", "DialogConsumer", "arguments.dialog.message", "arguments.dialog.badDialog", "onDialog(", "onRequest("},
	} {
		for _, mode := range []string{"valid", "changed", "disabled", "overwritten", "cleared"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				dir := t.TempDir()
				files := map[string]string{}

				for name, body := range map[string]string{"BrowserLauncher": launcher, "BrowserTest": setup, "DialogConsumer": consumer, "BrowserClient": client} {
					if mode == "changed" {
						body = strings.ReplaceAll(body, tc.from, tc.to)
					}

					if mode == "overwritten" || mode == "cleared" {
						receiver := tc.call[:strings.LastIndex(tc.call, ".")]

						value := "other"
						if mode == "cleared" {
							value = `""`
						}

						body = strings.Replace(body, tc.call, receiver+"="+value+";"+tc.call, 1)
					}

					files[root+name+".cfc"] = body
				}

				writeFiles(t, dir, files)

				r := &Resolver{}
				if mode != "disabled" {
					r.Stubs = frameworkapi.For([]string{"wheels"})
				}

				file := root + tc.file + ".cfc"
				reasonsWith(t, r, dir, file)
				pr := parser.ParseWithOptions(cfpath.ToURI(filepath.Join(dir, file)), files[file], &parser.ParseOptions{ExtractCalls: true})

				got := map[string]string{}
				for _, site := range pr.AllCalls() {
					got[site.Variable+"."+site.FuncName] = r.externalReceiver(&site, pr)
				}

				if kind, ok := got[tc.call]; !ok || (kind != "") != (mode == "valid") {
					t.Fatal(got)
				}

				if kind, ok := got[tc.bad]; !ok || kind != "" {
					t.Fatal(got)
				}
			})
		}
	}
}
