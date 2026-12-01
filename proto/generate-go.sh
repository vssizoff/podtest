#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
case ${1:---check} in
  --check|--write) mode=${1:---check} ;;
  *) echo 'usage: bash proto/generate-go.sh [--check|--write]' >&2; exit 2 ;;
esac
[[ $(protoc --version) == 'libprotoc 36.1' ]] || { echo 'Requires protoc 36.1' >&2; exit 1; }
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
export GOBIN="$tmp/bin"
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.10
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1
PATH="$GOBIN:$PATH" protoc -I proto \
  --go_out="$tmp" --go_opt=module=podtest \
  --go-grpc_out="$tmp" --go-grpc_opt=module=podtest \
  podtest/invoker/v1/control.proto
for file in control.pb.go control_grpc.pb.go; do
  if [[ $mode == --write ]]; then
    cp -- "$tmp/internal/invokerpb/$file" "internal/invokerpb/$file"
  else
    diff -u "internal/invokerpb/$file" "$tmp/internal/invokerpb/$file"
  fi
done
