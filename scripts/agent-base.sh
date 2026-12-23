#!/bin/sh
# Makes loop-agent-base:latest match internal/container/image/base.Dockerfile
# for `make docker-build`, the way the daemon does for the release image: pull
# the image published for this version of the file (no login needed), or build
# it here when the pull fails. A local image that already matches is kept
# without asking the registry; remove it to get the latest published one:
#   docker rmi loop-agent-base:latest
#
# LOOP_BASE_IMAGE overrides where it's pulled from, without a tag.
set -eu

dir=$(cd "$(dirname "$0")/../internal/container/image" && pwd)
name=loop-agent-base:latest
source=${LOOP_BASE_IMAGE:-ghcr.io/radutopala/loop/agent-base}

if command -v sha256sum >/dev/null 2>&1; then
    hash=$(sha256sum "$dir/base.Dockerfile" | cut -c1-12)
else
    hash=$(shasum -a 256 "$dir/base.Dockerfile" | cut -c1-12)
fi

have=$(docker image inspect --format '{{index .Config.Labels "loop.base_hash"}}' "$name" 2>/dev/null || true)
if [ "$have" = "$hash" ]; then
    echo "Agent base image up to date ($hash)"
    exit 0
fi

ref="$source:df-$hash"
if docker pull "$ref"; then
    docker tag "$ref" "$name"
    docker rmi "$ref" >/dev/null
    echo "Pulled the agent base image ($hash)"
else
    echo "Couldn't pull $ref, building the agent base image locally"
    docker build --label "loop.base_hash=$hash" -t "$name" -f "$dir/base.Dockerfile" "$dir"
fi
