#!/bin/sh
# Deploy one committed revision of Stash to Railway, stamped with its git SHA.
#
#   railway link   # once, in this clone: pick the Stash project
#   scripts/deploy-railway.sh [ref]        # default: HEAD
#
# Use this instead of a bare `railway up`. The upload never includes .git, so a
# bare upload builds a binary that reports git_sha "unknown". This exports the
# ref to a temporary directory, records its SHA there and uploads that, so what
# runs is exactly the commit it claims to be.
#
# RAILWAY_BIN, RAILWAY_SERVICE and RAILWAY_ENV override the defaults.
set -eu

railway_bin="${RAILWAY_BIN:-railway}"
service="${RAILWAY_SERVICE:-stash}"
environment="${RAILWAY_ENV:-production}"
ref="${1:-HEAD}"

# The repository this script lives in, wherever it is called from: the working
# directory must never decide what gets deployed as Stash.
root="$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"
sha="$(git -C "$root" rev-parse --verify "${ref}^{commit}")"
cd "$root"

# Never run `up` unlinked: the Railway CLI can create a new, billable project
# instead of failing.
if ! "$railway_bin" status >/dev/null; then
	echo "deploy-railway: this directory is not linked to a Railway project; run 'railway link' first" >&2
	exit 1
fi

if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
	echo "deploy-railway: uncommitted changes are NOT deployed; deploying commit $sha" >&2
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

mkdir "$tmp/src"
git archive --format=tar --output="$tmp/src.tar" "$sha"
tar -x -C "$tmp/src" -f "$tmp/src.tar"
printf '%s\n' "$sha" >"$tmp/src/REVISION"

echo "deploy-railway: deploying $sha to service $service ($environment)"
"$railway_bin" up "$tmp/src" --path-as-root --service "$service" --environment "$environment" --ci
