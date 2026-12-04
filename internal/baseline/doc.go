// Package baseline holds the detection core of libinjection-go at a base
// commit, so the differential fuzz targets (differential_test.go, build tag
// "differential") can run it side by side with the working tree.
//
// Only this file is committed. scripts/differential.sh copies the base
// commit's non-test Go files here, plus scripts/baseline_export.go.in, and
// removes them again after the run; see "Differential fuzzing" in README.md.
// The placeholder keeps the import resolvable for go mod tidy, which reads
// files under every build tag.
package baseline
