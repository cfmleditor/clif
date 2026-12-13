package unresolved

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestMethodEvidenceSeparatesNamesFromOwnershipAndFailedHops(t *testing.T) {
	dir := t.TempDir()
	sources := map[string]string{
		"A.cfc": `component { function other(){} }`,
		"B.cfc": `component { function ready(){} function shared(){} function missing(){} function finish(){} }`,
		"C.cfc": `component { function shared(){} function finish(){} }`,
		"Use.cfc": `component {
 function use(bean){
  bean.ready();
  bean.shared();
  bean.nowhere();
  var known=new A();
  known.missing().finish();
 }
}`,
	}

	var files []string

	for n, s := range sources {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, p)
	}

	opt := &Options{WorkspaceFolders: []string{dir}, Candidates: true}
	rep := Scan(vfs.OS{}, files, []string{filepath.Join(dir, "Use.cfc")}, opt)

	by := map[string]Call{}
	for _, c := range rep.Calls {
		by[c.Function] = c
	}

	for name, want := range map[string]string{"ready": "unique-source-declaration", "shared": "ambiguous-source-declarations", "nowhere": "no-source-declaration"} {
		c, ok := by[name]
		if !ok {
			t.Fatalf("missing diagnostic %s: %+v", name, rep.Calls)
		}

		e := c.MethodEvidence
		if e == nil || e.NameStatus != want || e.Ownership != "unproven" || e.Relationship != "receiver-type-unproven" {
			t.Errorf("%s evidence=%+v", name, e)
		}
	}

	c, ok := by["finish"]
	if !ok {
		t.Fatalf("missing chain diagnostic: %+v", rep.Calls)
	}

	if e := c.MethodEvidence; e == nil || e.Function != "missing" || e.SourceDeclarations != 1 || e.Relationship != "selected-contract-mismatch" {
		t.Errorf("failed hop evidence=%+v", e)
	}

	if c.CandidateCount != 1 || len(c.Candidates) != 1 || filepath.Base(c.Candidates[0].File) != "B.cfc" {
		t.Errorf("failed hop candidates=%+v", c)
	}
	// The unrelated unique declaration must never repair the known A receiver.
	opt.Speculative = true
	guessed := Scan(vfs.OS{}, files, []string{filepath.Join(dir, "Use.cfc")}, opt)
	found := false

	for _, c := range guessed.Calls {
		if c.Function == "finish" {
			found = true
		}
	}

	if !found {
		t.Fatal("global uniqueness overrode a known receiver mismatch")
	}
}

func TestSpeculativeConnectionExposesUnprovenMethods(t *testing.T) {
	dir := t.TempDir()

	var files []string

	for n, s := range map[string]string{"A.cfc": `component { function ready(){} }`, "Use.cfc": `component { function use(bean){bean.ready();} }`} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, p)
	}

	rep := Scan(vfs.OS{}, files, nil, &Options{WorkspaceFolders: []string{dir}, Speculative: true})
	if len(rep.SpeculativeConnections) != 1 {
		t.Fatal(rep)
	}

	c := rep.SpeculativeConnections[0]
	if c.Ownership != "unproven" || len(c.Methods) != 1 || c.Methods[0] != "ready" || c.Policy != "sole-cfc-candidate" {
		t.Fatalf("missing fallback evidence: %+v", c)
	}
}

func TestAllAmbiguousSourceTargets(t *testing.T) {
	dir := t.TempDir()

	page := filepath.Join(dir, "Use.cfc")
	if err := os.WriteFile(page, []byte("component {function run(){var obj=new Use();obj.shared();}}"), 0o600); err != nil {
		t.Fatal(err)
	}

	files := []string{page}

	for i := 10; i > 0; i-- {
		p := filepath.Join(dir, fmt.Sprintf("Owner%02d.cfc", i))
		if err := os.WriteFile(p, []byte("component {\n function shared(){}\n}"), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, p)
	}

	for _, confidence := range []bool{false, true} {
		rep := Scan(vfs.OS{}, files, []string{page}, &Options{Candidates: true, Confidence: confidence, WorkspaceFolders: []string{dir}})
		if rep.Err != nil || len(rep.Calls) != 1 || rep.Calls[0].Inference != nil {
			t.Fatalf("%+v", rep)
		}

		data, err := json.Marshal(rep.Calls[0].MethodEvidence)
		if err != nil {
			t.Fatal(err)
		}

		var got MethodEvidence

		if err := json.Unmarshal(data, &got); err != nil || got.Ownership != "unproven" || len(got.PossibleTargets) != 10 {
			t.Fatalf("%s: %v", data, err)
		}

		for i, target := range got.PossibleTargets {
			if target.File != files[10-i] || target.Line != 1 {
				t.Fatalf("target %d: %+v", i, target)
			}
		}
	}
}
