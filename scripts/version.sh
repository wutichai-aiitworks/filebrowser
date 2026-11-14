#!/bin/sh
# Prints the version string baked into the binary and shown in the UI.
#
#   on a tag:     <tag>                     e.g. v2.63.24
#   otherwise:    <branch>_<short commit>   e.g. main_44e59fc
#
# CI checks out a detached commit, so Woodpecker's variables take precedence
# (CI_COMMIT_TAG, CI_COMMIT_BRANCH / CI_COMMIT_SOURCE_BRANCH, CI_COMMIT_SHA);
# locally it falls back to git. Prints "local" when neither is available.
set -eu

cd "$(dirname "$0")/.."

tag="${CI_COMMIT_TAG:-}"
if [ -z "$tag" ]; then
  tag="$(git describe --tags --exact-match HEAD 2>/dev/null || true)"
fi
if [ -n "$tag" ]; then
  printf '%s\n' "$tag"
  exit 0
fi

sha="${CI_COMMIT_SHA:-}"
if [ -n "$sha" ]; then
  sha="$(printf '%s' "$sha" | cut -c1-7)"
else
  sha="$(git rev-parse --short=7 HEAD 2>/dev/null || true)"
fi

branch="${CI_COMMIT_BRANCH:-${CI_COMMIT_SOURCE_BRANCH:-}}"
if [ -z "$branch" ]; then
  branch="$(git rev-parse --abbrev-ref HEAD 2>/dev/null || true)"
  [ "$branch" = "HEAD" ] && branch="detached"
fi

if [ -z "$sha" ] || [ -z "$branch" ]; then
  printf 'local\n'
  exit 0
fi

# Keep the value safe inside -ldflags and image labels: no whitespace or quotes.
branch="$(printf '%s' "$branch" | tr -d ' \t\n"'"'"'')"
printf '%s_%s\n' "$branch" "$sha"
