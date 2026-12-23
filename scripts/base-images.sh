#!/bin/sh
# Makes loop-agent-base:latest and loop-chrome-base:latest match their
# Dockerfiles in internal/container/image for `make docker-build`, the way the
# daemon does for the release images: pull the image published for this version
# of the file (no login needed) once its signature is checked, or build it here
# when either fails. The agent's holds the latest released loop, which container/Dockerfile replaces
# with this checkout's. A local image that already matches its file is kept
# without asking the registry; remove it to get the latest published one:
#   docker rmi loop-agent-base:latest loop-chrome-base:latest
#
# Usage: scripts/base-images.sh [agent|chrome]   (both by default)
# LOOP_BASE_IMAGE and LOOP_CHROME_BASE_IMAGE override where they're pulled
# from, without a tag.
set -eu

dir=$(cd "$(dirname "$0")/../internal/container/image" && pwd)

# pull <local name> <source> <hash>
# Checks the signature first, then pulls that digest: the image it gets is the
# one it checked.
pull() {
    digest=$(docker buildx imagetools inspect --format '{{.Manifest.Digest}}' "$2:df-$3") || return 1
    (cd "$dir" && go run github.com/radutopala/loop/cmd/loop verify-image "$digest") || return 1
    docker pull "$2@$digest" || return 1
    if [ "$(docker image inspect --format '{{index .Config.Labels "loop.base_hash"}}' "$2@$digest")" = "$3" ]; then
        docker tag "$2@$digest" "$1" && ok=0 || ok=1
    else
        echo "$2@$digest was made from another Dockerfile" >&2
        ok=1
    fi
    docker rmi "$2@$digest" >/dev/null || true
    return $ok
}

# ensure <local name> <Dockerfile> <source> <docker build options...>
ensure() {
    name=$1 file=$2 source=$3
    shift 3
    if command -v sha256sum >/dev/null 2>&1; then
        hash=$(sha256sum "$dir/$file" | cut -c1-12)
    else
        hash=$(shasum -a 256 "$dir/$file" | cut -c1-12)
    fi

    have=$(docker image inspect --format '{{index .Config.Labels "loop.base_hash"}}' "$name" 2>/dev/null || true)
    if [ "$have" = "$hash" ]; then
        echo "$name is up to date ($hash)"
        return
    fi

    if pull "$name" "$source" "$hash"; then
        echo "Pulled $name ($hash)"
    else
        echo "Couldn't use $source:df-$hash, building $name locally"
        docker build "$@" --label "loop.base_hash=$hash" -t "$name" -f "$dir/$file" "$dir"
    fi
}

agent() {
    ensure loop-agent-base:latest base.Dockerfile \
        "${LOOP_BASE_IMAGE:-ghcr.io/radutopala/loop/agent-base}" --no-cache-filter agent-base
}

chrome() {
    ensure loop-chrome-base:latest chrome-base.Dockerfile \
        "${LOOP_CHROME_BASE_IMAGE:-ghcr.io/radutopala/loop/chrome-base}" --pull --no-cache
}

case "${1:-all}" in
    agent) agent ;;
    chrome) chrome ;;
    all) agent; chrome ;;
    *) echo "usage: $0 [agent|chrome]" >&2; exit 2 ;;
esac
