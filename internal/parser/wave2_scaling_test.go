package parser

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLocalNamesCloneParentChain(t *testing.T) {
	const (
		locals   = 500
		closures = 1000
	)

	root := &localNames{}
	for i := range locals {
		root.add(fmt.Sprintf("v%d", i))
	}

	start := time.Now()

	for i := range closures {
		child := root.clone()
		child.add(fmt.Sprintf("c%d", i))

		if !child.has("v0") || !child.has(fmt.Sprintf("v%d", locals-1)) {
			t.Fatalf("child closure missing parent local")
		}

		if !child.has(fmt.Sprintf("c%d", i)) {
			t.Fatalf("child closure missing own local")
		}
	}

	elapsed := time.Since(start)

	if root.has("c0") {
		t.Fatalf("child local leaked into parent")
	}

	if elapsed > 1*time.Second {
		t.Fatalf("cloning %d closures over %d locals took %v; expected O(1) clone", closures, locals, elapsed)
	}
}

func TestSplitTagIslandsLineNumbersIncremental(t *testing.T) {
	const count = 1000

	var b strings.Builder

	for i := range count {
		fmt.Fprintf(&b, "x = %d;\n```<cfset y = %d>```\n", i, i)
	}

	regions := []Region{{Kind: RegionScript, StartLine: 0, Text: b.String(), Offset: 0}}

	start := time.Now()
	out := splitTagIslands(regions)
	elapsed := time.Since(start)

	if len(out) != count+1 {
		t.Fatalf("expected %d regions, got %d", count+1, len(out))
	}

	// Each pair adds 2 lines: line 0 is `x = 0;`, line 1 is ```<cfset y = 0>```.
	if out[1].StartLine != 1 || out[count].StartLine != 2*(count-1)+1 {
		t.Fatalf("island StartLines = (%d, %d), want (1, %d)", out[1].StartLine, out[count].StartLine, 2*(count-1)+1)
	}

	if elapsed > 1*time.Second {
		t.Fatalf("splitTagIslands took %v for %d islands; expected O(N)", elapsed, count)
	}
}

func TestArrowBeforeQuoteParityIncremental(t *testing.T) {
	if arrowBefore(`a="x => y" b='z => w'`) {
		t.Fatal("quoted arrows should not match")
	}

	if !arrowBefore(`a="x => y" fn=(v) => v + 1`) {
		t.Fatal("unquoted arrow after quoted arrow should match")
	}

	const count = 5000

	text := strings.Repeat(`a="x => y" `, count)

	start := time.Now()
	got := arrowBefore(text)
	elapsed := time.Since(start)

	if got {
		t.Fatal("all arrows are quoted; expected false")
	}

	if elapsed > 1*time.Second {
		t.Fatalf("arrowBefore took %v on %d quoted arrows; expected O(N)", elapsed, count)
	}
}

func TestApplyChainedReturnLookupIndexed(t *testing.T) {
	refs := make([]ComponentRef, 0, 25)
	for i := range 20 {
		refs = append(refs, ComponentRef{Variable: fmt.Sprintf("v%d", i), Component: fmt.Sprintf("app.C%d", i)})
	}

	// Chain two refs where the second depends on the updated Component of the first.
	refs = append(refs,
		ComponentRef{Variable: "first", ChainBase: "v0", ChainMethod: "step1"},
		ComponentRef{Variable: "second", ChainBase: "first", ChainMethod: "step2"},
	)

	pr := &ParseResult{
		ComponentRefs: refs,
		FuncLookup: func(comp, method string) string {
			if comp == "app.C0" && method == "step1" {
				return "app.Step1"
			}

			if comp == "app.Step1" && method == "step2" {
				return "app.Step2"
			}

			return ""
		},
	}

	pr.applyChainedReturnLookup()

	if got := pr.ComponentRefs[20].Component; got != "app.Step1" {
		t.Fatalf("first.Component = %q, want app.Step1", got)
	}

	if got := pr.ComponentRefs[21].Component; got != "app.Step2" {
		t.Fatalf("second.Component = %q, want app.Step2", got)
	}
}
