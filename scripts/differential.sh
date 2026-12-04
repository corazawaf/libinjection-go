#!/usr/bin/env bash
# Differential fuzzing for behavior-preserving refactors of the detection core.
#
# Copies the non-test Go files of the package at BASE_REF into
# internal/baseline (git-ignored), then runs the differential fuzz targets in
# differential_test.go, which feed the same inputs to the baseline and to the
# working tree and fail on any difference in IsSQLi verdict, SQLi fingerprint,
# folded SQLi tokens, or IsXSS verdict in any of the five parse contexts.
#
# Usage: scripts/differential.sh [BASE_REF] [FUZZTIME]
#   BASE_REF  commit to compare against (default: merge-base of HEAD and origin/main)
#   FUZZTIME  -fuzztime per target, e.g. 60s or 100000x (default: 60s);
#             0 runs only the seed corpus (tests/ fixtures and testdata/fuzz)
#
# Set KEEP_BASELINE=1 to keep internal/baseline after the run.
# Set LIBINJECTION_FUZZ_VERBOSE=1 to print raw inputs in failure messages.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
cd "$root"

base="${1:-$(git merge-base HEAD origin/main)}"
fuzztime="${2:-60s}"
base_sha="$(git rev-parse --verify "${base}^{commit}")"
dest="internal/baseline"

cleanup() {
	rm -rf "$dest"
	rmdir internal 2>/dev/null || true
}
if [ "${KEEP_BASELINE:-0}" != 1 ]; then
	trap cleanup EXIT
fi

rm -rf "$dest"
mkdir -p "$dest"
git ls-tree --name-only "$base_sha" | grep '\.go$' | grep -v '_test\.go$' |
	while read -r f; do
		git show "$base_sha:$f" |
			awk '!done && $0 == "package libinjection" { print "package baseline"; done = 1; next } { print }' \
				>"$dest/$f"
	done
cp scripts/baseline_export.go.in "$dest/zz_export.go"

echo "differential: baseline $base_sha vs working tree, fuzztime $fuzztime"

# Seed corpus first: every tests/ fixture and any saved testdata/fuzz entry.
go test -tags differential -run '^FuzzDifferential' -count=1 .

if [ "$fuzztime" != 0 ]; then
	for target in FuzzDifferentialSQLi FuzzDifferentialXSS; do
		go test -tags differential -run '^$' -fuzz "^${target}\$" -fuzztime "$fuzztime" .
	done
fi
