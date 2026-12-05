package cfdebug

import (
	"strings"
	"testing"
)

// evalLiteral evaluates an expression that reads no variable, so it needs no
// server.
func evalLiteral(t *testing.T, src string) (string, error) {
	t.Helper()

	e, err := parseExpr(src)
	if err != nil {
		return "", err
	}

	ev := &evaluator{}

	v, err := ev.eval(e)
	if err != nil {
		return "", err
	}

	return ev.text(v), nil
}

func TestExpressionsCompute(t *testing.T) {
	for src, want := range map[string]string{
		"1 + 2 * 3":                         "7",
		"(1 + 2) * 3":                       "9",
		"2 ^ 3 ^ 2":                         "64", // left to right, as the operator table here reads
		"10 mod 4":                          "2",
		"10 % 4":                            "2",
		`7 \ 2`:                             "3",
		"7 / 2":                             "3.5",
		"-3 + 5":                            "2",
		"- (2 + 3)":                         "-5",
		`"a" & "b" & 1`:                     "ab1",
		`'it''s'`:                           "it's",
		`"say ""hi"""`:                      `say "hi"`,
		"1 eq 1.0":                          "true",
		`"ADA" eq "ada"`:                    "true",
		`"a" neq "b"`:                       "true",
		"3 gt 2 and 2 gt 1":                 "true",
		"3 gt 2 && 2 gt 5":                  "false",
		"1 gt 2 or 5 gt 4":                  "true",
		"1 gt 2 || 5 gt 6":                  "false",
		"not (1 eq 2)":                      "true",
		"!(1 eq 1)":                         "false",
		"1 != 2":                            "true",
		"1 <> 1":                            "false",
		"2 >= 2 and 2 <= 2":                 "true",
		`"Big BOOM" contains "boom"`:        "true",
		`"Big BOOM" does not contain "ok"`:  "true",
		`1 is not 2`:                        "true",
		`"x" is "x"`:                        "true",
		"true and yes":                      "true",
		"false or no":                       "false",
		"true eq 1":                         "true",
		"1 xor 0":                           "true",
		"len('héllo')":                      "5",
		"ucase('ab') & lcase('CD')":         "ABcd",
		"trim('  x ')":                      "x",
		"left('hello', 2)":                  "he",
		"right('hello', 2)":                 "lo",
		"right('hi', 10)":                   "hi",
		"mid('hello', 2, 3)":                "ell",
		"find('l', 'hello')":                "3",
		"findNoCase('L', 'hello')":          "3",
		"find('z', 'hello')":                "0",
		"listLen('a,b,,c')":                 "3",
		"listLen('a b', ' ')":               "2",
		"abs(-4)":                           "4",
		"ceiling(1.2)":                      "2",
		"floor(1.8)":                        "1",
		"int(-1.5)":                         "-2",
		"round(2.5)":                        "3",
		"min(3, 4)":                         "3",
		"max(3, 4)":                         "4",
		"val('12abc')":                      "12",
		"val('abc')":                        "0",
		"isNumeric('12')":                   "true",
		"isNumeric('x')":                    "false",
		"isNumeric(true)":                   "false",
		"isBoolean('yes')":                  "true",
		"isNull(null)":                      "true",
		`5 * 3 \ 2`:                         "7",
		"2 + 7 mod 4 * 2":                   "9",
		"true ? 1 : 2":                      "1",
		"1 gt 2 ? 'a' : 'b'":                "b",
		"1 gt 2 ? 'a' : 3 gt 2 ? 'c' : 'd'": "c",
		"(1 eq 1 ? 2 : 3) * 4":              "8",
		"null ?: 5":                         "5",
		"7 ?: 5":                            "7",
		"max(1 gt 0 ? 3 : 9, 4)":            "4",
		"LEN ( 'x' )":                       "", // a space before ( is not a call
	} {
		got, err := evalLiteral(t, src)
		if want == "" {
			if err == nil {
				t.Errorf("%s evaluated to %q, want an error", src, got)
			}

			continue
		}

		if err != nil {
			t.Errorf("%s: %v", src, err)

			continue
		}

		if got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}

func TestExpressionsRefuse(t *testing.T) {
	for src, why := range map[string]string{
		"":                  "empty",
		"1 +":               "ends",
		"(1 + 2":            "missing )",
		"1 / 0":             "division by zero",
		"7 mod 0":           "division by zero",
		`"abc" + 1`:         "not a number",
		"1 2":               "unexpected",
		"foo(1)":            "not available in a debugger expression",
		"len()":             "takes 1 argument",
		"left('x')":         "takes 2 argument",
		"createUUID()":      "not available",
		`"unclosed`:         "unclosed quote",
		"a.":                "name must follow",
		"a[1":               "unclosed [",
		"1 eq":              "ends",
		"1 ? 2":             "needs its :",
		"min(1, 2, 3)":      "takes 2 argument",
		"structCount('no')": "expected a struct",
	} {
		_, err := evalLiteral(t, src)
		if err == nil {
			t.Errorf("%q evaluated", src)

			continue
		}

		if !strings.Contains(err.Error(), why) {
			t.Errorf("%q: %v, want it to mention %q", src, err, why)
		}
	}
}

func TestExpressionPathsParse(t *testing.T) {
	e, err := parseExpr(`items[i + 1].name`)
	if err != nil {
		t.Fatal(err)
	}

	if e.kind != exPath || len(e.parts) != 3 || e.parts[1].dyn == nil || e.parts[2].seg.name != "name" {
		t.Fatalf("parts = %+v", e.parts)
	}

	if e.static() {
		t.Error("a path with a computed index is static")
	}

	e, err = parseExpr(`form["first-name"][2]`)
	if err != nil || !e.static() || len(e.parts) != 3 {
		t.Fatalf("static path = %+v, %v", e, err)
	}

	e, err = parseExpr("$this.field")
	if err != nil || e.parts[0].seg.name != "$this" {
		t.Fatalf("a JVM root: %+v, %v", e, err)
	}
}

func TestConditionShapes(t *testing.T) {
	for src, want := range map[string]string{
		"url.id eq 5":               `url.id eq "5"`,
		`name is 'Ada'`:             `name eq "Ada"`,
		"msg contains boom":         `msg contains "boom"`,
		"flag":                      "flag",
		"x==5":                      `x eq "5"`,
		"a gt 1 and b lt 2":         "a gt 1 and b lt 2",
		"arrayLen(items) gt 3":      "arrayLen(items) gt 3",
		`name eq Ada Lovelace`:      `name eq "Ada Lovelace"`,
		`msg does not contain "ok"`: `msg does not contain "ok"`,
	} {
		c, err := ParseCondition(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)

			continue
		}

		if got := c.String(); got != want {
			t.Errorf("%s printed as %s, want %s", src, got, want)
		}
	}
}

// TestExpressionsReadTheFrame evaluates expressions over the fixture's
// variables at line 24, where greeting, user and total are set.
func TestExpressionsReadTheFrame(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 24, "")
	h.waitStop()

	for src, want := range map[string]string{
		"total + 1":                                   "7",
		"total * 2 - 1":                               "11",
		"len(greeting)":                               "5",
		"arrayLen(user.roles)":                        "2",
		"arrayLen(user.roles) gt 1":                   "true",
		"structCount(user)":                           "2",
		"structKeyExists(user, 'name')":               "true",
		"structKeyExists(user, 'NOPE')":               "false",
		"isStruct(user) and isArray(user.roles)":      "true",
		"isArray(user)":                               "false",
		"user.roles[1 + 1]":                           `"dev"`,
		`user["na" & "me"]`:                           `"Ada"`,
		"user.roles[arrayLen(user.roles)]":            `"dev"`,
		"greeting & ' ' & user.name":                  `"hello Ada"`,
		"ucase(user.name) eq 'ADA'":                   "true",
		"isDefined('user.name')":                      "true",
		"isDefined('user.nope')":                      "false",
		"isDefined('nosuchvar')":                      "false",
		"isNull(nosuchvar)":                           "true",
		"isNull(user.name)":                           "false",
		"isNull(user.nickname)":                       "true",
		"user.nickname ?: 'none'":                     `"none"`,
		"user.roles[9] ?: 'none'":                     `"none"`,
		"isNull(user.nickname) or user.nickname gt 5": "true",
		"user.name eq Ada":                            "true",
		"greeting eq report.pdf":                      "false",
		"arrayIsEmpty(user.roles)":                    "false",
		"user.name contains 'da' and total gt 5":      "true",
		"left(greeting, 2) eq 'he'":                   "true",
	} {
		v, err := h.s.Evaluate(0, 0, src)
		if err != nil {
			t.Errorf("%s: %v", src, err)

			continue
		}

		got := v.Value
		if got != want {
			t.Errorf("%s = %s, want %s", src, got, want)
		}
	}

	// A path still comes back expandable; a computed value does not.
	if v, err := h.s.Evaluate(0, 0, "user"); err != nil || v.Ref == 0 {
		t.Errorf("a path lost its reference: %+v, %v", v, err)
	}

	if v, err := h.s.Evaluate(0, 0, "total + 1"); err != nil || v.Ref != 0 || v.Type != "number" {
		t.Errorf("a number = %+v, %v", v, err)
	}

	for _, bad := range []string{"nosuchvar + 1", "user.roles[9]", "greeting + 1", "arrayLen(greeting)"} {
		if _, err := h.s.Evaluate(0, 0, bad); err == nil {
			t.Errorf("%s evaluated", bad)
		}
	}
}

// TestCompoundConditions stops only where the whole condition holds.
func TestCompoundConditions(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 24, "url.id gte 2 and arrayLen(user.roles) eq 2 and not (url.id eq 4)")

	st := h.waitStop()
	wantAt(t, st, "index.cfm", 24)

	if got := h.eval("url.id"); got != `"2"` {
		t.Fatalf("stopped with url.id = %s, want the first request the condition holds for, 2", got)
	}

	if st.ConditionError != "" {
		t.Errorf("condition error: %s", st.ConditionError)
	}

	// A condition that cannot be read stops, and says why.
	h.s.DeleteBreakpoint(0)
	h.breakAt("index.cfm", 24, "nosuchvar gt 1")

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	st = h.waitStop()
	if !strings.Contains(st.ConditionError, "nosuchvar") {
		t.Errorf("condition error = %q", st.ConditionError)
	}
}

func TestAKeyThatStartsWithADigitIsAPath(t *testing.T) {
	e, err := parseExpr("variables.codes.404")
	if err != nil || e.kind != exPath || len(e.parts) != 3 || e.parts[2].seg.name != "404" {
		t.Fatalf("parsed %+v, %v", e, err)
	}
}

func TestFindWithAnEmptyNeedleIsZero(t *testing.T) {
	if got, err := evalLiteral(t, "find('', 'abc')"); err != nil || got != "0" {
		t.Errorf("find('', 'abc') = %q, %v", got, err)
	}
}

func TestAnUnquotedValueWithADashIsText(t *testing.T) {
	for _, src := range []string{"url.id eq abc-123", "date eq 2024-01-01", "sku eq A-100"} {
		c, err := ParseCondition(src)
		if err != nil || c.Op != "eq" || c.Literal == "" {
			t.Errorf("%s: %+v, %v", src, c, err)
		}
	}
}
