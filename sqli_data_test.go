package libinjection

import (
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// byteParserGolden pins the SQLi tokenizer's per-byte dispatch table: row r,
// column c is the parser for byte 16*r+c, as a code from byteParserCodes. It
// mirrors char_parse_map in upstream libinjection_sqli.c. A wrong entry
// silently changes the tokens and fingerprint of every input that has the byte
// at a token start, so any edit here must be deliberate.
var byteParserGolden = [16]string{
	"________________",  // 0x00
	"________________",  // 0x10
	"_2s#$12scc21c-n/",  // 0x20  !"#$%&'()*+,-./
	"nnnnnnnnnn2c222?",  // 0x30 0123456789:;<=>?
	"@wbwwewwwwwwwwNw",  // 0x40 @ABCDEFGHIJKLMNO
	"wqwwwuwwxww[\\?1w", // 0x50 PQRSTUVWXYZ[\]^_
	"`wbwwewwwwwwwwNw",  // 0x60 `abcdefghijklmno
	"wqwwwuwwxwwc2c1_",  // 0x70 pqrstuvwxyz{|}~ DEL
	"wwwwwwwwwwwwwwww",  // 0x80
	"wwwwwwwwwwwwwwww",  // 0x90
	"_wwwwwwwwwwwwwww",  // 0xA0
	"wwwwwwwwwwwwwwww",  // 0xB0
	"wwwwwwwwwwwwwwww",  // 0xC0
	"wwwwwwwwwwwwwwww",  // 0xD0
	"wwwwwwwwwwwwwwww",  // 0xE0
	"wwwwwwwwwwwwwwww",  // 0xF0
}

var byteParserCodes = map[byte]string{
	'_':  "parseWhite",
	'w':  "parseWord",
	'1':  "parseOperator1",
	'2':  "parseOperator2",
	's':  "parseString",
	'#':  "parseHash",
	'$':  "parseMoney",
	'c':  "parseByte",
	'-':  "parseDash",
	'n':  "parseNumber",
	'/':  "parseSlash",
	'?':  "parseOther",
	'@':  "parseVar",
	'b':  "parseBString",
	'e':  "parseEString",
	'N':  "parseNqString",
	'q':  "parseQString",
	'u':  "parseUString",
	'x':  "parseXString",
	'[':  "parseBWord",
	'\\': "parseBackSlash",
	'`':  "parseTick",
}

func funcName(f any) string {
	name := runtime.FuncForPC(reflect.ValueOf(f).Pointer()).Name()
	return name[strings.LastIndexByte(name, '.')+1:]
}

// TestByteParserRanges checks the documented shape of byteParserRanges:
// ascending, non-overlapping and covering 0x00-0xFF with no gaps, so no byte
// is left nil or assigned twice with the last range silently winning.
func TestByteParserRanges(t *testing.T) {
	next := 0
	for _, r := range byteParserRanges {
		if int(r.lo) != next {
			t.Fatalf("range [0x%02X, 0x%02X] starts at 0x%02X, want 0x%02X (gap or overlap)", r.lo, r.hi, r.lo, next)
		}
		if r.hi < r.lo {
			t.Fatalf("range [0x%02X, 0x%02X] is empty (hi < lo)", r.lo, r.hi)
		}
		if r.parse == nil {
			t.Fatalf("range [0x%02X, 0x%02X] has a nil parser", r.lo, r.hi)
		}
		next = int(r.hi) + 1
	}
	if next != 256 {
		t.Fatalf("ranges cover bytes below 0x%02X only, want all of 0x00-0xFF", next)
	}
}

func TestByteParsersTable(t *testing.T) {
	if len(byteParsers) != 256 {
		t.Fatalf("byteParsers has %d entries, want 256", len(byteParsers))
	}
	for i, p := range byteParsers {
		row := byteParserGolden[i/16]
		if len(row) != 16 {
			t.Fatalf("golden row 0x%02X has %d codes, want 16", i&0xF0, len(row))
		}
		want, ok := byteParserCodes[row[i%16]]
		if !ok {
			t.Fatalf("golden code %q for byte 0x%02X is not in byteParserCodes", row[i%16], i)
		}
		if p == nil {
			t.Errorf("byte 0x%02X: parser is nil, want %s", i, want)
			continue
		}
		if got := funcName(p); got != want {
			t.Errorf("byte 0x%02X: parser is %s, want %s", i, got, want)
		}
	}
}
