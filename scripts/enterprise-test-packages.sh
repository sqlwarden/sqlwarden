#!/usr/bin/env bash
# Prints the packages whose tests the enterprise build compiles from other files
# than the community build, directly or through a dependency. All other tests are
# the same program in both builds, so running them again finds nothing new.
set -euo pipefail
export LC_ALL=C
cd "$(dirname "$0")/.."

files() {
  go list -test -deps "$@" -f '{{if not .Standard}}{{.ImportPath}}{{"\t"}}{{.GoFiles}}{{.CgoFiles}}{{.CFiles}}{{.SFiles}}{{.EmbedFiles}}{{.Imports}}{{end}}' ./... | sort -u
}

community=$(files)
enterprise=$(files -tags enterprise)
changed=$(comm -13 <(echo "$community") <(echo "$enterprise") | cut -f1)
dependencies=$(go list -tags enterprise -test -f '{{$p := .ImportPath}}{{$p}}{{"\t"}}{{$p}}{{range .Deps}}{{"\n"}}{{$p}}{{"\t"}}{{.}}{{end}}' ./...)

packages=$(awk -F'\t' 'NR == FNR { changed[$0]; next } $2 in changed && sub(/\.test$/, "", $1) { print $1 }' \
  <(echo "$changed") <(echo "$dependencies") | sort -u)

# The ee package always differs, so without it the comparison is broken.
if ! grep -qx '.*/ee' <<<"$packages"; then
  echo "enterprise-test-packages: the ee package is missing from the result" >&2
  exit 1
fi
echo "$packages"
