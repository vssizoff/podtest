#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
invoker=${1:?usage: bash proto/check-invoker.sh INVOKER_CHECKOUT}
schema=proto/podtest/invoker/v1/control.proto
pin=$(cat -- "$invoker/proto/control.podtest-sha")
[[ $pin =~ ^[0-9a-f]{40}$ ]] || { echo 'Invalid Podtest schema pin' >&2; exit 1; }
git merge-base --is-ancestor "$pin" HEAD || { echo 'Schema pin must be in Podtest release history' >&2; exit 1; }
git show "$pin:$schema" | cmp - "$invoker/proto/control.proto"
cmp -- "$schema" "$invoker/proto/control.proto"
