# Hand-written scanners in `internal/lint`

Step 1 of [#635](https://github.com/cfmleditor/clif/issues/635), taken from the tree at 3f24d827.
88 functions read source text themselves. The issue says "about 30", which was too low.

`internal/lint/scanners_inventory_test.go` records what the helpers for one job answer on shared
input, so merging them changes an answer only on purpose. A recorded answer is not necessarily
right. "How it reads" comes from reading the code; only the jobs marked "Pinned" are tested.

## Where they disagree

| Input | Answers | Which is right |
|---|---|---|
| `"#f("x")#"` | three readers take the whole string, three stop at the inner quote | the whole string, in CFML |
| `name` (no value) | the parser answers `""`, as for unset; lint answers not found | same |

Step 3 moved the CFML string, `#...#` and comment readers onto `parser.CFMLStringEnd`,
`parser.HashExprEnd` and `parser.SkipCFMLComment`,
and step 4 the bracket and argument readers onto `parser.ClosingParen` and `parser.SkipOpaque`,
and step 5 the markup tag and attribute readers onto `parser.ReadMarkupTag`; the function count above is step 1's.
Step 8 moved the query, scope and suppression helpers onto the same readers. The query-safety
analysis reads comment-blanked text. `findPageForms` still ends a `<form>` at the first `>`: a test
holds it to the regular expression it replaced.
Step 6 put region classification in `internal/lint/regions.go`: `classifyRegions` (a file, by its
extension too), `regionsAt` (part of a file, offsets from its start) and `FileContext.IsScript`.

## What this means for the later steps

- Step 3 (one skipper): `parser.Scanner` (as `NewScriptScanner`) already answers every pinned CFML
  string case as CFML would. `\"` and a line break differ between CFML and JavaScript on purpose, so keep two skippers.
- Step 4 (brackets): no current helper handles comments or nested interpolation, so moving to the
  parser's tokens changes findings; each change is a fix to list.
- Step 5 (tags): prefer the parser's tag end and attribute readers.
- Job 8 (finding constructs in raw text) and the SQL walk are not named in the issue's steps.

## 1. Where a CFML or JavaScript string ends

Pinned: `TestScannersWhereAStringEnds`, against `parser.Scanner` and `parser.CFMLStringEnd`.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `jsLiteral` | `rules_security_jslex.go` | JavaScript: backslash escapes, ends at the line end unless a template literal. The one string reader for script bodies. | `scanScriptStrings` |
| `isInsideStringLiteral` | `rules_security.go` | Walks from the start to say whether an offset is quoted. No `#...#`. | `hasSafeWrapper`, `maskSafeWrapperCalls` |
| `containsQuotedFold` | `rules_security.go` | No escapes. | `appendWeakCryptoCall`, `findWeakHashAlg` |
| `unquoteSimpleLiteral` | `rules_security_extra.go` | A whole expression that is one literal with no `#`. | `checkDateFormatUppercaseD`, `checkHardcodedSecret`, `checkInsecureAppSettings`, `checkInsecureFileUpload` and 9 more |

## 2. Comments

Pinned: `TestScannersWhereACommentEnds`. `parser.CFMLCommentEnd` is the grammar's rule.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `findNextQuoteOrComment` | `rules_scope.go` | Finds `"`, `'`, `//`, `/*` or `<!---`. | `scanCFMLScriptTokens` |
| `scanCFMLScriptTokens` | `rules_scope.go` | `parser.Scanner` tokens; strings and comments between them by `parser.SkipOpaque`. | `checkIfWithoutBraces`, `scanScriptBodyScopeDepth`, `scriptBlockSegments` |
| `opensBlockComment` | `rules_security_jslex.go` | JavaScript `/*`, not after a backslash and only when closed. | `jsStringBytes`, `scanScriptStrings` |
| `skipSQLBlockComment` | `rules_query_syntax.go` | SQL `/* */`. | `scanSQLBody` |
| `jsStringBytes` | `rules_security_jslex.go` | Marks which bytes of a script body are in literals (`jsComment`, `jsLiteral`). | `scanMarkupTagsInChunk` |
| `hasPrecedingDocComment` | `rules_hints.go` | Looks backwards for `*/` or `--->`; no nesting. | `checkComponentHintMissing`, `checkFunctionHintMissing` |
| `precedingDocCommentBody` | `rules_hints.go` | As above, `/* */` only. | `checkArgHintMissingScript` |

## 3. Brackets, arguments and operators

Pinned: `TestScannersWhereAParenCloses`. `parser.ClosingParen` and `parser.SkipOpaque` read CFML strings and comments; `readJSBalancedParens` is JavaScript. `extractIdentRefs` (job 8) deliberately skips strings only, since it also reads attribute values.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `readBalancedParenText` | `rules_security.go` | Uses `parser.ClosingParen`. | `appendWeakCryptoCall`, `collectCodeCalls`, `scanScriptCallUntrusted` |
| `closesAtEnd` | `rules_queryparam_trusted.go` | Uses `parser.ClosingParen`. | `safeBuiltinValue`, `trusted` |
| `readJSBalancedParens` | `rules_security_gaps.go` | Counts brackets in a body's code (`jsCode`). | `scanJSWindowOpen` |
| `splitArgs` | `rules_queryparam_safe.go` | Top-level commas, all three bracket kinds; `parser.SkipOpaque`. | `checkDateFormatUppercaseD`, `checkImplicitCryptoAlgorithm`, `checkInsecureFileUpload`, `checkSessionCookieStructLiteral` and 8 more |
| `splitOperands` | `rules_queryparam_safe.go` | Top-level operators, `(` and `[` only; reports imbalance; `parser.SkipOpaque`. | `safeExpr` |
| `rhsAt` | `rules_queryparam_safe.go` | Where an assigned expression ends; `parser.SkipOpaque`. | `classifyOccurrence` |
| `splitStructEntry` | `rules_security_extra.go` | `key: value` or `key = value`. | `checkSessionCookieStructLiteral` |

## 4. `#...#` in text

Pinned: `TestScannersWhatIsInterpolated`. `parser.HashExprEnd` reads an expression; `hashExprEnd` is lint's tolerant use of it for text where a `#` may be a stray.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `forEachHashExpr` | `rules_queryparam.go` | Every expression in a text, nested ones included, by `hashExprEnd`. | the name and call collectors |
| `hashExprEnd` | `rules_queryparam.go` | `parser.TextHashExprEnd`: the next `#`, or the whole expression when that would split a string it opens. | `forEachHashExpr`, the query rules, `scanHashXSS` |
| `extractHashRootIdents` | `rules_naming.go` | Uses `forEachHashExpr`. | `collectVarNameSites` |
| `scanHashInterpolationsForUnused` | `rules_unused.go` | Uses `forEachHashExpr`. | `analyzeFuncUnused`, `scanScriptForUnused` |
| `scanHashForTargets` | `rules_workspace.go` | Uses `forEachHashExpr`. | `collectPrivateMethodRefs` |
| `scanHashExprsForCall` | `rules_script.go` | Uses `forEachHashExpr`, comments blanked. | `findScriptCalls` |
| `scanHashXSS` | `rules_security.go` | Uses `hashExprEnd`, one line. | `checkXSSUnescapedOutput` |
| `extractHashExprs` | `rules_security_gaps.go` | Uses `parser.HashExprEnd`. | `checkSecretInFormValue`, `scanSSRFCHttp` |
| `scanPoundExprs` | `rules_security_extra.go` | Uses `parser.HashExprEnd`, stepping over `<cf...>` tags to the first `>`. | `collectCodeCalls` |
| `readHashInterp` | `rules_security_xss.go` | Uses `parser.HashExprEnd`, on one line. | `scanAttrValueForXSS`, `scanXSSOutputContexts` |
| `forEachStringHashExpr` | `rules_scope.go` | Uses `parser.HashExprEnd`. | `checkGlobalVar`, `scanGlobalVarScript`, `scanScriptBodyScopeDepth` |
| `appendHashExprs` | `rules_structure.go` | Uses `parser.HashExprEnd`. | `globalVarTagPieces` |
| `scanHashExprsInRange` | `rules_scope.go` | Uses `parser.HashExprEnd`. | `scanCFTagForScope`, `scanCustomTagForScope` |
| `scanTagHashesForScope` | `rules_scope.go` | Uses `parser.HashExprEnd`, inside `<cfoutput>` only. | `analyzeCFMScope` |

## 5. Tags and attributes

Pinned: `TestScannersWhereATagEnds`, `TestScannersWhatAnAttributeHolds`. A page's markup tags are read by `parser.ReadMarkupTag`: hash-aware values, a lone `#` as text, CF tags among the attributes, CFML comments. `parser.CFTagEnd`, `parser.TagAttribute` and `parser.CFTags` read CF tags.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `tagCloseOffset` | `rules_scope.go` | `findMarkupTagEnd`; an unclosed tag runs to the end. | `collectCustomTagReturnVars`, `scanCFTagForScope`, `scanCustomTagForScope` |
| `findMarkupTagEnd` | `rules_security_gaps.go` | `parser.ReadMarkupTag`; returns -1 when unclosed. | `scanMarkupTagsInChunk`, `scanServerTag` |
| `findTagClosePos` | `suppress.go` | `parser.ReadMarkupTag`, giving a line and column. | `extendOverTarget` |
| `isSelfClosingTagOnLine` | `suppress.go` | The same, on one line. | `findMatchingCloseTagLine` |
| `skipTag` | `rules_queryparam.go` | `parser.CFTagEnd` for CF tags, else `parser.ReadMarkupTag`. | `advanceSQLMarkup`, `enclosingCFLoopTag`, `scanQueryBodyHashes`, `skipSQLQuoted` |
| `markupTagAttr` | `rules_security_gaps.go` | `parser.ReadMarkupTag`; the first of a name. | `checkHardcodedPermission`, `checkSecretInFormValue`, `checkWindowOpenNoNoopener`, `scanRawTextBody` and 1 more |
| `markupTagName` | `rules_security_jslex.go` | A tag name and whether it closes. | `scanMarkupTagsInChunk`, `scanServerTag` |
| `scanMarkupTagsInChunk` | `rules_security_gaps.go` | Walks markup, or the markup in a script body. | `scanMarkupTags`, `scanScriptBody`, `scanScriptStrings` |
| `scanScriptStrings` | `rules_security_jslex.go` | The string-by-string reading of a script body. | `scanScriptBody` |
| `scanServerTag` | `rules_security_jslex.go` | A CF or prefixed tag written in script code. | `scanScriptStrings` |
| `scanXSSOutputContexts` | `rules_security_xss.go` | Its own tag walk, tracking output and script state. | `checkXSSWrongEncodingContext` |
| `scanXSSMarkupTag` | `rules_security_xss.go` | One tag of that walk. | `scanXSSOutputContexts` |
| `scanHTMLTagAttributesForXSS` | `rules_security_xss.go` | `parser.ReadMarkupTag`, attribute by attribute. | `scanXSSMarkupTag` |
| `scanAttrValueForXSS` | `rules_security_xss.go` | `<cfoutput>` and `#...#` inside a value. | `scanHTMLTagAttributesForXSS` |
| `scanCFTagForScope` | `rules_scope.go` | Its own tag walk for the scope rules. | `scanTagHashesForScope` |
| `scanCustomTagForScope` | `rules_scope.go` | Imported tag prefixes. | `scanCFTagForScope` |
| `collectCustomTagReturnVars` | `rules_scope.go` | Custom tag and `cfmodule` calls. | `analyzeCFMScope`, `analyzeFunctionScope`, `collectTagInitVars` |
| `cfTagSpansOf` | `rules_queryparam_safe.go` | Where each tag's text lies, from the parser's tags. | `cfTagAngleSpans` |
| `inCFTag` | `rules_queryparam_safe.go` | Whether an offset is inside a tag (`parser.CFTags`). | `classifyOccurrence`, `inSQLText` |
| `enclosingCFLoopTag` | `rules_queryparam_safe.go` | The `<cfloop>` holding an offset. | `classifyOccurrence` |
| `isCFQueryEmbeddedTag` | `rules_query_syntax.go` | Tags allowed inside `<cfquery>`. | `advanceSQLMarkup`, `skipSQLQuoted` |
| `findPageForms` | `rules_unscoped_request.go` | Forms posting to a page. | `buildRequestParamIndex` |
| `formFields` | `rules_unscoped_request.go` | Names a form body submits. | `buildRequestParamIndex` |
| `findMatchingCloseTagLine` | `suppress.go` | Close tag, counting depth, over lines with CFML comments blanked. | `extendOverTarget` |
| `extendOverTarget` | `suppress.go` | What a suppression comment covers. | `addNextNonBlank` |
| `writtenPart` | `rules_security_gaps.go` | Drops tags and `#...#` from a value. | `isJSScriptType` |

## 6. SQL text

One family, only in the query rules. Not pinned: no second implementation to differ from, apart from the walk in `scanQueryBodyHashes`.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `scanSQLBody` | `rules_query_syntax.go` | Full walk of a query body. | `scanCFQueryTagBodies`, `scanSQLArgument` |
| `skipSQLQuoted` | `rules_query_syntax.go` | SQL strings and quoted identifiers, with `#...#` and embedded tags. | `scanSQLBody` |
| `scanQueryBodyHashes` | `rules_queryparam.go` | `#...#` outside `<cfqueryparam>`; does not read SQL strings. | `checkCFQueryParamReq`, `checkQueryParamReq` |

## 7. JavaScript constructs

Script bodies are read by `jsComment` and `jsLiteral` (`rules_security_jslex.go`); `jsCode` blanks
both, so the checks below search and match brackets in code alone.

Not pinned: each has one implementation.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `scanJSWindowOpen` | `rules_security_gaps.go` | `window.open` calls, searched in `jsCode`; not regular expressions. | `checkWindowOpenNoNoopener` |
| `isSwitchLabel` | `rules_security_gaps.go` | Reads backwards from a colon. | `jsReturnValueUsed` |
| `hasTernary` | `rules_security_gaps.go` | A `?` in a statement's code (`jsCode`). | `isSwitchLabel` |
| `braceOpensSwitch` | `rules_security_gaps.go` | Reads backwards from a brace of `jsCode`. | `isSwitchLabel` |
| `leadingJSStringPrefix` | `rules_security_gaps.go` | Static start of a URL argument. | `isSameOriginJSLiteral` |

## 8. Finding a construct in raw text

These search source text directly. Unless a caller blanks them first, a match in a string or comment counts.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `hasKeyedVariablesWrite` | `rules_scope.go` | `variables[key] =`. | `recordListLoopWrites` |
| `variablesWrites` | `rules_scope.go` | Writes through `variables`. | `recordVariablesWrites` |
| `hasMemberWritePrefix` | `rules_queryparam_safe.go` | `.name` or `[...]` followed by `=`. | `classifyOccurrence` |
| `hasScriptInclude` | `rules_queryparam_safe.go` | A script `include`. | `scopeClosed` |
| `isChrCall` | `rules_queryparam_safe.go` | `chr(n)`. | `safeExpr` |
| `findUnscopedDefined` | `rules_unscoped_request.go` | `isDefined`, `ParameterExists`. | `unscopedParams` |
| `findUnscopedParams` | `rules_unscoped_request.go` | Script `param`. | `unscopedParams` |
| `findSelfRequestRefs` | `rules_unscoped_request.go` | `URL.x`, `FORM.x`. | `requestEvidence` |
| `extractIdentRefs` | `rules_security_taint.go` | Variable names outside quotes. | `findArgTaintedRef`, `findSecretFormExprIdent`, `findTaintedRef`, `rhsArgSource` and 1 more |
| `onlyLiterals` | `rules_security_taint.go` | Whether an expression is all literals. | `clearsTaint` |
| `urlPrefixLocksHost` | `rules_security_extra.go` | Whether a URL fixes its host. | `buildArgEvents`, `clearsTaint`, `scanSSRFCHttp` |
| `leadingUninterpolatedText` | `rules_security_extra.go` | Text before the first `#`. | `urlPrefixLocksHost` |
| `findBraceBlockEndLine` | `suppress.go` | Counts braces outside strings and comments (`parser.SkipOpaque`). | `extendOverTarget` |
