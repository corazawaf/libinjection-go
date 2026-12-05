package libinjection

import (
	"strings"
	"testing"
)

// The tests in this file close assertion gaps found by mutation testing (see
// "Mutation testing" in README.md): each pins behavior that a mutant changed
// without failing any existing test. Expected values are the current
// behavior, which these tests exist to hold still across refactors.

// tokenizeDump tokenizes input under flags without folding and returns one
// printToken line per token.
func tokenizeDump(input string, flags int) string {
	s := new(sqliState)
	sqliInit(s, input, flags)
	var out []string
	for s.tokenize() {
		out = append(out, printToken(s.current))
	}
	return strings.Join(out, "\n")
}

func TestTokenizeEdges(t *testing.T) {
	tests := []struct {
		name, input, want string
	}{
		// parseNumber: a leading '0' as the last byte must not look ahead.
		{"lone zero", "0", "1 0"},
		{"trailing zero", "SELECT 0", "E SELECT\n1 0"},
		// parseNumber: '9' is an exponent digit.
		{"exponent 9", "1e9", "1 1e9"},
		{"signed exponent 9", "1E+9", "1 1E+9"},
		// parseNumber: an exponent marker without exponent digits emits no
		// token (MySQL ignores "1.e"); the dangling sign is consumed too.
		{"bare exponent", "1e", ""},
		{"bare signed exponent", "1E-", ""},
		{"bare exponent before paren", "1.e(1)", "( (\n1 1\n) )"},
		// parseNumber: a lone '.' is a dot token; with digits it is a number.
		{"lone dot", ".", ". ."},
		{"dot exponent", ".e1", ". .\nn e1"},
		{"leading dot", ".5", "1 .5"},
		{"trailing dot", "1.", "1 1."},
		// parseNumber: 0x / 0b prefixes need at least one digit of their base.
		{"hex prefix only", "0xg", "n 0x\nn g"},
		{"hex number", "0X1f", "1 0X1f"},
		{"binary prefix only", "0b2", "n 0b\n1 2"},
		{"binary number", "0b012", "1 0b01\n1 2"},
		{"double zero", "00x", "1 00\nn x"},
		// parseNumber: Oracle d/f suffix is kept at end of input, before
		// whitespace, ';' or 'u'/'U', and otherwise left for the next token.
		{"oracle suffix at end", "1F", "1 1F"},
		{"oracle suffix D", "1.5D ", "1 1.5D"},
		{"oracle suffix before space", "1f ", "1 1f"},
		{"oracle suffix before tab", "1f\tx", "1 1f\nn x"},
		{"oracle suffix before newline", "1d\nx", "1 1d\nn x"},
		{"oracle suffix before CR", "1F\rx", "1 1F\nn x"},
		{"oracle suffix before FF", "1D\fx", "1 1D\nn x"},
		{"oracle suffix before NUL", "1f\x00x", "1 1f\nn x"},
		{"oracle suffix before vtab", "1f\v", "1 1f"},
		{"oracle suffix before nbsp", "1f\xa0", "1 1f"},
		{"oracle suffix before semicolon", "1.5d;", "1 1.5d\n; ;"},
		{"oracle suffix before u", "1fu", "1 1f\nn u"},
		{"oracle suffix before U", "1dUNION", "1 1d\nU UNION"},
		{"oracle suffix before other", "1fx", "1 1\nn fx"},
		{"oracle suffix before colon", "1f:", "1 1\nn f\no :"},
		{"oracle suffix after exponent", "1e-3d u", "1 1e-3d\nn u"},
		{"oracle suffix after exponent before other", "1e5fa", "1 1e5\nn fa"},
		{"no oracle suffix", "123FROM", "1 123\nk FROM"},
		// parseWord / assign: values are truncated to tokenSize-1 bytes, and
		// keyword lookup only happens below tokenSize.
		{"word of 31 bytes", strings.Repeat("a", 31), "n " + strings.Repeat("a", 31)},
		{"word of 32 bytes", strings.Repeat("a", 32), "n " + strings.Repeat("a", 31)},
		{"word of 33 bytes", strings.Repeat("a", 33), "n " + strings.Repeat("a", 31)},
		// parseXString / parseBString: an unterminated literal falls back to
		// a word, a terminated one is a number.
		{"unterminated hex literal", "X'ab", "n X\ns 'ab"},
		{"hex literal", "x'ab'", "1 x'ab'"},
		{"unterminated binary literal", "b'01", "n b\ns '01"},
		{"binary literal", "b'01'", "1 b'01'"},
		// parseNqString: N' needs a byte after the quote to be an N-string.
		{"N quote at end", "N'", "n N\ns '"},
		{"N-string unterminated", "n'a", "s 'a"},
		// parseQStringCore: '!' (33) is the lowest valid delimiter, DEL (127)
		// the highest.
		{"q-string bang delimiter", "q'!x!'", "s qxq"},
		{"q-string DEL delimiter", "q'\x7fx\x7f'", "s qxq"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tokenizeDump(tt.input, sqliFlagQuoteNone|sqliFlagSQLAnsi)
			if got != tt.want {
				t.Errorf("tokens of %q:\n%s\nwant:\n%s", tt.input, got, tt.want)
			}
		})
	}
}

// TestFoldEdges pins the folded fingerprint of inputs that reach fold
// branches no fixture distinguishes: unary operators after '(' and after
// operators, SQL types before operands, comma lists, '::' casts, and the
// unclosed-backtick comment rule in sqliFingerprint, which needs at least
// three tokens.
func TestFoldEdges(t *testing.T) {
	tests := []struct{ input, want string }{
		{"(-1", "1"},
		{"((-1", "1"},
		{"1,(-1)", "1"},
		{"SELECT -(1)", "E(1)"},
		{"SELECT ~(1)", "E(1)"},
		{"SELECT !(1)", "E(1)"},
		{"1 ~ 1", "1"},
		{"1 ! 1", "1"},
		{"1 OR ~1", "1&1"},
		{"1 OR !1", "1&1"},
		{"1::int", "1"},
		{"x,1", "n"},
		{"@a,1", "v"},
		{"'a',1", "s"},
		{"1,'a'", "1"},
		{"1,@a", "1"},
		{"INT 1", "1"},
		{"INT x", "n"},
		{"INT 'a'", "s"},
		{"INT @a", "v"},
		{"INT (", ""},
		{"INT INT", ""},
		{"INT f()", "n()"},
		{"1 `", "1n"},
		{"1 1 `", "11c"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got, _ := sqliFoldDump(tt.input, sqliFlagQuoteNone|sqliFlagSQLAnsi); got != tt.want {
				t.Errorf("fingerprint of %q = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

// TestNotWhitelistNumberSpaceComment pins the "1c" whitelist exception: a
// number followed by a space (byte 32) and a dash comment is SQLi.
func TestNotWhitelistNumberSpaceComment(t *testing.T) {
	tests := []struct {
		input, fingerprint string
		detected           bool
	}{
		{"1 --", "1c", true},
		{"1\t--", "1c", true},
		{"1!--", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got, fp := IsSQLi(tt.input); got != tt.detected || fp != tt.fingerprint {
				t.Errorf("IsSQLi(%q) = (%v, %q), want (%v, %q)", tt.input, got, fp, tt.detected, tt.fingerprint)
			}
		})
	}
}

// mergeableA and mergeableB are the token categories merge accepts as the
// first and second word of a phrase.
const (
	mergeableA = "knoUfETt"
	mergeableB = mergeableA + "&"
)

func wordCategory(s *sqliState, word string) byte {
	if c := s.lookupWord(sqliLookupWord, word); c != byteNull {
		return c
	}
	return sqliTokenTypeBareWord
}

// TestMergePhraseTable splits every multi-word entry of sqlKeywords into its
// leading words and last word, and checks merge joins them into the phrase's
// category exactly when both halves have a mergeable category.
func TestMergePhraseTable(t *testing.T) {
	phrases := 0
	for phrase, want := range sqlKeywords {
		i := strings.LastIndexByte(phrase, ' ')
		if i < 0 {
			continue
		}
		phrases++
		t.Run(phrase, func(t *testing.T) {
			for _, head := range []string{phrase[:i], strings.ToLower(phrase[:i])} {
				checkMerge(t, head, phrase[i+1:], want)
			}
		})
	}
	if phrases == 0 {
		t.Fatal("no multi-word phrases in sqlKeywords")
	}
}

func checkMerge(t *testing.T, head, last string, want byte) {
	t.Helper()
	s := new(sqliState)
	var a, b sqliToken
	a.assign(wordCategory(s, head), 0, len(head), head)
	b.assign(wordCategory(s, last), 0, len(last), last)
	wantMerge := strings.IndexByte(mergeableA, a.category) >= 0 &&
		strings.IndexByte(mergeableB, b.category) >= 0
	catA, catB := a.category, b.category

	got := s.merge(&a, &b)
	if got != wantMerge {
		t.Fatalf("merge(%q %c, %q %c) = %v, want %v", head, catA, last, catB, got, wantMerge)
	}
	if got && (a.category != want || a.val != head+" "+last || a.len != len(a.val)) {
		t.Fatalf("merge(%q, %q) gave token (%c, %q, len %d), want (%c, %q)",
			head, last, a.category, a.val, a.len, want, head+" "+last)
	}
}

func TestToUpperCmpLetterBounds(t *testing.T) {
	tests := []struct {
		expected, s string
		want        bool
	}{
		{"AZ", "az", true},
		{"AZ", "AZ", true},
		{"@[", "`{", false},
		{"AZ", "a", false},
	}
	for _, tt := range tests {
		t.Run(tt.expected+"/"+tt.s, func(t *testing.T) {
			if got := toUpperCmp(tt.expected, tt.s); got != tt.want {
				t.Errorf("toUpperCmp(%q, %q) = %v, want %v", tt.expected, tt.s, got, tt.want)
			}
		})
	}
}

func TestUpperRemoveNullsLetterBounds(t *testing.T) {
	var buf [8]byte
	n, truncated := upperRemoveNulls(buf[:], "a\x00z`{")
	if got := string(buf[:n]); got != "AZ`{" || truncated {
		t.Errorf("upperRemoveNulls = (%q, %v), want (\"AZ`{\", false)", got, truncated)
	}
}

// h5Dump tokenizes input in the DataState context and returns one
// printHTML5Token line per token.
func h5Dump(input string) string {
	h5 := new(h5State)
	h5.init(input, html5FlagsDataState)
	var out []string
	for h5.next() {
		out = append(out, printHTML5Token(h5))
	}
	return strings.Join(out, "\n")
}

// TestHTML5TagNameLetterBounds pins which bytes after '<' and '</' start a
// tag name: ASCII letters, including the a/z/A/Z bounds, and nothing next to
// them.
func TestHTML5TagNameLetterBounds(t *testing.T) {
	tests := []struct{ input, want string }{
		{"<a>", "TAG_NAME_OPEN,1,a\nTAG_NAME_CLOSE,1,>"},
		{"<z>", "TAG_NAME_OPEN,1,z\nTAG_NAME_CLOSE,1,>"},
		{"<A>", "TAG_NAME_OPEN,1,A\nTAG_NAME_CLOSE,1,>"},
		{"<Z>", "TAG_NAME_OPEN,1,Z\nTAG_NAME_CLOSE,1,>"},
		{"<@>", "DATA_TEXT,1,<\nDATA_TEXT,2,@>"},
		{"<[>", "DATA_TEXT,1,<\nDATA_TEXT,2,[>"},
		{"<`>", "DATA_TEXT,1,<\nDATA_TEXT,2,`>"},
		{"<{>", "DATA_TEXT,1,<\nDATA_TEXT,2,{>"},
		{"</a>", "TAG_CLOSE,1,a"},
		{"</z>", "TAG_CLOSE,1,z"},
		{"</A>", "TAG_CLOSE,1,A"},
		{"</Z>", "TAG_CLOSE,1,Z"},
		{"</@>", "TAG_COMMENT,1,@"},
		{"</[>", "TAG_COMMENT,1,["},
		{"</`>", "TAG_COMMENT,1,`"},
		{"</{>", "TAG_COMMENT,1,{"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := h5Dump(tt.input); got != tt.want {
				t.Errorf("html5 tokens of %q:\n%s\nwant:\n%s", tt.input, got, tt.want)
			}
		})
	}
}

// TestIsBlackURLSkipsLeadingHighBytes pins that isBlackURL skips leading
// DEL and high-bit bytes as well as whitespace and control bytes.
func TestIsBlackURLSkipsLeadingHighBytes(t *testing.T) {
	for _, input := range []string{
		" javascript:alert(1)",
		"\x7fjavascript:alert(1)",
		"\x80javascript:alert(1)",
	} {
		t.Run(input, func(t *testing.T) {
			if !isBlackURL(input) {
				t.Errorf("isBlackURL(%q) = false, want true", input)
			}
		})
	}
}
