package lint

import (
	"fmt"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
)

const sqlNolockHintMessage = "Avoid using NOLOCK hints in CFML queries; they can cause dirty, phantom, or missing reads."

func init() {
	registerExtraQuerySyntaxRules(DefaultRegistry)
}

func registerExtraQuerySyntaxRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "SQL_ALLOWED_KEYWORD",
		DefaultSeverity: "WARNING",
		Check:           checkSQLAllowedKeyword,
	})
	reg.Register(Rule{
		Code:            "SQL_MUTATION_WITHOUT_WHERE",
		DefaultSeverity: "WARNING",
		Check:           checkSQLMutationWithoutWhere,
	})
	reg.Register(Rule{
		Code:            "SQL_NOLOCK_HINT",
		DefaultSeverity: "WARNING",
		Check:           checkSQLNolockHint,
	})
}

type sqlKeywordMatch struct {
	offset  int
	keyword string
}

// sqlAllowedLeadingKeywords are the statement-leading keywords accepted by
// Adobe ColdFusion's Allowed SQL validation (CF 2025 U15 / CF 2023 U27,
// APSB26-192) when any option is unticked.
var sqlAllowedLeadingKeywords = map[string]bool{
	"select":  true,
	"insert":  true,
	"update":  true,
	"delete":  true,
	"create":  true,
	"drop":    true,
	"alter":   true,
	"grant":   true,
	"revoke":  true,
	"exec":    true,
	"execute": true,
	"with":    true,
}

// sqlBranchArtefacts are SQL clause keywords that can appear at the start of a
// <cfquery> body due to conditional <cfif> branches. They are ignored on the
// first statement of a query body, but flagged after a semicolon.
var sqlBranchArtefacts = map[string]bool{
	"union":  true,
	"where":  true,
	"and":    true,
	"or":     true,
	"order":  true,
	"group":  true,
	"from":   true,
	"having": true,
	"else":   true,
	"on":     true,
	"join":   true,
	"inner":  true,
	"left":   true,
	"right":  true,
	"outer":  true,
	"full":   true,
	"cross":  true,
	"values": true,
}

func checkSQLAllowedKeyword(fc *FileContext) []report.Issue {
	a := fc.querySyntaxAnalysis()
	if len(a.disallowedKeywords) == 0 {
		return nil
	}

	out := make([]report.Issue, 0, len(a.disallowedKeywords))
	for _, m := range a.disallowedKeywords {
		msg := fmt.Sprintf("SQL statement starts with '%s', which ColdFusion's Allowed SQL validation rejects when any option is unticked.", m.keyword)
		out = append(out, fc.IssueAt(m.offset, msg, m.keyword))
	}

	return out
}

func checkSQLMutationWithoutWhere(fc *FileContext) []report.Issue {
	a := fc.querySyntaxAnalysis()
	if len(a.mutationsNoWhere) == 0 {
		return nil
	}

	out := make([]report.Issue, 0, len(a.mutationsNoWhere))
	for _, m := range a.mutationsNoWhere {
		msg := fmt.Sprintf("SQL %s statement has no WHERE clause.", m.keyword)
		out = append(out, fc.IssueAt(m.offset, msg, m.keyword))
	}

	return out
}

func checkSQLNolockHint(fc *FileContext) []report.Issue {
	a := fc.querySyntaxAnalysis()
	if len(a.nolockHints) == 0 {
		return nil
	}

	out := make([]report.Issue, 0, len(a.nolockHints))
	for _, off := range a.nolockHints {
		out = append(out, fc.IssueAt(off, sqlNolockHintMessage, "NOLOCK"))
	}

	return out
}

type sqlStmtTracker struct {
	out        *querySyntaxAnalysis
	isQoQ      bool
	stmtIndex  int
	parenDepth int
	hasFirst   bool
	firstKW    string
	firstOff   int
	hasWhere   bool
}

func newSQLStmtTracker(out *querySyntaxAnalysis, isQoQ bool) sqlStmtTracker {
	return sqlStmtTracker{
		out:      out,
		isQoQ:    isQoQ,
		firstOff: -1,
	}
}

func (t *sqlStmtTracker) onDynamic() {
	if !t.hasFirst {
		t.hasFirst = true
	}
}

func (t *sqlStmtTracker) onLParen() {
	if !t.hasFirst {
		t.hasFirst = true
	}

	t.parenDepth++
}

func (t *sqlStmtTracker) onRParen() {
	if t.parenDepth > 0 {
		t.parenDepth--
	}
}

func (t *sqlStmtTracker) onLBrace(body string, i int) {
	if !t.hasFirst && lex.HasPrefixFold(body[i:], "{call") {
		t.hasFirst = true
	}
}

func (t *sqlStmtTracker) onWord(body string, start, end, fileOff int) {
	low := strings.ToLower(body[start:end])

	if !t.hasFirst {
		t.hasFirst = true
		t.firstKW = low
		t.firstOff = fileOff

		if !t.isQoQ && fileOff >= 0 && isDisallowedSQLKeyword(low, t.stmtIndex) {
			t.out.disallowedKeywords = append(t.out.disallowedKeywords, sqlKeywordMatch{offset: fileOff, keyword: low})
		}

		return
	}

	if t.parenDepth == 0 && low == "where" {
		t.hasWhere = true
	}

	if !t.isQoQ && t.parenDepth > 0 && low == "nolock" && fileOff >= 0 && isSQLHintToken(body, start, end) {
		t.out.nolockHints = append(t.out.nolockHints, fileOff)
	}
}

func (t *sqlStmtTracker) onSemicolon() {
	t.finishStatement()
	t.stmtIndex++
}

func (t *sqlStmtTracker) finishStatement() {
	if (t.firstKW == "update" || t.firstKW == "delete") && !t.hasWhere && t.firstOff >= 0 {
		t.out.mutationsNoWhere = append(t.out.mutationsNoWhere, sqlKeywordMatch{
			offset:  t.firstOff,
			keyword: strings.ToUpper(t.firstKW),
		})
	}

	t.hasFirst = false
	t.firstKW = ""
	t.firstOff = -1
	t.hasWhere = false
	t.parenDepth = 0
}

func isDisallowedSQLKeyword(low string, stmtIndex int) bool {
	if sqlAllowedLeadingKeywords[low] {
		return false
	}

	if stmtIndex == 0 && sqlBranchArtefacts[low] {
		return false
	}

	return true
}

// isSQLHintToken reports whether body[start:end] sits as a standalone table
// hint item inside parentheses: preceded by '(' or ',' and followed by ')' or ','.
func isSQLHintToken(body string, start, end int) bool {
	prev := start - 1
	for prev >= 0 && lex.IsRegexpSpace(body[prev]) {
		prev--
	}

	if prev < 0 || (body[prev] != '(' && body[prev] != ',') {
		return false
	}

	next := end
	for next < len(body) && lex.IsRegexpSpace(body[next]) {
		next++
	}

	return next < len(body) && (body[next] == ')' || body[next] == ',')
}

func isSQLWordStart(c byte) bool {
	return isASCIIAlpha(c) || c == '_' || c == '@'
}

func isSQLWordPart(c byte) bool {
	return isSQLWordStart(c) || (c >= '0' && c <= '9')
}
