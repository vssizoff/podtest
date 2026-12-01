#!/usr/bin/env bash
set -euo pipefail
invoker=$(realpath "${1:?missing Invoker checkout}")
output=$(realpath "${2:?missing release directory}")
cd -- "$(dirname -- "$0")/../.."
test "$(git rev-parse HEAD)" = "${PODTEST_SHA:?}"
test "$(git -C "$invoker" rev-parse HEAD)" = "${INVOKER_SHA:?}"
test -z "$(git status --porcelain)"
test -z "$(git -C "$invoker" status --porcelain)"
python3 deploy/release/check-acceptance.py "$output/acceptance.jsonl"
for name in backend nginx; do
  tag="localhost/podtest-$name:$PODTEST_SHA"
  podman build -t "$tag" -f "deploy/$name.Dockerfile" .
  podman save --format oci-archive -o "$output/$name.oci.tar" "$tag"
done
cp deploy/podtest-{stack,artifacts,grader,execution@}.service "$output/"
python3 deploy/release/manifest.py create "$output" "$PODTEST_SHA" "$INVOKER_SHA" "$PODTEST_STANDARD_SH_IMAGE" "$PODTEST_STANDARD_JS_IMAGE"
