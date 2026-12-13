package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestRuntimeHelperEvidence(t *testing.T) {
	const (
		proxy = `component {
function _proceed(){}
function augmentAroundInterceptor(interceptor){arguments.interceptor.bean._inject("proceed",_proceed);}
}`
		command = `component {
property name="packageService" inject="PackageService";
function run(){var dir=getCWD();if(!packageService.isPackage(dir)){return error("missing");}
return packageService.readPackageDescriptor(dir);}
}`
		around = `component extends="Interceptor" {function around(target,method,args){return proceed(target,method,args);}}`
	)
	for _, tc := range []struct {
		name, src, provider, policy string
		count                       int
	}{
		{"proxy", around, proxy, "fw1-interceptor", 1},
		{"missing proxy", around, "component{}", "", 0},
		{"unrelated", `component{function run(){proceed();}}`, proxy, "", 0},
		{"command", command, "", "commandbox-helper", 2},
		{"isolated", `component{function run(){return error("x");}}`, "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := filepath.Join(dir, "Example.cfc")

			var files []string

			for path, src := range map[string]string{page: tc.src, filepath.Join(dir, "Interceptor.cfc"): "component{}", filepath.Join(dir, "framework", "beanProxy.cfc"): tc.provider} {
				if src == "" {
					continue
				}

				if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, path)
			}

			rep := Scan(vfs.OS{}, files, []string{page}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
			n := 0

			for i := range rep.Calls {
				if inf := rep.Calls[i].Inference; inf != nil && inf.Policy == tc.policy {
					n++
				}
			}

			if rep.Err != nil || len(rep.Calls) == 0 || n != tc.count {
				t.Fatalf("got %d want %d %+v", n, tc.count, rep.Calls)
			}
		})
	}
}
