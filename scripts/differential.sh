#!/usr/bin/env bash
# Differential fuzzing for behavior-preserving refactors of the detection core.
#
# Copies the non-test Go files of the package at BASE_REF into
# internal/baseline (git-ignored except its placeholder doc.go), then runs the
# differential fuzz targets in differential_test.go, which feed the same
# inputs to the baseline and to the working tree and fail on any difference in
# IsSQLi verdict, SQLi fingerprint, folded SQLi tokens, or IsXSS verdict in any
# of the five parse contexts.
#
# Usage: scripts/differential.sh [BASE_REF] [FUZZTIME]
#   BASE_REF  commit to compare against (default: merge-base of HEAD and origin/main)
#   FUZZTIME  -fuzztime per target, e.g. 60s or 100000x (default: 60s);
#             0 runs only the seed corpus (tests/ fixtures and testdata/fuzz)
#
# Set KEEP_BASELINE=1 to keep the copied files after the run.
# Set LIBINJECTION_FUZZ_VERBOSE=1 to print raw inputs in failure messages.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
cd "$root"

base="${1:-$(git merge-base HEAD origin/main)}"
fuzztime="${2:-60s}"
base_sha="$(git rev-parse --verify "${base}^{commit}")"
dest="internal/baseline"
module="$(go list -m)"

# Remove everything but the committed placeholder.
cleanup() {
	find "$dest" -maxdepth 1 -type f ! -name doc.go -delete
}
if [[ "${KEEP_BASELINE:-0}" != 1 ]]; then
	trap cleanup EXIT
fi

die() {
	echo "differential: $*" >&2
	exit 1
}

cleanup
git ls-tree --name-only "$base_sha" | grep '\.go$' | grep -v '_test\.go$' |
	while read -r f; do
		[[ "$f" != doc.go ]] || die "base has a root doc.go, which would clash with the placeholder"
		git show "$base_sha:$f" |
			awk '!done && /^package libinjection([ \t]|$)/ { print "package baseline"; done = 1; next } { print }' \
				>"$dest/$f"
	done
cp scripts/baseline_export.go.in "$dest/zz_export.go"

# The copy is only a faithful baseline if it is self-contained: no file left
# in the old package, nothing embedded from disk, and no import of another
# package of this module (which would resolve to the working tree's copy).
if grep -l '^package libinjection' "$dest"/*.go; then
	die "files above still declare package libinjection"
fi
if grep -l '//go:embed' "$dest"/*.go; then
	die "files above use go:embed, which the copy does not support"
fi
if grep -l "\"$module/" "$dest"/*.go; then
	die "files above import a package of $module, which would not come from the base"
fi

echo "differential: baseline $base_sha vs working tree, fuzztime $fuzztime"

# Seed corpus first: every tests/ fixture and any saved testdata/fuzz entry.
go test -tags differential -run '^FuzzDifferential' -count=1 .

if [[ "$fuzztime" != 0 ]]; then
	for target in FuzzDifferentialSQLi FuzzDifferentialXSS; do
		go test -tags differential -run '^$' -fuzz "^${target}\$" -fuzztime "$fuzztime" .
	done
fi
