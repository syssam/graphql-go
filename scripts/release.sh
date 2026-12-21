#!/usr/bin/env bash
# Tags a release of the five published modules, all at one version: the root,
# and codegen, ext/otel, transport/gqlecho and transport/gqlfiber, which import
# the root's internal packages and so work only with the root they were tested
# with (docs/module-layout.md). In the tree the four reach the root through a
# replace. Go ignores a dependency's replace, and `go install` refuses a module
# that has one, so gqlc could not be installed by version: each tag's go.mod
# requires the root's tag and has no replace. That takes three steps, with a
# push between the first two, as Go must be able to download the root's tag
# before the four can require it. This script never pushes; it prints what to
# push.
#
#   scripts/release.sh root v1.2.3     tags the root
#   scripts/release.sh modules v1.2.3  commits the four's requires, tags them
#   scripts/release.sh dev v1.2.3      puts the replaces back for development
#
# The unpublished modules (examples, benchmarks, ...) keep their replaces.
set -euo pipefail
cd "$(dirname "$0")/.."

root=github.com/syssam/graphql-go
# The published modules besides the root, as module_layout_test.go lists them.
modules=(codegen ext/otel transport/gqlecho transport/gqlfiber)
# What the tree requires of the root between releases, with a replace.
placeholder=v0.0.0-00010101000000-000000000000

usage() { echo "usage: $0 root|modules|dev vMAJOR.MINOR.PATCH[-PRERELEASE]" >&2; exit 2; }
[ $# = 2 ] || usage
step=$1 version=$2
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || usage

clean() {
  [ -z "$(git status --porcelain)" ] || { echo "release: the tree is not clean" >&2; exit 1; }
}

# The path from module m back to the root, for its replace.
up() { local p=..; local m=$1; while [[ $m == */* ]]; do p=../$p; m=${m#*/}; done; echo "$p/"; }

# The steps run go with -C, not in a subshell: a failed subshell under set -e
# exits without running the ERR trap that puts the tree back.
case $step in
root)
  clean
  git tag -a "$version" -m "$version"
  echo "Next: git push origin HEAD $version, then $0 modules $version"
  ;;
modules)
  clean
  git rev-parse -q --verify "refs/tags/$version" >/dev/null || { echo "release: no tag $version; run $0 root $version" >&2; exit 1; }
  # A failed step, such as a tidy of a tag not pushed yet, leaves the tree as
  # it was.
  trap 'git checkout -- "${modules[@]}"' ERR
  tags=()
  for m in "${modules[@]}"; do
    go -C "$m" mod edit -dropreplace="$root" -require="$root@$version"
    GOWORK=off go -C "$m" mod tidy
    git add "$m/go.mod" "$m/go.sum"
    tags+=("$m/$version")
  done
  trap - ERR
  git commit -q -m "release: the published modules require the root's $version"
  for t in "${tags[@]}"; do git tag -a "$t" -m "$t"; done
  echo "Next: git push origin HEAD ${tags[*]}, then $0 dev $version"
  ;;
dev)
  clean
  trap 'git checkout -- "${modules[@]}"' ERR
  for m in "${modules[@]}"; do
    go -C "$m" mod edit -require="$root@$placeholder" -replace="$root=$(up "$m")"
    GOWORK=off go -C "$m" mod tidy
    git add "$m/go.mod" "$m/go.sum"
  done
  trap - ERR
  git commit -q -m "release: the published modules build against the tree again, after $version"
  echo "Next: git push origin HEAD"
  ;;
*) usage ;;
esac
