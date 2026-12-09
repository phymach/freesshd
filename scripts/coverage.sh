#!/usr/bin/env bash
# Measures the test coverage of the whole module.
#
#   scripts/coverage.sh [extra go test flags, e.g. -run TestX -timeout 15m]
#
# Produces coverage.out and coverage.html in the repository root and prints the
# coverage per package and in total. The unit and acceptance tests are run with
# -coverpkg=./... so that code reached across packages counts; the freesshd
# binary built by the ac11 tests is instrumented through FREESSHD_COVERDIR and
# its coverage is merged in.
#
# When COVERAGE_MIN is set (a percentage, e.g. 80) and the total coverage is
# below it, the script prints "coverage X% is below minimum Y%" and exits 1
# after all the outputs above have been written.
set -euo pipefail
cd "$(dirname "$0")/.."

rm -rf .cover coverage.out coverage.html
mkdir -p .cover/cmd
export FREESSHD_COVERDIR="$PWD/.cover/cmd"

# -count=1: never use cached test results. With -coverpkg=./... a cached
# result replays a profile recorded against older sources, whose stale blocks
# (count 0) then lower the coverage of the packages that changed since.
go test ./... -count=1 -coverpkg=./... -covermode=atomic -coverprofile=.cover/unit.out "$@"

# No data (e.g. -short skips the CLI tests) is not an error.
go tool covdata textfmt -i=.cover/cmd -o=.cover/cmd.out 2>/dev/null || true

# Merge: the mode line of unit.out, then the blocks of cmd.out without its mode
# line. go tool cover adds up the counts of repeated blocks.
{
	cat .cover/unit.out
	if [ -s .cover/cmd.out ]; then tail -n +2 .cover/cmd.out; fi
} >coverage.out

go tool cover -html=coverage.out -o coverage.html

# Per package: a block is covered when any of its (repeated) lines has a count > 0.
echo "coverage per package:"
awk 'NR > 1 {
	split($1, a, ":"); key = $1
	n[key] = $2
	if ($3 > 0) hit[key] = 1
	file = a[1]; sub(/\/[^\/]*$/, "", file); pkg[key] = file
}
END {
	for (k in n) { tot[pkg[k]] += n[k]; if (k in hit) cov[pkg[k]] += n[k] }
	for (p in tot) printf "  %-50s %5.1f%%\n", p, (tot[p] ? 100 * cov[p] / tot[p] : 0)
}' coverage.out | sort

total=$(go tool cover -func=coverage.out | tail -n 1)
echo "$total"

if [ -n "${COVERAGE_MIN:-}" ]; then
	pct=$(echo "$total" | awk '{sub(/%$/, "", $NF); print $NF}')
	if awk -v c="$pct" -v m="$COVERAGE_MIN" 'BEGIN { exit !(c + 0 < m + 0) }'; then
		echo "coverage $pct% is below minimum $COVERAGE_MIN%" >&2
		exit 1
	fi
	echo "coverage $pct% meets minimum $COVERAGE_MIN%"
fi
