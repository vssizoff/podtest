#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")/../.."
runner_dir=$(realpath "${1:?usage: bash deploy/release/acceptance.sh BIN_DIR REPORT.json}")
report=$(realpath -m "${2:?missing report path}")
[[ -x $runner_dir/podtest-invoker && -x $runner_dir/podtest-lua-runner ]]
: "${PODTEST_PODMAN_SOCKET:?set the dedicated rootless Podman socket}"
: "${PODTEST_LUA_LIBRARIES:?set the Lua runner libraries}"
[[ $(podman info --format '{{.Host.Security.Rootless}}') == true ]]
export PODTEST_LIBPOD_API_VERSION
PODTEST_LIBPOD_API_VERSION=$(podman --remote --url "unix://$PODTEST_PODMAN_SOCKET" version --format '{{.Server.APIVersion}}')
tmp=$(mktemp -d)
pg="podtest-pair-pg-${tmp##*.}"
s3="podtest-pair-s3-${tmp##*.}"
trap 'podman rm -fv "$pg" "$s3" >/dev/null 2>&1 || true; rm -rf -- "$tmp"' EXIT
chmod 0700 "$tmp"
token=$(openssl rand -hex 18)
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=127.0.0.1 \
  -addext subjectAltName=IP:127.0.0.1 -keyout "$tmp/private.key" -out "$tmp/public.crt" 2>/dev/null
podman run -d --name "$pg" -p 127.0.0.1::5432 -e POSTGRES_PASSWORD="$token" docker.io/library/postgres:17.5-alpine3.21
podman run -d --name "$s3" -p 127.0.0.1::9000 -v "$tmp:/certs:ro,Z" \
  -e MINIO_ROOT_USER=acceptance -e MINIO_ROOT_PASSWORD="$token" \
  docker.io/minio/minio@sha256:a1a8bd4ac40ad7881a245bab97323e18f971e4d4cba2c2007ec1bedd21cbaba2 server /data --certs-dir /certs
export DATABASE_URL="postgres://postgres:$token@$(podman port "$pg" 5432)/postgres?sslmode=disable"
export S3_URL="https://$(podman port "$s3" 9000)" SSL_CERT_FILE="$tmp/public.crt"
export S3_BUCKET=release-acceptance S3_ACCESS_KEY=acceptance S3_SECRET_KEY="$token"
export PODTEST_PROTECTED_ACCEPTANCE=1 PODTEST_ARTIFACT_ACCEPTANCE=1
export PODTEST_STANDARD_WORKER="$runner_dir/podtest-invoker" PODTEST_LUA_WORKER="$runner_dir/podtest-invoker"
export PODTEST_LUA_RUNNER="$runner_dir/podtest-lua-runner"
unset PODTEST_STANDARD_LOAD PODTEST_NATS_RESTORE_HOOK PODTEST_NATS_URL
for var in PODTEST_STANDARD_SH_IMAGE PODTEST_STANDARD_JS_IMAGE; do
  image=${!var}
  [[ $image =~ ^[^[:space:]@]+@sha256:[a-f0-9]{64}$ ]]
  podman pull --policy=missing "$image"
  export "${var}_ID=$(podman image inspect --format '{{.Id}}' "$image")"
done
ready=false
for _ in {1..45}; do
  if podman exec "$pg" pg_isready -h 127.0.0.1 -U postgres >/dev/null && curl -fsS --cacert "$SSL_CERT_FILE" "$S3_URL/minio/health/ready"; then
    ready=true
    break
  fi
  sleep 1
done
[[ $ready == true ]]
go test -json -count=1 -timeout=6m ./internal/judging -run '^Test(StandardSubmissionExecution|LuaSubmissionExecution|ProtectedQueueRoles)$' | tee "$report"
python3 deploy/release/check-acceptance.py "$report"
