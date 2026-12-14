#!/usr/bin/env bash
# Build the Oculus engine image, push it to Docker Hub and print the pinned reference for the Cookbook launch.
# (ghcr.io needs a token with write:packages, which the gh login here does not have.)
set -euo pipefail
cd "$(dirname "$0")"
repo="docker.io/genartr/llamos-oculus"
tag="$repo:${1:-0.1.0}"
docker build -t "$tag" .
docker push "$tag" >/dev/null
digest=$(docker inspect --format '{{index .RepoDigests 0}}' "$tag")
echo "$tag@${digest#*@}"
