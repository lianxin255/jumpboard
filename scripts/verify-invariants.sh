#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

for proof in scripts/proofs/*.smt2; do
  answers=$(z3 "$proof")
  count=$(grep -c '^[(]check-sat[)]$' "$proof")
  if ! awk -v expected="$count" '
      $0 != "unsat" { bad = 1 }
      END { exit (bad || expected < 1 || NR != expected) }
    ' <<< "$answers"; then
    printf '%s: expected %s unsat answers, got\n%s\n' "$proof" "$count" "$answers" >&2
    exit 1
  fi
  printf '%s: %d obligations proved\n' "$proof" "$count"
done

# Every property test in the repository runs here. There is no list of
# names to keep in step with the sources: a property this script leaves out
# is a property nobody runs. The expected names are read from the test files
# Go builds on this machine, and after the run the names that reported a
# pass have to match them exactly. A property that was renamed, skipped or
# did not run fails the script, and so does a package that cannot be built.
#
# The packages come before the flags: a flag only the test binary knows,
# given ahead of them, makes go test drop the packages and pass on an empty
# run.
test_files=$(go list -f '{{range .TestGoFiles}}{{printf "%s/%s\n" $.Dir .}}{{end}}{{range .XTestGoFiles}}{{printf "%s/%s\n" $.Dir .}}{{end}}' ./... | grep -v '^$')
expected=$(xargs grep -hoE '^func TestProp[A-Za-z0-9_]+' <<< "$test_files" | sed -E 's/^func //' | sort)
if [[ -z $expected ]]; then
  echo 'verify-invariants: no property test found in any package' >&2
  exit 1
fi
packages=()
package_dirs=$(sed -E 's#/[^/]+$##' <<< "$test_files" | sort -u)
while IFS= read -r directory; do
  if grep -qE '^func TestProp' "$directory"/*_test.go 2>/dev/null; then
    packages+=("$directory")
  fi
done <<< "$package_dirs"
if ! output=$(go test "${packages[@]}" -count=1 -v -run '^TestProp' 2>&1); then
  printf '%s\n' "$output" >&2
  exit 1
fi
passed=$(grep -E '^--- PASS: TestProp' <<< "$output" | sed -E 's/^--- PASS: (TestProp[A-Za-z0-9_]+) .*/\1/' | sort)
if [[ $passed != "$expected" ]]; then
  echo 'verify-invariants: these properties did not run and pass (a renamed, skipped or missing one):' >&2
  comm -23 <(printf '%s\n' "$expected") <(printf '%s\n' "$passed") >&2
  exit 1
fi
printf '%d properties ran and passed in %d packages\n' "$(wc -l <<< "$expected" | tr -d ' ')" "${#packages[@]}"

# Exercise the published archive format with the same ditto implementation as CI.
if [[ $(uname -s) == Darwin ]]; then
  ruby scripts/test_release_assets.rb
fi
