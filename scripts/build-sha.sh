#!/bin/sh
# Print the git SHA to stamp into the binary, or nothing if it is unknown.
# The Dockerfile runs this from the root of the build context, where there is
# no .git directory to ask. In order of preference:
#   REVISION                file written by scripts/deploy-railway.sh into the
#                           exact source it uploads, so it cannot be stale
#   GIT_SHA                 explicit build arg
#   RAILWAY_GIT_COMMIT_SHA  set by Railway for deploys from a connected repo
sha=""
if [ -f REVISION ]; then
	sha="$(head -n 1 REVISION)"
fi
sha="${sha:-${GIT_SHA:-${RAILWAY_GIT_COMMIT_SHA:-}}}"
# The value lands inside -ldflags, where whitespace would split it.
printf '%s' "$sha" | tr -d '[:space:]'
