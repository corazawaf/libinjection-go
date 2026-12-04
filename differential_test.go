//go:build differential

// Differential fuzz targets: run the detection core at a base commit (copied
// into internal/baseline by scripts/differential.sh) and the working tree on
// the same input and fail on any divergence. Run them through the script; see
// "Differential fuzzing" in README.md.

package libinjection

import (
	"testing"

	"github.com/corazawaf/libinjection-go/internal/baseline"
)

// FuzzDifferentialSQLi asserts the working tree matches the baseline on the
// IsSQLi verdict and fingerprint, and on the fingerprint and folded tokens
// under every flag set IsSQLi uses.
func FuzzDifferentialSQLi(f *testing.F) {
	addFixtureSeeds(f)
	f.Fuzz(func(t *testing.T, input string) {
		got, gotFP := IsSQLi(input)
		want, wantFP := baseline.IsSQLi(input)
		if got != want || gotFP != wantFP {
			t.Fatalf("IsSQLi on %s = (%v, %q), baseline (%v, %q)",
				describeInput(input), got, gotFP, want, wantFP)
		}
		for _, flags := range sqliFlagSets {
			checkFoldMatchesBaseline(t, input, flags)
		}
	})
}

// checkFoldMatchesBaseline fails t if fingerprinting input under flags gives
// a different fingerprint or different folded tokens than the baseline.
func checkFoldMatchesBaseline(t *testing.T, input string, flags int) {
	t.Helper()
	gotFP, gotTok := sqliFoldDump(input, flags)
	wantFP, wantTok := baseline.SQLiFoldDump(input, flags)
	if gotFP != wantFP {
		t.Fatalf("fingerprint under flags %d on %s = %q, baseline %q",
			flags, describeInput(input), gotFP, wantFP)
	}
	if gotTok != wantTok {
		if fuzzVerbose() {
			t.Fatalf("folded tokens under flags %d on %s differ (fingerprint %q):\ngot:\n%sbaseline:\n%s",
				flags, describeInput(input), gotFP, gotTok, wantTok)
		}
		t.Fatalf("folded tokens under flags %d on %s differ (fingerprint %q); "+
			"set LIBINJECTION_FUZZ_VERBOSE=1 to print them", flags, describeInput(input), gotFP)
	}
}

// FuzzDifferentialXSS asserts the working tree matches the baseline on the
// IsXSS verdict, on the verdict in each of the five parse contexts, and on
// the URL entity decoder and URL blacklist the attribute checks rely on.
func FuzzDifferentialXSS(f *testing.F) {
	addFixtureSeeds(f)
	f.Fuzz(func(t *testing.T, input string) {
		if got, want := IsXSS(input), baseline.IsXSS(input); got != want {
			t.Fatalf("IsXSS on %s = %v, baseline %v", describeInput(input), got, want)
		}
		for _, ctx := range xssContexts {
			if got, want := isXSS(input, ctx), baseline.XSSContext(input, ctx); got != want {
				t.Fatalf("isXSS context %d on %s = %v, baseline %v", ctx, describeInput(input), got, want)
			}
		}
		checkURLHelpersMatchBaseline(t, input)
	})
}

// checkURLHelpersMatchBaseline fails t if htmlDecodeByteAt or isBlackURL
// disagree with the baseline on input.
func checkURLHelpersMatchBaseline(t *testing.T, input string) {
	t.Helper()
	gotB, gotN := htmlDecodeByteAt(input)
	wantB, wantN := baseline.HTMLDecodeByteAt(input)
	if gotB != wantB || gotN != wantN {
		t.Fatalf("htmlDecodeByteAt on %s = (%d, %d), baseline (%d, %d)",
			describeInput(input), gotB, gotN, wantB, wantN)
	}
	if got, want := isBlackURL(input), baseline.IsBlackURL(input); got != want {
		t.Fatalf("isBlackURL on %s = %v, baseline %v", describeInput(input), got, want)
	}
}
