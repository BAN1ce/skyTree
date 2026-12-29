#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
image="skytree:build-test-$$"
docker build -f deploy/docker/Dockerfile -t "$image" .
docker run --rm --entrypoint /app/skytree "$image" --version
