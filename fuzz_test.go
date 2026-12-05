package libinjection

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sqliFlagSets are the flag combinations IsSQLi fingerprints under (see
// check), plus double-quote ANSI for completeness.
var sqliFlagSets = []int{
	sqliFlagQuoteNone | sqliFlagSQLAnsi,
	sqliFlagQuoteNone | sqliFlagSQLMysql,
	sqliFlagQuoteSingle | sqliFlagSQLAnsi,
	sqliFlagQuoteSingle | sqliFlagSQLMysql,
	sqliFlagQuoteDouble | sqliFlagSQLAnsi,
	sqliFlagQuoteDouble | sqliFlagSQLMysql,
}

// xssContexts are the five HTML5 parse contexts IsXSS tries.
var xssContexts = []int{
	html5FlagsDataState,
	html5FlagsValueNoQuote,
	html5FlagsValueSingleQuote,
	html5FlagsValueDoubleQuote,
	html5FlagsValueBackQuote,
}

// fuzzVerbose reports whether failure messages may include the raw input.
// Off by default so that a fuzz failure in public CI logs does not disclose a
// potential bypass; set LIBINJECTION_FUZZ_VERBOSE=1 when debugging locally.
func fuzzVerbose() bool {
	return os.Getenv("LIBINJECTION_FUZZ_VERBOSE") == "1"
}

// describeInput identifies a fuzz input in a failure message without leaking
// it unless fuzzVerbose is set. In -fuzz mode the Go fuzzer also writes a new
// failing input to testdata/fuzz/<target>/; a failing seed (a tests/ fixture
// or an extraSeeds entry, replayed by plain go test) is saved nowhere, so
// rerun with LIBINJECTION_FUZZ_VERBOSE=1 to see it.
func describeInput(input string) string {
	if fuzzVerbose() {
		return fmt.Sprintf("%q", input)
	}
	return fmt.Sprintf("len=%d sha256=%x", len(input), sha256.Sum256([]byte(input)))
}

// addFixtureSeeds seeds f with the INPUT section of every tests/ fixture, so
// fuzzing starts from known-interesting SQLi, XSS and tokenizer input.
func addFixtureSeeds(f *testing.F) {
	f.Helper()
	paths, err := filepath.Glob(filepath.Join("tests", "test-*.txt"))
	if err != nil {
		f.Fatal(err)
	}
	if len(paths) == 0 {
		f.Fatal("no fixtures found under tests/")
	}
	for _, p := range paths {
		f.Add(readTestData(p)[sectionInput])
	}
	for _, seed := range extraSeeds {
		f.Add(seed)
	}
}

// extraSeeds cover inputs the fixtures barely reach: empty and NUL input, and
// the HTML character references htmlDecodeByteAt and isBlackURL decode, which
// the differential XSS target also calls on the raw input.
var extraSeeds = []string{
	"",
	"\x00",
	"&#65;",
	"&#x41;",
	"&#X41",
	"&#1114112;",
	"&#x110000;",
	"&Tab;",
	"&NewLine;",
	"&tab;",
	"ja&Tab;va&#x0A;script&colon;alert(1)",
	"&#106;avascript:alert(1)",
	"data:text/html,x",
	"<a href=&#x6A;avascript:alert(1)>",
}

// sqliFoldDump fingerprints input under flags on a fresh state and returns
// the fingerprint plus every field of each folded token that produced it.
//
// The differential harness compares this against SQLiFoldDump in
// scripts/baseline_export.go.in; keep the two bodies identical.
func sqliFoldDump(input string, flags int) (fingerprint, tokens string) {
	s := new(sqliState)
	sqliInit(s, input, flags)
	fp := s.sqliFingerprint(flags)
	var b strings.Builder
	for i := 0; i < len(fp); i++ {
		t := &s.tokenVec[i]
		fmt.Fprintf(&b, "%d:%d:%d:%q:%q:%q:%q\n",
			t.pos, t.len, t.count, t.category, t.strOpen, t.strClose, t.val)
	}
	return fp, b.String()
}

// FuzzIsSQLi checks IsSQLi invariants that hold for any input: no panic, a
// result that is deterministic and independent of pooled state, and a
// fingerprint that is empty exactly when the input is not SQLi.
func FuzzIsSQLi(f *testing.F) {
	addFixtureSeeds(f)
	f.Fuzz(func(t *testing.T, input string) {
		detected, fp := IsSQLi(input)
		checkSQLiStable(t, input, detected, fp)
		if detected == (fp == "") || len(fp) > maxTokens {
			t.Fatalf("IsSQLi returned (%v, %q) on %s", detected, fp, describeInput(input))
		}
		checkFoldStable(t, input)
	})
}

// checkSQLiStable fails t unless IsSQLi, called again and run on a fresh
// unpooled state, agrees with the first result (detected, fp).
func checkSQLiStable(t *testing.T, input string, detected bool, fp string) {
	t.Helper()
	if again, fp2 := IsSQLi(input); again != detected || fp2 != fp {
		t.Fatalf("IsSQLi not deterministic on %s: (%v, %q) then (%v, %q)",
			describeInput(input), detected, fp, again, fp2)
	}
	fresh := new(sqliState)
	sqliInit(fresh, input, 0)
	got := fresh.check()
	if !got {
		fresh.fingerprint = ""
	}
	if got != detected || fresh.fingerprint != fp {
		t.Fatalf("IsSQLi (%v, %q) differs from a fresh state (%v, %q) on %s",
			detected, fp, got, fresh.fingerprint, describeInput(input))
	}
}

// checkFoldStable fails t unless fingerprinting under every flag set is
// deterministic, fingerprint and folded tokens alike.
func checkFoldStable(t *testing.T, input string) {
	t.Helper()
	for _, flags := range sqliFlagSets {
		fp1, tok1 := sqliFoldDump(input, flags)
		if fp2, tok2 := sqliFoldDump(input, flags); fp1 != fp2 || tok1 != tok2 {
			t.Fatalf("fingerprint under flags %d not deterministic on %s", flags, describeInput(input))
		}
	}
}

// FuzzIsXSS checks IsXSS invariants that hold for any input: no panic, a
// deterministic verdict, and a verdict equal to the OR of the five parse
// contexts (which also proves the DataState '<' shortcut in IsXSS sound).
func FuzzIsXSS(f *testing.F) {
	addFixtureSeeds(f)
	f.Fuzz(func(t *testing.T, input string) {
		detected := IsXSS(input)
		if IsXSS(input) != detected {
			t.Fatalf("IsXSS not deterministic on %s", describeInput(input))
		}
		if anyContext := xssAnyContext(t, input); anyContext != detected {
			t.Fatalf("IsXSS = %v but OR of the five contexts = %v on %s",
				detected, anyContext, describeInput(input))
		}
	})
}

// xssAnyContext runs every parse context on input, failing t if one is not
// deterministic, and reports whether any of them detected XSS.
func xssAnyContext(t *testing.T, input string) bool {
	t.Helper()
	anyContext := false
	for _, ctx := range xssContexts {
		got := isXSS(input, ctx)
		if isXSS(input, ctx) != got {
			t.Fatalf("isXSS context %d not deterministic on %s", ctx, describeInput(input))
		}
		anyContext = anyContext || got
	}
	return anyContext
}
