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
| `"a#b" x` (unpaired `#`) | `readCFMLStringEnd` runs past the closing quote, `scanHashString` gives up | the others stop at the quote |
| `#f("#")#` | `forEachHashExpression` cuts it at the quoted `#` | the whole expression |
| `("#g(")")#")` | all four paren readers close at the inner `)` | none is right |
| `(a /* ) */ b)`, `// )`, `<!--- ) --->` | all four close inside the comment | none is right |
| `<cfset k="#f("a>b")#">` | only `parser.CFTagEnd` reaches the real `>` | the parser |
| `<a <!--- > ---> b>` | the lint readers end inside the comment, `parser.CFTagEnd` gives up | none is right |
| `name="#f("x")#"`, `name="a""b"` | lint cuts both short | the parser |
| `name=v/`, `name=v>` | lint keeps the `/` or `>` | the parser |
| `name` (no value) | the parser answers `""`, as for unset; lint answers not found | same |
| `a.name="c" name="d"` | lint reads `c`, the parser `d` | `d` |

## What this means for the later steps

- Step 3 (one skipper): `parser.Scanner` (as `NewScriptScanner`) already answers every pinned CFML
  string case as CFML would. `\"` and a line break differ between CFML and JavaScript on purpose, so keep two skippers.
- Step 4 (brackets): no current helper handles comments or nested interpolation, so moving to the
  parser's tokens changes findings; each change is a fix to list.
- Step 5 (tags): prefer the parser's tag end and attribute readers.
- Job 8 (finding constructs in raw text) and the SQL walk are not named in the issue's steps.

## 1. Where a CFML or JavaScript string ends

Pinned: `TestScannersWhereAStringEnds`, against `parser.Scanner`. `lex.ClosingQuote` already exists.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `skipQuoted` | `rules_queryparam_safe.go` | Doubled quote escapes. `#...#` is not read. | `closesAtEnd`, `rhsAt`, `safeBuiltinValue`, `safeExpr` and 2 more |
| `readCFMLStringEnd` | `rules_scope.go` | Doubled quote, `##`, and `#...#` with strings inside. An unpaired `#` runs on past the closing quote. | `scanCFMLScriptTokens`, `skipHashExprInString` |
| `skipHashExprInString` | `rules_scope.go` | The `#...#` half of the above. | `appendHashExprs`, `forEachStringHashExpr`, `readCFMLStringEnd`, `scanHashExprsInRange` and 1 more |
| `scanHashString` | `rules_queryparam.go` | As `readCFMLStringEnd`, but gives up at a line end or an unpaired `#`. | `scanHashExpr` |
| `scanHashExpr` | `rules_queryparam.go` | The `#...#` half of the above. | `hashExprEnd`, `scanHashString` |
| `jsLiteral` | `rules_security_jslex.go` | JavaScript: backslash escapes, ends at the line end unless a template literal. | `scanScriptStrings` |
| `skipJSString` | `rules_security_gaps.go` | JavaScript: backslash escapes, runs across lines. | `hasTernary`, `jsStringBytes`, `readJSBalancedParens`, `scanJSWindowOpen` |
| `isInsideStringLiteral` | `rules_security.go` | Walks from the start to say whether an offset is quoted. No `#...#`. | `hasSafeWrapper`, `maskSafeWrapperCalls` |
| `containsQuotedFold` | `rules_security.go` | No escapes. | `appendWeakCryptoCall`, `findWeakHashAlg` |
| `unquoteSimpleLiteral` | `rules_security_extra.go` | A whole expression that is one literal with no `#`. | `checkDateFormatUppercaseD`, `checkHardcodedSecret`, `checkInsecureAppSettings`, `checkInsecureFileUpload` and 9 more |

## 2. Comments

Pinned: `TestScannersWhereACommentEnds`. `parser.CFMLCommentEnd` is the grammar's rule.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `skipCFMLComment` | `rules_security_xss.go` | Nested `<!--- --->`. Agrees with `parser.SkipCFMLComment` on every pinned case. | `scanXSSOutputContexts` |
| `findNextQuoteOrComment` | `rules_scope.go` | Finds `"`, `'`, `//`, `/*` or `<!---`. | `scanCFMLScriptTokens` |
| `scanCFMLScriptTokens` | `rules_scope.go` | `parser.Scanner` tokens, with its own string and comment handling around them. | `checkIfWithoutBraces`, `scanScriptBodyScopeDepth`, `scriptBlockSegments` |
| `opensBlockComment` | `rules_security_jslex.go` | JavaScript `/*`, not after a backslash and only when closed. | `jsStringBytes`, `scanScriptStrings` |
| `skipSQLBlockComment` | `rules_query_syntax.go` | SQL `/* */`. | `scanSQLBody` |
| `jsStringBytes` | `rules_security_gaps.go` | Marks which bytes of a script body are inside literals. | `scanMarkupTagsInChunk` |
| `hasPrecedingDocComment` | `rules_hints.go` | Looks backwards for `*/` or `--->`; no nesting. | `checkComponentHintMissing`, `checkFunctionHintMissing` |
| `precedingDocCommentBody` | `rules_hints.go` | As above, `/* */` only. | `checkArgHintMissingScript` |

## 3. Brackets, arguments and operators

Pinned: `TestScannersWhereAParenCloses`. None of the four reads comments or `#...#` inside a string.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `findMatchingParen` | `rules_security.go` | Offset of the `)`. Doubled quote escapes. | `dropValidatedBranch`, `maskSafeWrapperCalls`, `maskTypedJavaCast`, `validates` |
| `readBalancedParenText` | `rules_security.go` | The same walk, returning the text. | `appendWeakCryptoCall`, `collectCodeCalls`, `scanScriptCallUntrusted` |
| `closesAtEnd` | `rules_queryparam_trusted.go` | The same walk, asking whether the `)` is last. | `safeBuiltinValue`, `trusted` |
| `readJSBalancedParens` | `rules_security_gaps.go` | JavaScript strings. | `scanJSWindowOpen` |
| `splitArgs` | `rules_queryparam_safe.go` | Top-level commas. All three bracket kinds. | `checkDateFormatUppercaseD`, `checkImplicitCryptoAlgorithm`, `checkInsecureFileUpload`, `checkSessionCookieStructLiteral` and 8 more |
| `splitOperands` | `rules_queryparam_safe.go` | Top-level operators. `(` and `[` only; reports imbalance. | `safeExpr` |
| `rhsAt` | `rules_queryparam_safe.go` | Where an assigned expression ends. | `classifyOccurrence` |
| `splitStructEntry` | `rules_security_extra.go` | `key: value` or `key = value`. | `checkSessionCookieStructLiteral` |

## 4. `#...#` in text

Pinned: `TestScannersWhatIsInterpolated`. The four with nothing to say about strings end a span at the next `#`, so `#f("#")#` is cut short.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `forEachHashExpression` | `rules_naming.go` | Next `#`; skips `##`. | `collectVarNameSites` |
| `extractHashRootIdents` | `rules_naming.go` | Next `#`; does not skip `##`. | `collectVarNameSites` |
| `scanHashInterpolationsForUnused` | `rules_unused.go` | Next `#`; skips `##`. | `analyzeFuncUnused`, `scanScriptForUnused` |
| `scanHashForTargets` | `rules_workspace.go` | Next `#`; skips `##`. | `collectPrivateMethodRefs` |
| `scanHashExprsForCall` | `rules_script.go` | Next `#`; skips `##` and comments (not nested). | `findScriptCalls` |
| `scanHashXSS` | `rules_security.go` | Next `#` on the line; nested comments. | `checkXSSUnescapedOutput` |
| `extractHashExprs` | `rules_security_gaps.go` | Skips strings (no doubled quote) and counts parentheses. | `checkSecretInFormValue`, `scanSSRFCHttp` |
| `scanPoundExprs` | `rules_security_extra.go` | As `extractHashExprs`, stepping over `<cf...>` tags to the first `>`. | `collectCodeCalls` |
| `readHashInterp` | `rules_security_xss.go` | As `extractHashExprs`, on one line, with doubled quotes. | `scanAttrValueForXSS`, `scanXSSOutputContexts` |
| `forEachStringHashExpr` | `rules_scope.go` | Uses `skipHashExprInString`. | `checkGlobalVar`, `scanGlobalVarScript`, `scanScriptBodyScopeDepth` |
| `appendHashExprs` | `rules_structure.go` | Uses `skipHashExprInString`. | `globalVarTagPieces` |
| `scanHashExprsInRange` | `rules_scope.go` | Uses `skipHashExprInString`. | `scanCFTagForScope`, `scanCustomTagForScope` |
| `scanTagHashesForScope` | `rules_scope.go` | Uses `skipHashExprInString`, inside `<cfoutput>` only. | `analyzeCFMScope` |

## 5. Tags and attributes

Pinned: `TestScannersWhereATagEnds`, `TestScannersWhatAnAttributeHolds`. `parser.CFTagEnd`, `parser.TagAttribute` and `parser.CFTags` already exist.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `findTagClose` | `rules_security_xss.go` | Quote to quote, then `>`. | `scanAttrValueForXSS`, `scanHTMLTagAttributesForXSS`, `scanXSSMarkupTag` |
| `findTagCloseOffset` | `rules_scope.go` | The same; an unclosed tag runs to the end. | `collectCustomTagReturnVars`, `scanCFTagForScope`, `scanCustomTagForScope` |
| `findMarkupTagEnd` | `rules_security_gaps.go` | The same; returns -1 when unclosed. | `scanMarkupTagsInChunk`, `scanServerTag` |
| `findTagClosePos` | `suppress.go` | The same, over lines. | `extendOverTarget` |
| `isSelfClosingTagOnLine` | `suppress.go` | The same, on one line. | `findMatchingCloseTagLine` |
| `skipTag` | `rules_queryparam.go` | `parser.CFTagEnd` for CF tags, else quote to quote. | `advanceSQLMarkup`, `enclosingCFLoopTag`, `scanQueryBodyHashes`, `skipSQLQuoted` |
| `markupTagAttr` | `rules_security_gaps.go` | An attribute value ends at the next matching quote; an unquoted one keeps `/` and `>`. | `checkHardcodedPermission`, `checkSecretInFormValue`, `checkWindowOpenNoNoopener`, `scanRawTextBody` and 1 more |
| `extractTagAttr` | `rules_scope.go` | The same rules as `markupTagAttr`, written again. | `collectCustomTagReturnVars` |
| `markupTagName` | `rules_security_jslex.go` | A tag name and whether it closes. | `scanMarkupTagsInChunk`, `scanServerTag` |
| `scanMarkupTagsInChunk` | `rules_security_gaps.go` | Walks markup, or the markup in a script body. | `scanMarkupTags`, `scanScriptBody`, `scanScriptStrings` |
| `scanScriptStrings` | `rules_security_jslex.go` | The string-by-string reading of a script body. | `scanScriptBody` |
| `scanServerTag` | `rules_security_jslex.go` | A CF or prefixed tag written in script code. | `scanScriptStrings` |
| `scanXSSOutputContexts` | `rules_security_xss.go` | Its own tag walk, tracking output and script state. | `checkXSSWrongEncodingContext` |
| `scanXSSMarkupTag` | `rules_security_xss.go` | One tag of that walk. | `scanXSSOutputContexts` |
| `scanHTMLTagAttributesForXSS` | `rules_security_xss.go` | Attribute by attribute. | `scanXSSMarkupTag` |
| `scanAttrValueForXSS` | `rules_security_xss.go` | `<cfoutput>` and `#...#` inside a value. | `scanHTMLTagAttributesForXSS` |
| `scanCFTagForScope` | `rules_scope.go` | Its own tag walk for the scope rules. | `scanTagHashesForScope` |
| `scanCustomTagForScope` | `rules_scope.go` | Imported tag prefixes. | `scanCFTagForScope` |
| `collectCustomTagReturnVars` | `rules_scope.go` | Custom tag and `cfmodule` calls. | `analyzeCFMScope`, `analyzeFunctionScope`, `collectTagInitVars` |
| `scanCFTagAngleSpans` | `rules_queryparam_safe.go` | CF tag brackets; quotes are not read. | `cfTagAngleSpans` |
| `inCFTag` | `rules_queryparam_safe.go` | Whether an offset is inside a CF tag; quotes are not read. | `classifyOccurrence`, `inSQLText` |
| `enclosingCFLoopTag` | `rules_queryparam_safe.go` | The `<cfloop>` holding an offset. | `classifyOccurrence` |
| `isCFQueryEmbeddedTag` | `rules_query_syntax.go` | Tags allowed inside `<cfquery>`. | `advanceSQLMarkup`, `skipSQLQuoted` |
| `findPageForms` | `rules_unscoped_request.go` | Forms posting to a page. | `buildRequestParamIndex` |
| `formFields` | `rules_unscoped_request.go` | Names a form body submits. | `buildRequestParamIndex` |
| `findMatchingCloseTagLine` | `suppress.go` | Close tag, counting depth; skips comments (not nested). | `extendOverTarget` |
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

Not pinned: each has one implementation.

| Function | File | How it reads | Callers |
|---|---|---|---|
| `scanJSWindowOpen` | `rules_security_gaps.go` | `window.open` calls; skips strings and comments, not regular expressions. | `checkWindowOpenNoNoopener` |
| `isSwitchLabel` | `rules_security_gaps.go` | Reads backwards from a colon. | `jsReturnValueUsed` |
| `hasTernary` | `rules_security_gaps.go` | A `?` outside strings. | `isSwitchLabel` |
| `braceOpensSwitch` | `rules_security_gaps.go` | Reads backwards from a brace; strings are not read. | `isSwitchLabel` |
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
| `findBraceBlockEndLine` | `suppress.go` | Counts braces, including those in strings and comments. | `extendOverTarget` |
