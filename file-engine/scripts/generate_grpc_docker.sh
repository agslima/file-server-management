#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

docker build -t protoc-gen -f build/docker/protoc-gen.Dockerfile .

docker run --rm \
  -u "$(id -u):$(id -g)" \
  -v "$PWD:/workspace" \
  -w /workspace \
  protoc-gen \
  sh scripts/generate_grpc.sh
