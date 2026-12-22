package parser

import (
	"iter"
	"strings"
)

// maxFuncScan is how many functions a file may have before a lookup by name
// reads an index of them: a short list is quicker read through.
const maxFuncScan = 16

// funcNames is where each function name, lowercased, is in a parse's Funcs.
// arguments holds the name, lowercased, of every argument of any of them. from
// and count say which Funcs it was made of.
type funcNames struct {
	at        map[string][]int
	arguments map[string]struct{}
	from      *FunctionDef
	count     int
}

// FuncNamed is the first function the file declares called name, in any
// letter case, or nil.
func (pr *ParseResult) FuncNamed(name string) *FunctionDef {
	for f := range pr.FuncsNamed(name) {
		return f
	}

	return nil
}

// FuncsNamed yields every function the file declares called name, in any
// letter case, in the order they are written. It is asked for every call in
// the file, so reading every function each time was quadratic.
func (pr *ParseResult) FuncsNamed(name string) iter.Seq[*FunctionDef] {
	return func(yield func(*FunctionDef) bool) {
		if len(pr.Funcs) <= maxFuncScan || !isASCII(name) {
			for i := range pr.Funcs {
				if strings.EqualFold(pr.Funcs[i].Name, name) && !yield(&pr.Funcs[i]) {
					return
				}
			}

			return
		}

		for _, i := range pr.funcsAt(name) {
			if !yield(&pr.Funcs[i]) {
				return
			}
		}
	}
}

// mayBeArgument is false when no function of the file takes an argument called
// name, in any letter case.
func (pr *ParseResult) mayBeArgument(name string) bool {
	if len(pr.Funcs) <= maxFuncScan || !isASCII(name) {
		return true
	}

	var buf foldScratch

	_, ok := pr.namesOfFuncs().arguments[string(buf.lowerFold(name))]

	return ok
}

// funcsAt is where the functions called name are in Funcs, which holds some.
func (pr *ParseResult) funcsAt(name string) []int {
	var buf foldScratch

	return pr.namesOfFuncs().at[string(buf.lowerFold(name))]
}

// namesOfFuncs is the index of Funcs, which holds some, made when it is asked
// for and Funcs is not what it was made of.
func (pr *ParseResult) namesOfFuncs() funcNames {
	pr.funcNamesMu.Lock()
	defer pr.funcNamesMu.Unlock()

	if n := &pr.funcNames; n.at == nil || n.from != &pr.Funcs[0] || n.count != len(pr.Funcs) {
		at, arguments := make(map[string][]int, len(pr.Funcs)), map[string]struct{}{}
		for i := range pr.Funcs {
			key := strings.ToLower(pr.Funcs[i].Name)
			at[key] = append(at[key], i)

			for j := range pr.Funcs[i].Arguments {
				arguments[strings.ToLower(pr.Funcs[i].Arguments[j].Name)] = struct{}{}
			}
		}

		pr.funcNames = funcNames{at: at, arguments: arguments, from: &pr.Funcs[0], count: len(pr.Funcs)}
	}

	return pr.funcNames
}
