package libinjection

import "strings"

// fold is the port of libinjection_sqli_fold in libinjection's
// src/libinjection_sqli.c. The C function is a single loop; here each of its
// rule blocks is a helper, kept in the C order and named after the C rule, so
// that upstream fixes can be ported rule by rule.
//
// Every C rule ends in one of three ways: `continue` (restart the loop),
// `return`, or neither (go on to the next stage of the loop). A rule helper
// reports which with a foldAction. Within a stage the rules form an
// if/else-if chain: the first rule that matches wins and the rest are not
// tried, exactly as in C.

// foldAction is the outcome of one fold rule.
type foldAction uint8

const (
	// foldNoMatch: the rule does not apply; try the next rule.
	foldNoMatch foldAction = iota
	// foldNext: the rule applied and does not `continue` in C; skip the
	// remaining rules of the stage and go on to the next stage.
	foldNext
	// foldRestart: the rule applied and ends in `continue`; restart the loop.
	foldRestart
	// foldReturn: the rule applied and ends fold; fold returns left.
	foldReturn
)

// sqliFolder holds the loop state of fold, shared by its rule helpers.
type sqliFolder struct {
	s *sqliState
	// pos is the position of where the next token goes.
	pos int
	// left is a count of how many tokens are already folded or processed
	// (i.e. part of the fingerprint).
	left int
	// more is false once tokenize has run out of input.
	more bool
	// halted is set when a rule returned foldReturn.
	halted bool
	// lastComment is the most recent comment token, cleared (by category)
	// when a non-comment token follows it.
	lastComment sqliToken
}

// parses and folds input, up to 5 tokens
func (s *sqliState) fold() int {
	f := sqliFolder{s: s, more: true}

	// Skip all initial comments, left parentheses, SQL types and unary
	// operators.
	s.current = &s.tokenVec[0]
	for f.more {
		f.more = s.tokenize()
		if !isSkippedLeadingToken(s.current) {
			break
		}
	}
	if !f.more {
		// if input was only comments, unary or (, then exit
		return 0
	}
	// it's some other token
	f.pos++

	for f.step() {
	}
	if f.halted {
		return f.left
	}
	return f.finish()
}

// isSkippedLeadingToken reports whether fold skips t when it starts the
// input.
func isSkippedLeadingToken(t *sqliToken) bool {
	switch t.category {
	case sqliTokenTypeComment, sqliTokenTypeLeftParenthesis, sqliTokenTypeSQLType:
		return true
	}
	return t.isUnaryOp()
}

// step runs one iteration of the C main loop and reports whether to run
// another. Returning true is the C `continue`, false the `break`.
func (f *sqliFolder) step() bool {
	f.foldFiveTokens()

	if !f.more || f.left >= maxTokens {
		f.left = f.pos
		return false
	}

	// get up to two tokens
	f.readTokens(2)
	// did we get 2 tokens? if not then we are done
	if f.pos-f.left < 2 {
		f.left = f.pos
		return true
	}

	switch f.foldTwoTokens() {
	case foldRestart:
		return true
	case foldReturn:
		f.halted = true
		return false
	}

	// all cases of handing 2 tokens is done
	// and nothing matched. Get one more token
	f.readTokens(3)
	// do we have three tokens? If not then we are done
	if f.pos-f.left < 3 {
		f.left = f.pos
		return true
	}

	if f.foldThreeTokens() != foldRestart {
		// no folding -- assume left-most token is
		// good, now use the existing 2 tokens --
		// do not get another
		f.left++
	}
	return true
}

// finish runs the code after the C main loop.
func (f *sqliFolder) finish() int {
	// if we have 4 or fewer tokens, and we had a comment token
	// at the end, add it back
	if f.left < maxTokens && f.lastComment.category == sqliTokenTypeComment {
		f.s.tokenVec[f.left] = f.lastComment
		f.left++
	}

	// sometimes we grab a 6th token to help
	// determine the type of token 5
	if f.left > maxTokens {
		f.left = maxTokens
	}

	return f.left
}

// readTokens tokenizes until there are n unfolded tokens (pos-left), the
// token array is full or the input ends. This is the C "get up to two tokens"
// loop and its "get one more token" twin. It is kept small enough to inline,
// as it often has nothing to read.
func (f *sqliFolder) readTokens(n int) {
	for f.more && f.pos <= maxTokens && f.pos-f.left < n {
		f.readToken()
	}
}

// readToken tokenizes one token into tokenVec[pos]. Comments are not kept in
// the token array: the latest is kept in lastComment instead, and any other
// token clears it.
func (f *sqliFolder) readToken() {
	f.s.current = &f.s.tokenVec[f.pos]
	f.more = f.s.tokenize()
	if f.more {
		if f.s.current.category == sqliTokenTypeComment {
			f.lastComment = *f.s.current
		} else {
			f.lastComment.category = byteNull
			f.pos++
		}
	}
}

// foldFiveTokens: do we have all the max number of tokens? if so do some
// special cases for 5 tokens.
func (f *sqliFolder) foldFiveTokens() {
	if f.pos < maxTokens || !f.s.isFiveTokenFoldPattern() {
		return
	}
	// If we've already read an extra token beyond maxTokens,
	// preserve it by moving it into position 1; otherwise,
	// just reset to start from tokenVec[0] again.
	if f.pos > maxTokens {
		f.s.tokenVec[1] = f.s.tokenVec[maxTokens]
		f.left = 1
		f.pos = 2
	} else {
		f.pos = 1
		f.left = 0
	}
}

// isFiveTokenFoldPattern reports whether the first five token categories
// match one of the C 5-token special cases:
//
//	1o(1)  1,(1)   number (operator|comma) ( number )
//	no(n)  no(1)   bareword operator ( (bareword|number) )
//	1),(1          number ) , ( number
//	n)o(n          bareword ) operator ( bareword
func (s *sqliState) isFiveTokenFoldPattern() bool {
	var c [maxTokens]byte
	for i := range c {
		c[i] = s.tokenVec[i].category
	}
	switch string(c[:]) {
	case "1o(1)", "1,(1)", "no(n)", "no(1)", "1),(1", "n)o(n":
		return true
	}
	return false
}

// foldTwoTokens runs the C two-token rules on tokenVec[left] and
// tokenVec[left+1] until one matches.
//
// In C the 16 rules form one if/else-if chain. Rules 1 to 15 each require a
// particular category of the left token, so instead of trying all of them in
// turn this dispatches on that category to the rules that can match it,
// still in C order; skipping a rule that cannot match is what the chain does
// too. Rule 16 is the only one that ignores the left token and is last in C,
// so it runs after the others. Every rule helper still checks its full C
// condition, left category included.
func (f *sqliFolder) foldTwoTokens() foldAction {
	a, b := &f.s.tokenVec[f.left], &f.s.tokenVec[f.left+1]
	act := foldNoMatch
	switch a.category {
	case sqliTokenTypeString:
		act = f.foldStringString(a, b) // 1
	case sqliTokenTypeSemiColon:
		act = f.foldTwoTokensAfterSemicolon(a, b) // 2, 6
	case sqliTokenTypeOperator, sqliTokenTypeLogicOperator:
		act = f.foldTwoTokensAfterOperator(a, b) // 3, 5, 9
	case sqliTokenTypeLeftParenthesis:
		act = f.foldTwoTokensAfterLeftParen(a, b) // 4, 13
	case sqliTokenTypeKeyword, sqliTokenTypeBareWord, sqliTokenTypeUnion, sqliTokenTypeFunction,
		sqliTokenTypeExpression, sqliTokenTypeTSQL, sqliTokenTypeSQLType, sqliTokenTypeVariable:
		act = f.foldTwoTokensAfterWord(a, b) // 5, 7, 8, 10
	case sqliTokenTypeCollate, sqliTokenTypeBackslash, sqliTokenTypeRightParenthesis, sqliTokenTypeLeftBrace:
		act = f.foldTwoTokensAfterPunctuation(a, b) // 11, 12, 14, 15
	}
	if act != foldNoMatch {
		return act
	}
	return f.foldRightBrace(b) // 16
}

// foldTwoTokensAfterSemicolon runs two-token rules 2 and 6.
func (f *sqliFolder) foldTwoTokensAfterSemicolon(a, b *sqliToken) foldAction {
	if act := f.foldSemicolonSemicolon(a, b); act != foldNoMatch {
		return act
	}
	return f.foldSemicolonIf(a, b)
}

// foldTwoTokensAfterOperator runs two-token rule 3, then rules 5 and 9 for an
// operator (neither can match a logic operator).
func (f *sqliFolder) foldTwoTokensAfterOperator(a, b *sqliToken) foldAction {
	if act := f.foldOperatorUnary(a, b); act != foldNoMatch || a.category != sqliTokenTypeOperator {
		return act
	}
	if act := f.foldMergeWords(a, b); act != foldNoMatch {
		return act
	}
	return f.foldLikeOperator(a, b)
}

// foldTwoTokensAfterLeftParen runs two-token rules 4 and 13.
func (f *sqliFolder) foldTwoTokensAfterLeftParen(a, b *sqliToken) foldAction {
	if act := f.foldLeftParenUnary(a, b); act != foldNoMatch {
		return act
	}
	return f.foldLeftParens(a, b)
}

// foldTwoTokensAfterWord runs two-token rule 5, then whichever of rules 7, 8
// and 10 the left token's category allows. Rule 5 never matches a variable
// (merge does not accept one as the first word); it is tried anyway, as in C.
func (f *sqliFolder) foldTwoTokensAfterWord(a, b *sqliToken) foldAction {
	if act := f.foldMergeWords(a, b); act != foldNoMatch {
		return act
	}
	switch a.category {
	case sqliTokenTypeBareWord, sqliTokenTypeVariable:
		return f.foldFunctionLikeWord(a, b) // 7
	case sqliTokenTypeKeyword:
		return f.foldInKeyword(a, b) // 8
	case sqliTokenTypeSQLType:
		return f.foldSQLType(a, b) // 10
	}
	return foldNoMatch
}

// foldTwoTokensAfterPunctuation runs two-token rules 11, 12, 14 and 15.
func (f *sqliFolder) foldTwoTokensAfterPunctuation(a, b *sqliToken) foldAction {
	if act := f.foldCollate(a, b); act != foldNoMatch {
		return act
	}
	if act := f.foldBackslash(a, b); act != foldNoMatch {
		return act
	}
	if act := f.foldRightParens(a, b); act != foldNoMatch {
		return act
	}
	return f.foldLeftBrace(a, b)
}

// FOLD: "ss" -> "s"
// "foo" "bar" is valid SQL
// just ignore second string
func (f *sqliFolder) foldStringString(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeString || b.category != sqliTokenTypeString {
		return foldNoMatch
	}
	f.pos--
	f.s.statsFolds++
	return foldRestart
}

// Fold ";;" -> ";".
// not sure how various engines handle
// 'select 1;;drop table foo' or
// 'select 1;/x foo x/;drop table foo'
// to prevent surprises, just fold away repeated semicolons
func (f *sqliFolder) foldSemicolonSemicolon(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeSemiColon || b.category != sqliTokenTypeSemiColon {
		return foldNoMatch
	}
	f.pos--
	f.s.statsFolds++
	return foldRestart
}

// Fold an operator or logic operator followed by a unary operator or an SQL
// type: drop the second token and restart from the first token.
func (f *sqliFolder) foldOperatorUnary(a, b *sqliToken) foldAction {
	if (a.category != sqliTokenTypeOperator && a.category != sqliTokenTypeLogicOperator) ||
		(!b.isUnaryOp() && b.category != sqliTokenTypeSQLType) {
		return foldNoMatch
	}
	f.pos--
	f.s.statsFolds++
	f.left = 0
	return foldRestart
}

// Fold "(" followed by a unary operator: drop the unary operator.
func (f *sqliFolder) foldLeftParenUnary(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeLeftParenthesis || !b.isUnaryOp() {
		return foldNoMatch
	}
	f.pos--
	f.s.statsFolds++
	if f.left > 0 {
		f.left--
	}
	return foldRestart
}

// Fold two words that form a known phrase (syntax_merge_words in C).
func (f *sqliFolder) foldMergeWords(a, b *sqliToken) foldAction {
	if !f.s.merge(a, b) {
		return foldNoMatch
	}
	f.pos--
	f.s.statsFolds++
	if f.left > 0 {
		f.left--
	}
	return foldRestart
}

// IF is normally a function, except in Transact-SQL where it can be used as a
// standalone control flow operator, e.g. IF 1=1...
// if found after a semicolon, convert from 'f' type to 'T' type
func (f *sqliFolder) foldSemicolonIf(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeSemiColon || b.category != sqliTokenTypeFunction ||
		(b.val[0] != 'I' && b.val[0] != 'i') ||
		(b.val[1] != 'F' && b.val[1] != 'f') {
		return foldNoMatch
	}
	b.category = sqliTokenTypeTSQL
	// left += 2
	// reparse everything, but we probably can advance left, and pos
	return foldRestart
}

// A bareword or variable that is a known function name, followed by "(",
// is a function.
func (f *sqliFolder) foldFunctionLikeWord(a, b *sqliToken) foldAction {
	if (a.category != sqliTokenTypeBareWord && a.category != sqliTokenTypeVariable) ||
		b.category != sqliTokenTypeLeftParenthesis ||
		!isFunctionLikeWord(a.val[:a.len]) {
		return foldNoMatch
	}
	// pos is the same
	// other conversions need to go here... for instance
	// password CAN be a function, coalesce CAN be a funtion
	a.category = sqliTokenTypeFunction
	return foldRestart
}

// functionLikeWords are the barewords and variables that foldFunctionLikeWord
// turns into functions when followed by "(".
var functionLikeWords = [...]string{
	// TSQL functions but common enough to be column names
	"USER_ID",
	"USER_NAME",

	// Function in MySQL
	"DATABASE",
	"PASSWORD",
	"USER",

	// MySQL words that act as a variable and are a function

	// TSQL current_users is fake_variable
	// http://msdn.microsoft.com/en-us/library/ms176050.aspx
	"CURRENT_USER",
	"CURRENT_DATE",
	"CURRENT_TIME",
	"CURRENT_TIMESTAMP",
	"LOCALTIME",
	"LOCALTIMESTAMP",
}

func isFunctionLikeWord(word string) bool {
	for _, w := range functionLikeWords {
		if toUpperCmp(w, word) {
			return true
		}
	}
	return false
}

// "IN" and "NOT IN" are an operator before "(" and nothing otherwise.
func (f *sqliFolder) foldInKeyword(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeKeyword ||
		(!toUpperCmp("IN", a.val[:a.len]) && !toUpperCmp("NOT IN", a.val[:a.len])) {
		return foldNoMatch
	}
	if b.category == sqliTokenTypeLeftParenthesis {
		// got ... IN ( ... (or 'NOT IN')
		// it's an operator
		a.category = sqliTokenTypeOperator
	} else {
		// it's nothing
		a.category = sqliTokenTypeBareWord
	}

	// "IN" can be used as "IN BOOLEAN MODE" for mysql
	// in which case merging of words can be done later
	// otherwise it acts as an equality operator __ IN (values..)
	//
	// here we got "IN" "(" so it's an operator.
	// also, back track to handle "NOT IN"
	// might need to do the same with like
	// two use cases   "foo" LIKE "BAR" (normal operator)
	// "foo" = LIKE(1,2)
	return foldRestart
}

// "LIKE" and "NOT LIKE" before "(" are a function unless an operand precedes
// them. No `continue` in C.
func (f *sqliFolder) foldLikeOperator(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeOperator ||
		(!toUpperCmp("LIKE", a.val[:a.len]) && !toUpperCmp("NOT LIKE", a.val[:a.len])) {
		return foldNoMatch
	}
	if b.category == sqliTokenTypeLeftParenthesis && !isOperandBefore(f.s, f.left) {
		// SELECT LIKE(...
		// it's a function.
		// After an operand ("1 LIKE (SELECT 1)") it can only be the
		// binary operator, so leave it alone.
		a.category = sqliTokenTypeFunction
	}
	return foldNext
}

// An SQL type before an operand, another SQL type, "(" or a function is
// dropped.
func (f *sqliFolder) foldSQLType(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeSQLType || !isSQLTypeOperand(b.category) {
		return foldNoMatch
	}
	*a = *b
	f.pos--
	f.s.statsFolds++
	f.left = 0
	return foldRestart
}

func isSQLTypeOperand(c byte) bool {
	switch c {
	case sqliTokenTypeSQLType, sqliTokenTypeLeftParenthesis, sqliTokenTypeFunction:
		return true
	}
	return isValueCategory(c)
}

// isValueCategory reports whether c is a bareword, number, string or
// variable.
func isValueCategory(c byte) bool {
	switch c {
	case sqliTokenTypeBareWord, sqliTokenTypeNumber, sqliTokenTypeString, sqliTokenTypeVariable:
		return true
	}
	return false
}

// COLLATE followed by a bareword: there are too many collation types.. so if
// the bareword has a "_" then it's TYPE_SQLTYPE. No `continue` in C.
func (f *sqliFolder) foldCollate(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeCollate || b.category != sqliTokenTypeBareWord {
		return foldNoMatch
	}
	if strings.IndexByte(b.val[:b.len], '_') != -1 {
		b.category = sqliTokenTypeSQLType
		f.left = 0
	}
	return foldNext
}

// A backslash before an arithmetic operator is a number, otherwise it is
// dropped.
func (f *sqliFolder) foldBackslash(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeBackslash {
		return foldNoMatch
	}
	if b.isArithmeticOp() {
		// very weird case in TSQL where '\%1' is parsed as '0 % 1', etc.
		a.category = sqliTokenTypeNumber
	} else {
		// just ignore it. Again TSQL seems to parse \1 as "1"
		*a = *b
		f.pos--
		f.s.statsFolds++
	}

	f.left = 0
	return foldRestart
}

// Fold "((" -> "(".
func (f *sqliFolder) foldLeftParens(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeLeftParenthesis || b.category != sqliTokenTypeLeftParenthesis {
		return foldNoMatch
	}
	f.pos--
	f.s.statsFolds++
	f.left = 0
	return foldRestart
}

// Fold "))" -> ")".
func (f *sqliFolder) foldRightParens(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeRightParenthesis || b.category != sqliTokenTypeRightParenthesis {
		return foldNoMatch
	}
	f.pos--
	f.s.statsFolds++
	f.left = 0
	return foldRestart
}

// "{" followed by a bareword.
func (f *sqliFolder) foldLeftBrace(a, b *sqliToken) foldAction {
	if a.category != sqliTokenTypeLeftBrace || b.category != sqliTokenTypeBareWord {
		return foldNoMatch
	}
	// MySQL degenerate case
	//
	// select { ``.``.id }; -- valid!!
	// select { ``.``.``.id }; --invalid
	// select ``.``.id; --invalid     (it is in fact valid)
	// select { ``.id }; --invalid
	//
	// so it appears {``.``.id} is a magic case
	// I suspect this is "current database, current table, field id"
	//
	// The folding code can't look at more than 3 tokens, and
	// I don't want to make two passes.
	//
	// Since "{ ``" so rare, we are just going to blacklist it.
	//
	// Highly likely this will need revisiting!
	//
	// CREDIT @rsalgado 2013-11-25
	if b.len == 0 {
		b.category = sqliTokenTypeEvil
		f.left += 2
		return foldReturn
	}

	// weird ODBC / MySQL {foo expr} --> expr
	// but for this rule we just strip away the "{ foo" part
	f.left = 0
	f.pos -= 2
	f.s.statsFolds += 2
	return foldRestart
}

// Anything followed by "}": drop the "}".
func (f *sqliFolder) foldRightBrace(b *sqliToken) foldAction {
	if b.category != sqliTokenTypeRightBrace {
		return foldNoMatch
	}
	f.pos--
	f.s.statsFolds++
	f.left = 0
	return foldRestart
}

// foldThreeTokens runs the C three-token rules on tokenVec[left],
// tokenVec[left+1] and tokenVec[left+2] until one matches.
//
// As in foldTwoTokens, every one of the 14 rules requires a particular
// category of the left token, so this dispatches on that category to the
// rules that can match it, still in C order. Every rule helper still checks
// its full C condition.
func (f *sqliFolder) foldThreeTokens() foldAction {
	a, b, c := &f.s.tokenVec[f.left], &f.s.tokenVec[f.left+1], &f.s.tokenVec[f.left+2]
	switch a.category {
	case sqliTokenTypeNumber, sqliTokenTypeBareWord, sqliTokenTypeVariable, sqliTokenTypeString:
		return f.foldThreeTokensAfterValue(a, b, c) // 1, 4, 5, 6, 7, 12
	case sqliTokenTypeOperator, sqliTokenTypeLogicOperator:
		return f.foldThreeTokensAfterOperator(a, b, c) // 2, 3
	case sqliTokenTypeExpression, sqliTokenTypeGroup, sqliTokenTypeKeyword:
		return f.foldThreeTokensAfterExpression(a, b, c) // 8, 9, 13
	case sqliTokenTypeComma:
		return f.foldThreeTokensAfterComma(a, b, c) // 8, 10, 11
	case sqliTokenTypeFunction:
		return f.foldUserFunction(a, b, c) // 14
	}
	return foldNoMatch
}

// foldThreeTokensAfterValue runs three-token rules 1, 4, 5, 6, 7 and 12.
func (f *sqliFolder) foldThreeTokensAfterValue(a, b, c *sqliToken) foldAction {
	if act := f.foldNumberOperatorNumber(a, b, c); act != foldNoMatch {
		return act
	}
	if act := f.foldVariableOperatorValue(a, b, c); act != foldNoMatch {
		return act
	}
	if act := f.foldWordOperatorWord(a, b, c); act != foldNoMatch {
		return act
	}
	if act := f.foldDoubleColonCast(a, b, c); act != foldNoMatch {
		return act
	}
	if act := f.foldValueCommaValue(a, b, c); act != foldNoMatch {
		return act
	}
	return f.foldBareWordDotBareWord(a, b, c)
}

// foldThreeTokensAfterOperator runs three-token rules 2 and 3.
func (f *sqliFolder) foldThreeTokensAfterOperator(a, b, c *sqliToken) foldAction {
	if act := f.foldOperatorXOperator(a, b, c); act != foldNoMatch {
		return act
	}
	return f.foldLogicXLogic(a, c)
}

// foldThreeTokensAfterExpression runs three-token rules 8, 9 and 13.
func (f *sqliFolder) foldThreeTokensAfterExpression(a, b, c *sqliToken) foldAction {
	if act := f.foldUnaryBeforeLeftParen(a, b, c); act != foldNoMatch {
		return act
	}
	if act := f.foldUnaryBeforeOperand(a, b, c); act != foldNoMatch {
		return act
	}
	return f.foldExpressionDotBareWord(a, b, c)
}

// foldThreeTokensAfterComma runs three-token rules 8, 10 and 11.
func (f *sqliFolder) foldThreeTokensAfterComma(a, b, c *sqliToken) foldAction {
	if act := f.foldUnaryBeforeLeftParen(a, b, c); act != foldNoMatch {
		return act
	}
	if act := f.foldCommaUnaryOperand(a, b, c); act != foldNoMatch {
		return act
	}
	return f.foldCommaUnaryFunction(a, b, c)
}

// isWordOrNumber reports whether c is a bareword or a number.
func isWordOrNumber(c byte) bool {
	return c == sqliTokenTypeBareWord || c == sqliTokenTypeNumber
}

// Fold "1o1" -> "1".
func (f *sqliFolder) foldNumberOperatorNumber(a, b, c *sqliToken) foldAction {
	if a.category != sqliTokenTypeNumber || b.category != sqliTokenTypeOperator ||
		c.category != sqliTokenTypeNumber {
		return foldNoMatch
	}
	f.pos -= 2
	f.left = 0
	return foldRestart
}

// Fold "o?o" -> "o", unless the middle token is "(".
func (f *sqliFolder) foldOperatorXOperator(a, b, c *sqliToken) foldAction {
	if a.category != sqliTokenTypeOperator || b.category == sqliTokenTypeLeftParenthesis ||
		c.category != sqliTokenTypeOperator {
		return foldNoMatch
	}
	f.pos -= 2
	f.left = 0
	return foldRestart
}

// Fold "&?&" -> "&".
func (f *sqliFolder) foldLogicXLogic(a, c *sqliToken) foldAction {
	if a.category != sqliTokenTypeLogicOperator || c.category != sqliTokenTypeLogicOperator {
		return foldNoMatch
	}
	f.pos -= 2
	f.left = 0
	return foldRestart
}

// Fold "vov", "vo1" and "von" -> "v".
func (f *sqliFolder) foldVariableOperatorValue(a, b, c *sqliToken) foldAction {
	if a.category != sqliTokenTypeVariable || b.category != sqliTokenTypeOperator ||
		(c.category != sqliTokenTypeVariable && !isWordOrNumber(c.category)) {
		return foldNoMatch
	}
	f.pos -= 2
	f.left = 0
	return foldRestart
}

// Fold "non", "no1", "1on" and "1o1" -> the first token.
func (f *sqliFolder) foldWordOperatorWord(a, b, c *sqliToken) foldAction {
	if !isWordOrNumber(a.category) || b.category != sqliTokenTypeOperator ||
		!isWordOrNumber(c.category) {
		return foldNoMatch
	}
	f.pos -= 2
	f.left = 0
	return foldRestart
}

// Fold a PostgreSQL cast "x::type" -> "x".
func (f *sqliFolder) foldDoubleColonCast(a, b, c *sqliToken) foldAction {
	if !isValueCategory(a.category) || b.category != sqliTokenTypeOperator ||
		b.val[:b.len] != "::" || c.category != sqliTokenTypeSQLType {
		return foldNoMatch
	}
	f.pos -= 2
	f.left = 0
	f.s.statsFolds += 2
	return foldRestart
}

// Fold "x,y" -> "x" for barewords, numbers, strings and variables.
func (f *sqliFolder) foldValueCommaValue(a, b, c *sqliToken) foldAction {
	if !isValueCategory(a.category) || b.category != sqliTokenTypeComma ||
		!isValueCategory(c.category) {
		return foldNoMatch
	}
	f.pos -= 2
	f.left = 0
	return foldRestart
}

// got something like SELECT + (, LIMIT + (
// remove unary operator
func (f *sqliFolder) foldUnaryBeforeLeftParen(a, b, c *sqliToken) foldAction {
	switch a.category {
	case sqliTokenTypeExpression, sqliTokenTypeGroup, sqliTokenTypeComma:
	default:
		return foldNoMatch
	}
	if !b.isUnaryOp() || c.category != sqliTokenTypeLeftParenthesis {
		return foldNoMatch
	}
	*b = *c
	f.pos--
	f.left = 0
	return foldRestart
}

// remove unary operators
// select -1
func (f *sqliFolder) foldUnaryBeforeOperand(a, b, c *sqliToken) foldAction {
	switch a.category {
	case sqliTokenTypeKeyword, sqliTokenTypeExpression, sqliTokenTypeGroup:
	default:
		return foldNoMatch
	}
	if !b.isUnaryOp() || (!isValueCategory(c.category) && c.category != sqliTokenTypeFunction) {
		return foldNoMatch
	}
	*b = *c
	f.pos--
	f.left = 0
	return foldRestart
}

// interesting case turn ", -1" --> ",1" PLUS we need to back up
// one token if possible to see if more folding can be done
// "1, -1" --> "1"
func (f *sqliFolder) foldCommaUnaryOperand(a, b, c *sqliToken) foldAction {
	if a.category != sqliTokenTypeComma || !b.isUnaryOp() || !isValueCategory(c.category) {
		return foldNoMatch
	}
	*b = *c
	f.left = 0
	f.pos -= 3
	return foldRestart
}

// Separate case from above since you end up with
// 1,-sin(1) --> 1 (1)
// Here, just do
// 1,-sin(1) --> 1,sin(1)
// just remove unary operator
func (f *sqliFolder) foldCommaUnaryFunction(a, b, c *sqliToken) foldAction {
	if a.category != sqliTokenTypeComma || !b.isUnaryOp() || c.category != sqliTokenTypeFunction {
		return foldNoMatch
	}
	*b = *c
	f.pos--
	f.left = 0
	return foldRestart
}

// ignore the '.n'
// typically is this database name .table
func (f *sqliFolder) foldBareWordDotBareWord(a, b, c *sqliToken) foldAction {
	if a.category != sqliTokenTypeBareWord || b.category != sqliTokenTypeDot ||
		c.category != sqliTokenTypeBareWord {
		return foldNoMatch
	}
	f.pos -= 2
	f.left = 0
	return foldRestart
}

// select . `foo` --> select `foo`
func (f *sqliFolder) foldExpressionDotBareWord(a, b, c *sqliToken) foldAction {
	if a.category != sqliTokenTypeExpression || b.category != sqliTokenTypeDot ||
		c.category != sqliTokenTypeBareWord {
		return foldNoMatch
	}
	*b = *c
	f.pos--
	f.left = 0
	return foldRestart
}

// what's going on here
// Some SQL functions like USER() have 0 args
// if we get User(foo), then User is not a function
// This should be expanded since it eliminated a lot of false
// positives.
// No `continue` in C.
func (f *sqliFolder) foldUserFunction(a, b, c *sqliToken) foldAction {
	if a.category != sqliTokenTypeFunction || b.category != sqliTokenTypeLeftParenthesis ||
		c.category == sqliTokenTypeRightParenthesis {
		return foldNoMatch
	}
	if toUpperCmp("USER", a.val[:a.len]) {
		a.category = sqliTokenTypeBareWord
	}
	return foldNext
}
