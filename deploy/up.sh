#!/bin/sh
set -eu
cd "$(dirname "$0")/.."

oidc_service=
if [ "${1:-}" = '--dev' ]; then
    shift
    oidc_service=dex
    set -- --env-file deploy/dev.env -f compose.yaml -f compose.dev.yaml "$@"
fi

compose() { podman-compose "$@"; }

services=$(compose "$@" config --services)
artifacts_service=
if printf '%s\n' "$services" | grep -qx podtest-artifacts; then
    artifacts_service=podtest-artifacts
fi

# podman-compose 1.6 maps depends_on to Podman's --requires, including
# completed jobs. Start each stage explicitly so each job can exit normally.
if [ "${PODTEST_SKIP_BUILD:-0}" = 1 ]; then
    : # Use images built locally or provisioned before deployment.
elif [ -n "${PODTEST_NPM_REGISTRY:-}" ]; then
    compose "$@" build --build-arg "NPM_CONFIG_REGISTRY=$PODTEST_NPM_REGISTRY" backend-api nginx
else
    compose "$@" build backend-api nginx
fi

up_help=$(compose up --help)
legacy_compose=
if ! printf '%s\n' "$up_help" | grep -q -- '--wait-timeout'; then
    legacy_compose=1
    # Compose 1.4 tries to create existing containers and cannot read their
    # config hashes on Podman 6.2. Create once, then start each stage explicitly.
    containers=$(compose "$@" ps -q)
    if [ -n "$containers" ]; then
        compose "$@" down
    fi
    compose "$@" up --no-start --no-build --no-deps \
        postgres nats minio openfga backend-api backend-worker nginx $oidc_service $artifacts_service
    compose "$@" start postgres nats minio $oidc_service
else
    compose "$@" up -d --no-build --no-deps postgres nats minio $oidc_service
fi
attempt=0
until compose "$@" exec -T postgres sh -c 'pg_isready -h 127.0.0.1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"' >/dev/null 2>&1; do
    attempt=$((attempt + 1))
    if [ "$attempt" -ge 60 ]; then
        echo 'PostgreSQL did not become ready within 60 attempts' >&2
        exit 1
    fi
    sleep 1
done
compose "$@" run --rm --no-deps db-migrate
compose "$@" run --rm --no-deps openfga-migrate
if [ -n "$legacy_compose" ]; then
    compose "$@" start openfga
else
    compose "$@" up -d --no-build --no-deps openfga
fi
compose "$@" run --rm --no-deps storage-init
compose "$@" run --rm --no-deps openfga-model
if [ -n "$legacy_compose" ]; then
    compose "$@" start backend-api backend-worker nginx $artifacts_service
else
    compose "$@" up -d --no-build --no-deps --force-recreate backend-api backend-worker nginx $artifacts_service
fi

# Compose ps -q works on both versions and scopes inspection to this project.
attempt=0
while :; do
    containers=$(compose "$@" ps -q)
    ready=
    if [ -n "$containers" ]; then
        ready=$(podman inspect --type container --format '{{if and .State.Running (or (not .Config.Healthcheck) (eq .State.Health.Status "healthy"))}}{{index .Config.Labels "com.docker.compose.service"}}{{end}}' $containers)
    fi
    pending=
    for service in backend-api backend-worker nginx $artifacts_service; do
        if ! printf '%s\n' "$ready" | grep -Fxq "$service"; then
            pending="$pending $service"
        fi
    done
    if [ -z "$pending" ]; then
        break
    fi
    attempt=$((attempt + 1))
    if [ "$attempt" -ge 60 ]; then
        echo "Services did not become ready within 60 attempts:$pending" >&2
        exit 1
    fi
    sleep 1
done
