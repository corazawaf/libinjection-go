# libinjection 
[![License](https://img.shields.io/badge/License-BSD_3--Clause-blue.svg)](https://opensource.org/licenses/BSD-3-Clause)
[![codecov](https://codecov.io/gh/corazawaf/libinjection-go/branch/master/graph/badge.svg?token=RTCQXUDZQQ)](https://codecov.io/gh/corazawaf/libinjection-go)
[![CodeQL](https://github.com/corazawaf/libinjection-go/actions/workflows/codeql.yml/badge.svg)](https://github.com/corazawaf/libinjection-go/actions/workflows/codeql.yml)

libinjection is a Go porting of the libinjection([http://www.client9.com/projects/libinjection/](http://www.client9.com/projects/libinjection/)) and it's thread safe.

## How to use
### SQLi Example
```go
package main

import (
    "fmt"
    "github.com/corazawaf/libinjection-go"
)

func main() {
    result, fingerprint := libinjection.IsSQLi("-1' and 1=1 union/* foo */select load_file('/etc/passwd')--")
    fmt.Println("=========result==========: ", result)
    fmt.Println("=======fingerprint=======: ", string(fingerprint))
}
```

### XSS Example
```go
package main

import (
	"fmt"
	"github.com/corazawaf/libinjection-go"
)

func main() {
	fmt.Println("result: ", libinjection.IsXSS("<script>alert('1')</script>"))
}
```

## Testing

```sh
go test ./...
```

`TestSQLiDriver` and `TestXSSDriver` run the fixtures under `tests/`
(`--INPUT--` / `--EXPECTED--` pairs ported from upstream libinjection).

### Fuzzing

`fuzz_test.go` has two native Go fuzz targets, both seeded from every
`tests/` fixture input:

- `FuzzIsSQLi`: no panic; `IsSQLi` is deterministic, matches a fresh unpooled
  state, and returns a fingerprint (at most 5 bytes) exactly when it detects;
  fingerprinting under each flag set is deterministic.
- `FuzzIsXSS`: no panic; `IsXSS` is deterministic and equals the OR of the five
  HTML5 parse contexts, each of which is deterministic.

```sh
go test -run '^$' -fuzz '^FuzzIsSQLi$' -fuzztime 60s .
go test -run '^$' -fuzz '^FuzzIsXSS$' -fuzztime 60s .
```

CI (`.github/workflows/fuzz.yml`) runs each target for 60s on every push and
pull request. Failure messages identify the input only by length and SHA-256.
In `-fuzz` mode a new failing input is saved in `testdata/fuzz/<target>/`
(git-ignored); a failing seed is saved nowhere. Set
`LIBINJECTION_FUZZ_VERBOSE=1` to print the input. **A fuzz finding may be a detection
bypass: report it privately through a GitHub security advisory, never in a
public issue, PR or committed corpus file.**

### Differential fuzzing (refactors of the detection core)

A refactor that claims "no behavior change" must show the refactored code
returns exactly what the code before it did. `scripts/differential.sh` copies
the package's non-test Go files at a base commit into `internal/baseline`
(git-ignored except a placeholder `doc.go`, removed after the run), then runs the build-tagged targets in
`differential_test.go`, which feed each input to both and fail on any
difference in:

- `IsSQLi` verdict and fingerprint (byte for byte);
- the fingerprint **and every field of every folded token** under each of the
  six SQLi flag sets (quote none/single/double x ANSI/MySQL), so a change is
  caught even when it does not flip a verdict;
- `IsXSS` verdict, and the verdict in each of the five parse contexts;
- `htmlDecodeByteAt` and `isBlackURL` on the raw input.

From the root of your refactor branch, with `origin` fetched:

```sh
git fetch origin
# Seed corpus only (all tests/ fixtures + testdata/fuzz): fast, deterministic.
scripts/differential.sh origin/main 0
# Seeds, then 5 minutes of fuzzing per target. Run this before opening the PR.
scripts/differential.sh origin/main 5m
```

`BASE_REF` (first argument) defaults to `git merge-base HEAD origin/main`;
`FUZZTIME` (second) defaults to `60s` and accepts any `-fuzztime` value. The
script exits non-zero on the first divergence. To reproduce one, rerun the same
command: an input found while fuzzing was saved under
`testdata/fuzz/FuzzDifferential*/` and is replayed by the seed step; a failing
seed is a `tests/` fixture or an `extraSeeds` entry in `fuzz_test.go`. Add
`LIBINJECTION_FUZZ_VERBOSE=1` to print the input and the differing token
dumps, and `KEEP_BASELINE=1` to keep
`internal/baseline` for running `go test -tags differential` by hand.

CI (`.github/workflows/differential.yml`) runs
`scripts/differential.sh <PR base SHA> 60s` on pull requests whose title starts
with `refactor` (e.g. `refactor: split merge (#124)`). It is not run on other
PRs because any bug fix or detection change diverges from its base by design.
Title a behavior-preserving refactor PR accordingly, and still run the `5m`
command locally first.

`scripts/baseline_export.go.in` exports the unexported entry points the targets
compare, and is compiled against the **base** commit's code. Its
`SQLiFoldDump` must stay identical to `sqliFoldDump` in `fuzz_test.go`. If a
refactor renames something the current-side helpers in `fuzz_test.go` or
`differential_test.go` call, update those helpers, not the export file.

### Mutation testing

Mutation testing measures whether the tests would notice a behavior change:
[gremlins](https://github.com/go-gremlins/gremlins) mutates the code one
operator at a time and reruns the tests; a mutant that survives ("lived") is a
change no test catches.

```sh
# gremlins v0.7.0 needs Go >= 1.27; with GOTOOLCHAIN=auto (the default) go fetches it.
go run github.com/go-gremlins/gremlins/cmd/gremlins@v0.7.0 unleash --workers 6 .
# Include the differential seed corpus (what a refactor PR is checked against):
KEEP_BASELINE=1 scripts/differential.sh origin/main 0
go run github.com/go-gremlins/gremlins/cmd/gremlins@v0.7.0 unleash --workers 6 \
  --tags differential -E 'internal/' .
git clean -fX internal/baseline   # remove the copied files, keep doc.go
```

Recorded run, 2026-12-04, gremlins v0.7.0 (go1.27.4 toolchain), default
mutators, base commit `0ff89f0`. Efficacy = killed / (killed + lived).

| test suite | killed | lived | timed out | efficacy |
|---|---|---|---|---|
| `main` before this change (fixtures + unit tests) | 1023 | 155 | 65 | 86.84% |
| + `mutation_gaps_test.go` and fuzz seeds | 1061 | 110 | 72 | 90.61% |
| + differential seed corpus (`-tags differential`) | 1074 | 97 | 72 | 91.72% |

Mutator coverage is 99.83% in every run (2 mutants not covered).
`mutation_gaps_test.go` pins the gaps that were cheap to close. Of the
mutants still alive, many are equivalent (no observable effect): increments of
the write-only `statsFolds` counter, arithmetic on the write-only token `pos`
field (the differential token dump does catch these), counters only compared
against zero, unreachable branches in `notWhitelist`, and the `'<'` shortcut in
`IsXSS` (proven sound by `FuzzIsXSS`). The rest are real gaps, mostly in
`fold` (5-token reset patterns, loop bounds, the `IF` after `;` rule, SQL type
and comma folds), `merge` length limit, the HTML5 comment/CDATA/doctype
scanners and the Oracle float suffix in `parseNumber`: a refactor of one of
those functions should not rely on the fixtures alone and must run the
differential harness with a `FUZZTIME` of at least `5m`.

## License
libinjection-go is distributed under the same license as the [libinjection](http://www.client9.com/projects/libinjection/).
