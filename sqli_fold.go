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
	if !f.skipLeadingTokens() {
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

// skipLeadingTokens skips all initial comments, left parentheses, SQL types
// and unary operators, and reports whether there is another token.
func (f *sqliFolder) skipLeadingTokens() bool {
	f.s.current = &f.s.tokenVec[0]
	for f.more {
		f.more = f.s.tokenize()
		if !isSkippedLeadingToken(f.s.current) {
			break
		}
	}
	return f.more
}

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
// token array is full or the input ends. Comments are not stored in the token
// array: the latest is kept in lastComment instead. This is the C "get up to
// two tokens" loop and its "get one more token" twin.
func (f *sqliFolder) readTokens(n int) {
	for f.more && f.pos <= maxTokens && f.pos-f.left < n {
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
// tokenVec[left+1], in order, until one matches.
//
//nolint:gocyclo // complexity of the C two-token rule chain, split next
func (f *sqliFolder) foldTwoTokens() foldAction {
	switch {
	case f.s.tokenVec[f.left].category == sqliTokenTypeString && f.s.tokenVec[f.left+1].category == sqliTokenTypeString:
		f.pos--
		f.s.statsFolds++
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeSemiColon && f.s.tokenVec[f.left+1].category == sqliTokenTypeSemiColon:
		// not sure how various engines handle
		// 'select 1;;drop table foo' or
		// 'select 1;/x foo x/;drop table foo'
		// to prevent surprises, just fold away repeated semicolons
		f.pos--
		f.s.statsFolds++
		return foldRestart
	case (f.s.tokenVec[f.left].category == sqliTokenTypeOperator || f.s.tokenVec[f.left].category == sqliTokenTypeLogicOperator) &&
		(f.s.tokenVec[f.left+1].isUnaryOp() || f.s.tokenVec[f.left+1].category == sqliTokenTypeSQLType):
		f.pos--
		f.s.statsFolds++
		f.left = 0
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeLeftParenthesis &&
		f.s.tokenVec[f.left+1].isUnaryOp():
		f.pos--
		f.s.statsFolds++
		if f.left > 0 {
			f.left--
		}
		return foldRestart
	case f.s.merge(&f.s.tokenVec[f.left], &f.s.tokenVec[f.left+1]):
		f.pos--
		f.s.statsFolds++
		if f.left > 0 {
			f.left--
		}
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeSemiColon &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeFunction &&
		(f.s.tokenVec[f.left+1].val[0] == 'I' || f.s.tokenVec[f.left+1].val[0] == 'i') &&
		(f.s.tokenVec[f.left+1].val[1] == 'F' || f.s.tokenVec[f.left+1].val[1] == 'f'):
		// IF is normally a function, except in Transact-SQL where it can be used as a standalone
		// control flow operator, e.g. IF 1=1...
		// if found after a semicolon, covert from 'f' type to 'F' type
		f.s.tokenVec[f.left+1].category = sqliTokenTypeTSQL
		// f.left += 2
		// reparse everything, but we probably can advance f.left, and f.pos
		return foldRestart
	case (f.s.tokenVec[f.left].category == sqliTokenTypeBareWord || f.s.tokenVec[f.left].category == sqliTokenTypeVariable) &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeLeftParenthesis &&
		( // TSQL functions but common enough to be column names
		toUpperCmp("USER_ID", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||
			toUpperCmp("USER_NAME", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||

			// Function in MySQL
			toUpperCmp("DATABASE", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||
			toUpperCmp("PASSWORD", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||
			toUpperCmp("USER", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||

			// MySQL words that act as a variable and are a function

			// TSQL current_users is fake_variable
			// http://msdn.microsoft.com/en-us/library/ms176050.aspx
			toUpperCmp("CURRENT_USER", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||
			toUpperCmp("CURRENT_DATE", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||
			toUpperCmp("CURRENT_TIME", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||
			toUpperCmp("CURRENT_TIMESTAMP", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||
			toUpperCmp("LOCALTIME", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||
			toUpperCmp("LOCALTIMESTAMP", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len])):
		// f.pos is the same
		// other conversions need to go here... for instance
		// password CAN be a function, coalesce CAN be a funtion
		f.s.tokenVec[f.left].category = sqliTokenTypeFunction
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeKeyword &&
		(toUpperCmp("IN", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||
			toUpperCmp("NOT IN", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len])):
		if f.s.tokenVec[f.left+1].category == sqliTokenTypeLeftParenthesis {
			// got ... IN ( ... (or 'NOT IN')
			// it's an operator
			f.s.tokenVec[f.left].category = sqliTokenTypeOperator
		} else {
			// it's nothing
			f.s.tokenVec[f.left].category = sqliTokenTypeBareWord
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
	case f.s.tokenVec[f.left].category == sqliTokenTypeOperator &&
		(toUpperCmp("LIKE", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) ||
			toUpperCmp("NOT LIKE", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len])):
		if f.s.tokenVec[f.left+1].category == sqliTokenTypeLeftParenthesis && !isOperandBefore(f.s, f.left) {
			// SELECT LIKE(...
			// it's a function.
			// After an operand ("1 LIKE (SELECT 1)") it can only be the
			// binary operator, so leave it alone.
			f.s.tokenVec[f.left].category = sqliTokenTypeFunction
		}
	case f.s.tokenVec[f.left].category == sqliTokenTypeSQLType &&
		(f.s.tokenVec[f.left+1].category == sqliTokenTypeBareWord ||
			f.s.tokenVec[f.left+1].category == sqliTokenTypeNumber ||
			f.s.tokenVec[f.left+1].category == sqliTokenTypeSQLType ||
			f.s.tokenVec[f.left+1].category == sqliTokenTypeLeftParenthesis ||
			f.s.tokenVec[f.left+1].category == sqliTokenTypeFunction ||
			f.s.tokenVec[f.left+1].category == sqliTokenTypeVariable ||
			f.s.tokenVec[f.left+1].category == sqliTokenTypeString):
		f.s.tokenVec[f.left] = f.s.tokenVec[f.left+1]
		f.pos--
		f.s.statsFolds++
		f.left = 0
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeCollate && f.s.tokenVec[f.left+1].category == sqliTokenTypeBareWord:
		// there are too many collation types.. so if the bareword has a "_"
		// then it's TYPE_SQLTYPE
		if strings.IndexByte(f.s.tokenVec[f.left+1].val[:f.s.tokenVec[f.left+1].len], '_') != -1 {
			f.s.tokenVec[f.left+1].category = sqliTokenTypeSQLType
			f.left = 0
		}
	case f.s.tokenVec[f.left].category == sqliTokenTypeBackslash:
		if f.s.tokenVec[f.left+1].isArithmeticOp() {
			// very weird case in TSQL where '\%1' is parsed as '0 % 1', etc.
			f.s.tokenVec[f.left].category = sqliTokenTypeNumber
		} else {
			// just ignore it. Again TSQL seems to parse \1 as "1"
			f.s.tokenVec[f.left] = f.s.tokenVec[f.left+1]
			f.pos--
			f.s.statsFolds++
		}

		f.left = 0
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeLeftParenthesis &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeLeftParenthesis:
		f.pos--
		f.left = 0
		f.s.statsFolds++
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeRightParenthesis &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeRightParenthesis:
		f.pos--
		f.left = 0
		f.s.statsFolds++
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeLeftBrace &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeBareWord:
		// MySQL degenerate case
		//
		// select { ``.``.id }; -- valid!!
		// select { ``.``.``.id }; --invalid
		// select ``.``.id; --invalid     todo: this is valid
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
		if f.s.tokenVec[f.left+1].len == 0 {
			f.s.tokenVec[f.left+1].category = sqliTokenTypeEvil
			f.left += 2
			return foldReturn
		}

		// weird ODBC / MySQL {foo expr} --> expr
		// but for this rule we just strip away the "{ foo" part
		f.left = 0
		f.pos -= 2
		f.s.statsFolds += 2
		return foldRestart
	case f.s.tokenVec[f.left+1].category == sqliTokenTypeRightBrace:
		f.pos--
		f.left = 0
		f.s.statsFolds++
		return foldRestart
	}
	return foldNext
}

// foldThreeTokens runs the C three-token rules on tokenVec[left],
// tokenVec[left+1] and tokenVec[left+2], in order, until one matches.
//
//nolint:gocyclo // complexity of the C three-token rule chain, split next
func (f *sqliFolder) foldThreeTokens() foldAction {
	switch {

	case f.s.tokenVec[f.left].category == sqliTokenTypeNumber &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeOperator &&
		f.s.tokenVec[f.left+2].category == sqliTokenTypeNumber:
		f.pos -= 2
		f.left = 0
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeOperator &&
		f.s.tokenVec[f.left+1].category != sqliTokenTypeLeftParenthesis &&
		f.s.tokenVec[f.left+2].category == sqliTokenTypeOperator:
		f.pos -= 2
		f.left = 0
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeLogicOperator &&
		f.s.tokenVec[f.left+2].category == sqliTokenTypeLogicOperator:
		f.pos -= 2
		f.left = 0
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeVariable &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeOperator &&
		(f.s.tokenVec[f.left+2].category == sqliTokenTypeVariable ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeNumber ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeBareWord):
		f.pos -= 2
		f.left = 0
		return foldRestart
	case (f.s.tokenVec[f.left].category == sqliTokenTypeBareWord ||
		f.s.tokenVec[f.left].category == sqliTokenTypeNumber) &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeOperator &&
		(f.s.tokenVec[f.left+2].category == sqliTokenTypeNumber ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeBareWord):
		f.pos -= 2
		f.left = 0
		return foldRestart
	case (f.s.tokenVec[f.left].category == sqliTokenTypeBareWord ||
		f.s.tokenVec[f.left].category == sqliTokenTypeNumber ||
		f.s.tokenVec[f.left].category == sqliTokenTypeVariable ||
		f.s.tokenVec[f.left].category == sqliTokenTypeString) &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeOperator &&
		f.s.tokenVec[f.left+1].val[:f.s.tokenVec[f.left+1].len] == "::" &&
		f.s.tokenVec[f.left+2].category == sqliTokenTypeSQLType:
		f.pos -= 2
		f.left = 0
		f.s.statsFolds += 2
		return foldRestart
	case (f.s.tokenVec[f.left].category == sqliTokenTypeBareWord ||
		f.s.tokenVec[f.left].category == sqliTokenTypeNumber ||
		f.s.tokenVec[f.left].category == sqliTokenTypeString ||
		f.s.tokenVec[f.left].category == sqliTokenTypeVariable) &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeComma &&
		(f.s.tokenVec[f.left+2].category == sqliTokenTypeNumber ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeBareWord ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeString ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeVariable):
		f.pos -= 2
		f.left = 0
		return foldRestart
	case (f.s.tokenVec[f.left].category == sqliTokenTypeExpression ||
		f.s.tokenVec[f.left].category == sqliTokenTypeGroup ||
		f.s.tokenVec[f.left].category == sqliTokenTypeComma) &&
		f.s.tokenVec[f.left+1].isUnaryOp() &&
		f.s.tokenVec[f.left+2].category == sqliTokenTypeLeftParenthesis:
		// got something like SELECT + (, LIMIT + (
		// remove unary operator
		f.s.tokenVec[f.left+1] = f.s.tokenVec[f.left+2]
		f.pos--
		f.left = 0
		return foldRestart
	case (f.s.tokenVec[f.left].category == sqliTokenTypeKeyword ||
		f.s.tokenVec[f.left].category == sqliTokenTypeExpression ||
		f.s.tokenVec[f.left].category == sqliTokenTypeGroup) &&
		f.s.tokenVec[f.left+1].isUnaryOp() &&
		(f.s.tokenVec[f.left+2].category == sqliTokenTypeNumber ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeBareWord ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeVariable ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeString ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeFunction):
		// remove unary operators
		// select -1
		f.s.tokenVec[f.left+1] = f.s.tokenVec[f.left+2]
		f.pos--
		f.left = 0
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeComma &&
		f.s.tokenVec[f.left+1].isUnaryOp() &&
		(f.s.tokenVec[f.left+2].category == sqliTokenTypeNumber ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeBareWord ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeVariable ||
			f.s.tokenVec[f.left+2].category == sqliTokenTypeString):
		// interesting case turn ", -1" --> ",1" PLUS we need to back up
		// one token if possible to see if more folding can be done
		// "1, -1" --> "1"
		f.s.tokenVec[f.left+1] = f.s.tokenVec[f.left+2]
		f.left = 0
		f.pos -= 3
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeComma &&
		f.s.tokenVec[f.left+1].isUnaryOp() &&
		f.s.tokenVec[f.left+2].category == sqliTokenTypeFunction:
		// Separate case from above since you end up with
		// 1,-sin(1) --> 1 (1)
		// Here, just do
		// 1,-sin(1) --> 1,sin(1)
		// just remove unary operator
		f.s.tokenVec[f.left+1] = f.s.tokenVec[f.left+2]
		f.pos--
		f.left = 0
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeBareWord &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeDot &&
		f.s.tokenVec[f.left+2].category == sqliTokenTypeBareWord:
		// ignore the '.n'
		// typically is this database name .table
		f.pos -= 2
		f.left = 0
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeExpression &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeDot &&
		f.s.tokenVec[f.left+2].category == sqliTokenTypeBareWord:
		// select . `foo` --> select `foo`
		f.s.tokenVec[f.left+1] = f.s.tokenVec[f.left+2]
		f.pos--
		f.left = 0
		return foldRestart
	case f.s.tokenVec[f.left].category == sqliTokenTypeFunction &&
		f.s.tokenVec[f.left+1].category == sqliTokenTypeLeftParenthesis &&
		f.s.tokenVec[f.left+2].category != sqliTokenTypeRightParenthesis:
		// what's going on here
		// Some SQL functions like USER() have 0 args
		// if we get User(foo), then User is not a function
		// This should be expanded since it eliminated a lot of false
		// positives.
		if toUpperCmp("USER", f.s.tokenVec[f.left].val[:f.s.tokenVec[f.left].len]) {
			f.s.tokenVec[f.left].category = sqliTokenTypeBareWord
		}
	}
	return foldNext
}
