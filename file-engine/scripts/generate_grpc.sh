#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
exec protoc \
  -I api/proto -I /usr/include \
  --go_out=pkg/generated --go_opt=paths=source_relative \
  --go-grpc_out=pkg/generated --go-grpc_opt=paths=source_relative \
  --grpc-gateway_out=pkg/generated --grpc-gateway_opt=paths=source_relative \
  --openapiv2_out=api/openapi \
  api/proto/fileengine.proto
