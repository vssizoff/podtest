#!/usr/bin/env bash
set -euo pipefail
umask 077

target=${PODTEST_DEV_DIR:-${XDG_CONFIG_HOME:-$HOME/.config}/podtest-dev}
mkdir -m 0700 -p "$target" "$target/minio" "$target/state"
target=$(realpath "$target")
config=$target/invoker.json
if [[ -e $config ]]; then
    python3 - "$config" <<'PY'
import json
from pathlib import Path
import subprocess
import sys
from tempfile import NamedTemporaryFile

path = Path(sys.argv[1]).resolve()
config = json.loads(path.read_text())
version = subprocess.check_output([
    'podman', '--remote', '--url', 'unix://' + config['podman_socket'],
    'version', '--format', '{{.Server.APIVersion}}',
], text=True).strip()
if not version or version == '<no value>':
    raise SystemExit('Podman did not report a server API version')
previous = config.get('libpod_api_version')
if previous != version:
    config['libpod_api_version'] = version
    with NamedTemporaryFile(mode='w', dir=path.parent, delete=False) as output:
        temporary = Path(output.name)
        try:
            json.dump(config, output, indent=2)
            output.write('\n')
            output.close()
            temporary.replace(path)
        finally:
            temporary.unlink(missing_ok=True)
    print(f'Updated libpod_api_version from {previous} to {version} in {path}')
else:
    print(f'Existing configuration at {path.parent} (Libpod API {version})')
PY
    exit 0
fi
socket=${XDG_RUNTIME_DIR:?}/podman/podman.sock
version=$(podman --remote --url "unix://$socket" version --format '{{.Server.APIVersion}}')
if [[ -z $version || $version == '<no value>' ]]; then
    echo 'Podman did not report a server API version' >&2
    exit 1
fi
invoker_id=$(cat /proc/sys/kernel/random/uuid)
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -noenc -days 365 \
    -subj '/CN=Podtest local dev CA' -addext 'basicConstraints=critical,CA:TRUE' \
    -addext 'keyUsage=critical,keyCertSign,cRLSign' -keyout "$target/ca.key" -out "$target/ca.crt"
issue() {
    local basename=$1 common_name=$2 extension=$3
    openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -noenc -subj "/CN=$common_name" \
        -keyout "$target/$basename.key" -out "$target/$basename.csr"
    openssl x509 -req -in "$target/$basename.csr" -CA "$target/ca.crt" -CAkey "$target/ca.key" \
        -CAcreateserial -days 365 -out "$target/$basename.crt" \
        -extfile <(printf '%s\n' 'basicConstraints=critical,CA:FALSE' "$extension")
    rm -- "$target/$basename.csr"
}
issue backend 127.0.0.1 $'extendedKeyUsage=serverAuth\nsubjectAltName=IP:127.0.0.1'
issue invoker "$invoker_id" 'extendedKeyUsage=clientAuth'
issue minio/private minio $'extendedKeyUsage=serverAuth\nsubjectAltName=DNS:minio,IP:127.0.0.1'
mv -- "$target/minio/private.crt" "$target/minio/public.crt"

python3 - "$target" "$invoker_id" "$socket" "$version" <<'PY'
import json
from pathlib import Path
import sys

target, invoker, socket, version = sys.argv[1:]
Path(target, 'invoker.json').write_text(json.dumps(dict(
    invoker_id=invoker, state_dir=str(Path(target, 'state')), podman_socket=socket,
    max_active_runs=1, libpod_api_version=version,
), indent=2) + '\n')
PY
printf 'Configuration at %s\n' "$target"
