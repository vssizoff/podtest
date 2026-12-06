# Podtest: deployment

Схема:

- `app` — главный сервер, Fedora. Пользователь `admin`. Здесь Compose, artifact-control, Grader, сборка релиза и Ansible.
- `inv1..N` — invoker-серверы, CachyOS. Пользователь `admin` уже существует. Пользователей не создавать.
- Все команды выполняются с главного сервера. Invoker-серверы обслуживаются только через Ansible по SSH.
- Предполагается готовый SSH-доступ `admin@invoker` с главного сервера и `sudo` для `admin` на invoker.
- Invoker-серверы подключаются к loopback-портам главного сервера через SSH-туннели, которые ставит Ansible.
- Бинарники invoker собираются вне главного сервера: в GitHub Actions или на машине разработчика в контейнере CachyOS. У Fedora и CachyOS разные soname `liblua`, а версии gRPC могут отличаться, поэтому на главном сервере собирается только `backend`, а invoker получает готовые файлы.

## 0. Переменные

На главном сервере:

```sh
PUBLIC_URL=https://judge.example.org
RELEASE_DIR="$HOME/podtest-release"
PODTEST_SHA=REPLACE_WITH_PODTEST_SHA         # 40-символьный SHA Podtest
INVOKER_SHA=REPLACE_WITH_INVOKER_SHA         # 40-символьный SHA podtestInvoker
```

`RELEASE_DIR` можно вынести в `/srv/podtest-release`, если каталог заранее создан с правами `admin`.

## 1. Главный сервер (Fedora): пакеты и rootless Podman

```sh
sudo dnf install -y podman podman-compose openssl curl python3 ansible-core git golang openssh-clients fuse-overlayfs
```

`golang` нужен для сборки host-бинарника `backend`, который запускают artifact-control и Grader; Compose-образ backend собирается внутри контейнера по `deploy/backend.Dockerfile`. Бинарники invoker собираются вне главного сервера — в GitHub Actions или на машине разработчика (раздел 3); главный сервер получает только готовые файлы invoker.

```sh
sudo loginctl enable-linger admin
sudo mkdir -p /etc/systemd/system/user@.service.d
printf '[Service]\nDelegate=cpu memory pids\n' | sudo tee /etc/systemd/system/user@.service.d/delegate.conf
sudo systemctl daemon-reload

systemctl --user enable --now podman.socket
systemctl --user show-environment >/dev/null
podman info --format '{{.Host.Security.Rootless}}'   # true
podman version --format '{{.Server.APIVersion}}'
```

У `admin` должны быть subordinate UID/GID (`grep '^admin:' /etc/subuid /etc/subgid`); на Fedora они обычно создаются автоматически вместе с пользователем.

## 2. Главный сервер: ключ для SSH-туннелей

```sh
install -d -m 0700 ~/.ssh
test -f ~/.ssh/podtest-forward || ssh-keygen -t ed25519 -f ~/.ssh/podtest-forward -N ''

opts='restrict,port-forwarding,command="/bin/false",permitopen="127.0.0.1:14222",permitopen="127.0.0.1:17443",permitopen="127.0.0.1:19000"'
grep -qF "$(cat ~/.ssh/podtest-forward.pub)" ~/.ssh/authorized_keys 2>/dev/null || \
  (printf '%s ' "$opts"; cat ~/.ssh/podtest-forward.pub) >> ~/.ssh/authorized_keys
chmod 600 ~/.ssh/authorized_keys
```

Ключ разрешает только TCP-forwarding на три loopback-порта и не даёт shell. На главном сервере в `sshd_config` должен быть разрешён TCP-forwarding (`AllowTcpForwarding yes`, значение по умолчанию; для строгого запрета обратного forwarding — `AllowTcpForwarding local`). Для нескольких invoker-серверов лучше выпустить отдельные ключи и ограничить каждый `from=`/`permitopen=`, но пример использует один служебный ключ. Как устроен туннель — ниже.

### Как устроен SSH-туннель

Туннель инициирует invoker: SSH-клиент на invoker подключается к `admin@app.example.org:22`, а `ssh -L` открывает порты на стороне invoker и передаёт соединения в loopback главного сервера.

```text
invoker (CachyOS)                                   app (Fedora)
┌──────────────────────────────┐                    ┌────────────────────────────────────┐
│ podtest-invoker              │                    │ sshd :22                           │
│                              │                    │                                    │
│ 127.0.0.1:14222 ─────────────┼── SSH-туннель ────▶│ 127.0.0.1:14222 ─▶ nats:4222       │
│ 127.0.0.1:17443 ─────────────┼── SSH-туннель ────▶│ 127.0.0.1:17443 ─▶ artifact-control│
│ 127.0.0.1:19000 ─────────────┼── SSH-туннель ────▶│ 127.0.0.1:19000 ─▶ minio:9000      │
└──────────────────────────────┘                    └────────────────────────────────────┘
```

| На invoker | Куда на app | Сервис | Что внутри |
|---|---|---|---|
| `127.0.0.1:14222` | `127.0.0.1:14222` | NATS | обычный NATS; на app это loopback-порт контейнера `nats:4222` |
| `127.0.0.1:17443` | `127.0.0.1:17443` | artifact-control | gRPC + mTLS; host-процесс `backend invoker-artifacts` |
| `127.0.0.1:19000` | `127.0.0.1:19000` | MinIO S3 | HTTPS; loopback-порт контейнера `minio:9000` |

Поэтому в `invoker.env` указаны локальные адреса:

```dotenv
PODTEST_NATS_URL=nats://127.0.0.1:14222
PODTEST_CONTROL_ENDPOINT=127.0.0.1:17443
PODTEST_ARTIFACT_ORIGIN=https://127.0.0.1:19000
```

Invoker обращается к `127.0.0.1`, а SSH перенаправляет соединения на главный сервер. Формат `-L`:

```text
-L <bind-адрес на invoker>:<порт на invoker>:<адрес, к которому подключается app>:<порт на app>
```

Например, `-L 127.0.0.1:14222:127.0.0.1:14222` означает: слушать `127.0.0.1:14222` на invoker и подключиться к `127.0.0.1:14222` уже на app. Одна SSH-сессия обслуживает все три `-L`; `-N` отключает удалённую команду и оставляет только туннель. В `-L` используйте тот же литерал `127.0.0.1`, что и в `permitopen`, иначе sshd может не сопоставить разрешение.

`permitopen` в `authorized_keys` ограничивает именно удалённую часть `-L`: с ключом можно попасть только на эти три loopback-порта app. PostgreSQL `15432` и произвольные адреса недоступны. `restrict` запрещает shell, pty и остальные возможности, `port-forwarding` оставляет только TCP-forwarding, `command="/bin/false"` не даёт выполнить команду. Приватный ключ лежит на invoker, публичная часть — в `authorized_keys` пользователя `admin` на app.

На app порты `14222`, `17443`, `19000` слушают только `127.0.0.1`; снаружи они закрыты. `17443` дополнительно защищён mTLS, `19000` — TLS, а `14222` (NATS без TLS) защищён только SSH-туннелем. PostgreSQL `15432` намеренно не прокидывается.

Юнит `podtest-tunnel.service` и порядок его запуска описаны в разделе 11. `After=podtest-tunnel.service` у invoker задаёт только порядок, но не готовность портов, поэтому invoker перезапускается при неудачном старте, а Ansible при deploy ждёт открытия портов. На одноузловом стенде, где invoker и app на одном хосте, туннель не нужен и будет конфликтовать с уже занятыми loopback-портами.

## 3. Главный сервер: сборка backend и загрузка invoker

`backend` собирается на главном сервере из checkout Podtest. Бинарники invoker собираются вне главного сервера — в GitHub Actions или на машине разработчика — и копируются на главный сервер готовыми. На главном сервере нужен checkout Podtest для Compose-файлов, systemd-юнитов и Ansible:

```sh
test -d ~/podtest || git clone <podtest-repo> ~/podtest
mkdir -p "$RELEASE_DIR"

cd ~/podtest
git fetch --all
git checkout "$PODTEST_SHA"
```

### 3.1. Backend

Соберите `backend` на главном сервере:

```sh
cd ~/podtest
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go build -trimpath -o "$RELEASE_DIR/backend" ./cmd/backend
```

### 3.2. Invoker

Invoker должен быть собран на CachyOS/Arch-библиотеках (важен soname `liblua.so.5.5`). Готовые бинарники собирает workflow `Build release binaries` в репозитории `podtestInvoker`. Артефакт называется `podtest-invoker-$INVOKER_SHA` и содержит `podtest-invoker`, `podtest-lua-runner`, `lua-libraries.txt`, `build-info.txt` и `SHA256SUMS`.

Скачать артефакт можно на главном сервере через `gh`:

```sh
INVOKER_RELEASE=$(mktemp -d)
gh run list --repo vssizoff/podtestInvoker --workflow build-release.yml --commit "$INVOKER_SHA"
gh run download --repo vssizoff/podtestInvoker RUN_ID \
  --name "podtest-invoker-$INVOKER_SHA" --dir "$INVOKER_RELEASE"
cp "$INVOKER_RELEASE"/* "$RELEASE_DIR/"
```

Либо скачайте zip артефакта со страницы Actions на машине разработчика, распакуйте его в `./invoker-release` и скопируйте на главный сервер:

```sh
APP=admin@app.example.org
RELEASE_DIR_ON_APP=/home/admin/podtest-release
scp ./invoker-release/* "$APP:$RELEASE_DIR_ON_APP/"
```

Для локальной сборки на машине разработчика с rootless Podman или Docker:

```sh
git clone <invoker-repo> ~/podtestInvoker-build
cd ~/podtestInvoker-build
git fetch --all
git checkout "$INVOKER_SHA"
deploy/build-release.sh "$PWD/dist"
scp "$PWD/dist"/* "$APP:$RELEASE_DIR_ON_APP/"
```

На CachyOS/Arch с установленными libcurl, gRPC C, protobuf-c и Lua 5.5 можно собирать нативно:

```sh
PODTEST_BUILD_NATIVE=1 deploy/build-release.sh "$PWD/dist"
```

По умолчанию скрипт собирает `ReleaseSafe` с artifact-control, Standard worker и Lua runner. `PODTEST_BUILD_TESTS=1` включает `zig build test`, `PODTEST_LUA_RUNNER=0` отключает Lua runner. Полный список переменных описан в начале `deploy/build-release.sh`.

На главном сервере проверьте артефакты:

```sh
cd "$RELEASE_DIR"
sha256sum -c SHA256SUMS
test "$(sed -n 's/^commit=//p' build-info.txt)" = "$INVOKER_SHA"
sha256sum backend podtest-invoker
test ! -f podtest-lua-runner || sha256sum podtest-lua-runner
test ! -f lua-libraries.txt || cat lua-libraries.txt
```

`lua-libraries.txt` содержит пути CachyOS (`/usr/lib/liblua.so.5.5`, `/usr/lib/libc.so.6`, `/usr/lib64/ld-linux-x86-64.so.2` и т. п.). Эти же пути должны быть в `PODTEST_LUA_LIBRARIES` на invoker. Если обновление invoker изменило soname `grpc`, `protobuf-c` или `lua`, пересоберите артефакт тем же workflow или скриптом и повторите deploy; проверка после deploy — через Ansible: `ldd ~/.local/bin/podtest-invoker` и `ldd ~/.local/bin/podtest-lua-runner`.

## 4. Главный сервер: сертификаты

```sh
cd ~/podtest
umask 077
mkdir -p pki && cd pki

openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -noenc -days 3650 \
  -subj '/CN=Podtest CA' -addext 'basicConstraints=critical,CA:TRUE' \
  -addext 'keyUsage=critical,keyCertSign,cRLSign' -keyout ca.key -out ca.crt

issue() {
  name=$1; cn=$2; ext=$3
  openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -noenc \
    -subj "/CN=$cn" -keyout "$name.key" -out "$name.csr"
  printf '%s\n' 'basicConstraints=critical,CA:FALSE' \
    'keyUsage=critical,digitalSignature' "$ext" > "$name.ext"
  openssl x509 -req -in "$name.csr" -CA ca.crt -CAkey ca.key \
    -set_serial "0x$(openssl rand -hex 16)" -days 365 -extfile "$name.ext" -out "$name.crt"
  rm -f "$name.csr" "$name.ext"
}

issue backend 127.0.0.1 $'extendedKeyUsage=serverAuth\nsubjectAltName=IP:127.0.0.1'
issue minio minio $'extendedKeyUsage=serverAuth\nsubjectAltName=DNS:minio,IP:127.0.0.1'

INV1_STANDARD_UUID=$(cat /proc/sys/kernel/random/uuid)
INV2_STANDARD_UUID=$(cat /proc/sys/kernel/random/uuid)
INV2_LUA_UUID=$(cat /proc/sys/kernel/random/uuid)
issue inv1-standard-client "$INV1_STANDARD_UUID" 'extendedKeyUsage=clientAuth'
issue inv2-standard-client "$INV2_STANDARD_UUID" 'extendedKeyUsage=clientAuth'
issue inv2-lua-client "$INV2_LUA_UUID" 'extendedKeyUsage=clientAuth'
printf 'inv1-standard %s\ninv2-standard %s\ninv2-lua %s\n' \
  "$INV1_STANDARD_UUID" "$INV2_STANDARD_UUID" "$INV2_LUA_UUID"

cd ~/podtest
```

Раскладка на главном сервере:

```sh
install -d -m 0700 ~/.config/podtest ~/.config/podtest/minio
install -m 0600 pki/ca.crt ~/.config/podtest/ca.crt
install -m 0600 pki/backend.crt ~/.config/podtest/backend.crt
install -m 0600 pki/backend.key ~/.config/podtest/backend.key
install -m 0600 pki/minio.crt ~/.config/podtest/minio/public.crt
install -m 0600 pki/minio.key ~/.config/podtest/minio/private.key

install -d -m 0700 deploy/ansible/site/inv1.example.org/standard
install -m 0600 pki/inv1-standard-client.crt deploy/ansible/site/inv1.example.org/standard/client.crt
install -m 0600 pki/inv1-standard-client.key deploy/ansible/site/inv1.example.org/standard/client.key
install -m 0600 pki/ca.crt deploy/ansible/site/inv1.example.org/standard/control-ca.crt
install -m 0600 pki/ca.crt deploy/ansible/site/inv1.example.org/standard/s3-ca.crt

install -d -m 0700 deploy/ansible/site/inv2.example.org/standard
install -m 0600 pki/inv2-standard-client.crt deploy/ansible/site/inv2.example.org/standard/client.crt
install -m 0600 pki/inv2-standard-client.key deploy/ansible/site/inv2.example.org/standard/client.key
install -m 0600 pki/ca.crt deploy/ansible/site/inv2.example.org/standard/control-ca.crt
install -m 0600 pki/ca.crt deploy/ansible/site/inv2.example.org/standard/s3-ca.crt

install -d -m 0700 deploy/ansible/site/inv2.example.org/lua
install -m 0600 pki/inv2-lua-client.crt deploy/ansible/site/inv2.example.org/lua/client.crt
install -m 0600 pki/inv2-lua-client.key deploy/ansible/site/inv2.example.org/lua/client.key
install -m 0600 pki/ca.crt deploy/ansible/site/inv2.example.org/lua/control-ca.crt
install -m 0600 pki/ca.crt deploy/ansible/site/inv2.example.org/lua/s3-ca.crt
```

Каждый запущенный процесс получает свой UUID и клиентский сертификат. Если на одном узле работают и Standard, и Lua, это два разных `invoker_id`.

## 5. Главный сервер: конфиги app

`~/.config/podtest/stack.env`:

```dotenv
APP_ENV=production
HTTP_BIND=127.0.0.1:8088
PUBLIC_URL=https://judge.example.org
OIDC_ISSUER_URL=https://login.example.org/realms/example
OIDC_CLIENT_ID=podtest
OIDC_CLIENT_SECRET=REPLACE
POSTGRES_USER=podtest
POSTGRES_DB=podtest
POSTGRES_PASSWORD=REPLACE
DATABASE_URL=postgres://podtest:REPLACE_URL_ENCODED@postgres:5432/podtest?sslmode=disable
S3_BUCKET=podtest
S3_ACCESS_KEY=REPLACE
S3_SECRET_KEY=REPLACE
JUDGING_NO_INVOKER=false
JUDGING_ENABLE_LUA=true
```

Callback в OIDC: `${PUBLIC_URL}/auth/callback`. Пароль в `DATABASE_URL` должен совпадать с `POSTGRES_PASSWORD` и быть URL-encoded. `JUDGING_ENABLE_LUA=false`, если Lua не используется.

`~/.config/podtest/artifacts.env`:

```dotenv
DATABASE_URL=postgres://podtest:REPLACE_URL_ENCODED@127.0.0.1:15432/podtest?sslmode=disable
S3_URL=https://127.0.0.1:19000
S3_BUCKET=podtest
S3_ACCESS_KEY=REPLACE
S3_SECRET_KEY=REPLACE
SSL_CERT_FILE=/home/admin/.config/podtest/ca.crt
INVOKER_ARTIFACTS_ADDR=127.0.0.1:17443
INVOKER_TLS_CERT=/home/admin/.config/podtest/backend.crt
INVOKER_TLS_KEY=/home/admin/.config/podtest/backend.key
INVOKER_CLIENT_CA=/home/admin/.config/podtest/ca.crt
```

`~/.config/podtest/grader.env` — только если нужен Grader:

```dotenv
DATABASE_URL=postgres://podtest:REPLACE_URL_ENCODED@127.0.0.1:15432/podtest?sslmode=disable
S3_URL=https://127.0.0.1:19000
S3_BUCKET=podtest
S3_ACCESS_KEY=REPLACE
S3_SECRET_KEY=REPLACE
SSL_CERT_FILE=/home/admin/.config/podtest/ca.crt
GRADER_IMAGE_ID=REPLACE
```

`GRADER_IMAGE_ID` — ID образа Grader, 64 hex без префикса `sha256:`, как у `PODTEST_STANDARD_*_IMAGE_ID`.

Права:

```sh
chmod 700 ~/.config/podtest ~/.config/podtest/minio
chmod 600 ~/.config/podtest/stack.env ~/.config/podtest/artifacts.env
test ! -f ~/.config/podtest/grader.env || chmod 600 ~/.config/podtest/grader.env
```

## 6. Главный сервер: запуск app

```sh
cd ~/podtest
git fetch --all
git checkout "$PODTEST_SHA"

umask 077
install -d -m 0700 ~/.local/bin ~/.config/systemd/user ~/.config/podtest/minio
install -m 0755 "$RELEASE_DIR/backend" ~/.local/bin/backend
install -m 0644 deploy/podtest-stack.service deploy/podtest-artifacts.service \
  deploy/podtest-grader.service ~/.config/systemd/user/

export PODTEST_DEV_DIR="$HOME/.config/podtest"
podman-compose --env-file "$PODTEST_DEV_DIR/stack.env" -p podtest \
  -f compose.yaml -f compose.dev-invoker.yaml build backend-api nginx

systemctl --user daemon-reload
systemctl --user enable --now podtest-stack.service
curl -fsS http://127.0.0.1:8088/api/v1/health/ready
curl --cacert "$PODTEST_DEV_DIR/ca.crt" -fsS https://127.0.0.1:19000/minio/health/ready
systemctl --user enable --now podtest-artifacts.service

# Только если настроен Grader:
# systemctl --user enable --now podman.socket podtest-grader.service
```

Внешний TLS-прокси уже настроен и в этот runbook не входит. Он должен принимать `https://judge.example.org` и проксировать на `127.0.0.1:8088` без буферизации SSE.

## 7. Главный сервер: образы invoker

Образы нужны на invoker-серверах. Для одного digest локальный image ID одинаков, поэтому его можно получить на главном сервере:

```sh
SH_IMAGE=docker.io/library/alpine@sha256:REPLACE
JS_IMAGE=docker.io/library/node@sha256:REPLACE

podman pull "$SH_IMAGE"
podman pull "$JS_IMAGE"
podman image inspect --format '{{.Id}}' "$SH_IMAGE"
podman image inspect --format '{{.Id}}' "$JS_IMAGE"
```

`podman image inspect --format '{{.Id}}'` печатает 64 hex без префикса `sha256:`. Именно это значение нужно в `PODTEST_STANDARD_SH_IMAGE_ID` и `PODTEST_STANDARD_JS_IMAGE_ID`. Если образы не закреплены digest, ID может отличаться на разных хостах — тогда получите ID на invoker-серверах через Ansible после того, как образы загружены (раздел 11):

```sh
ansible -i deploy/ansible/inventory.yml invokers -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) podman image inspect docker.io/library/alpine@sha256:REPLACE | jq -r ".[0].Id"'
```

## 8. Главный сервер: Ansible inventory

`deploy/ansible/inventory.yml`:

```yaml
all:
  vars:
    ansible_user: admin
    ansible_python_interpreter: /usr/bin/python3
    release_dir: /home/admin/podtest-release
    podtest_app_host: app.example.org
    podtest_app_port: 22
    podtest_app_user: admin
    invoker_images:
      - docker.io/library/alpine@sha256:REPLACE
      - docker.io/library/node@sha256:REPLACE
  children:
    invokers:
      children:
        invokers_standard:
          hosts:
            inv1.example.org:
              invoker_formats: [standard]
            inv2.example.org:
              invoker_formats: [standard, lua]
        invokers_lua:
          hosts:
            inv2.example.org:
```

`release_dir` должен указывать на тот же `$RELEASE_DIR`, где лежат `backend`, `podtest-invoker` и `podtest-lua-runner`.

## 9. Главный сервер: подготовка invoker через Ansible

`deploy/ansible/invokers-prep.yml`:

```yaml
---
- name: Prepare CachyOS invokers
  hosts: invokers
  gather_facts: false
  become: false
  serial: 1
  any_errors_fatal: true
  tasks:
    - name: Ensure Python is available for Ansible
      become: true
      ansible.builtin.raw: >-
        command -v python3 >/dev/null 2>&1 ||
        pacman -Sy --needed --noconfirm python

    - name: Gather facts
      ansible.builtin.setup:

    - name: Upgrade system
      become: true
      ansible.builtin.command:
        argv: [pacman, -Syu, --noconfirm]

    - name: Install runtime packages
      become: true
      ansible.builtin.command:
        argv:
          - pacman
          - -S
          - --needed
          - --noconfirm
          - podman
          - curl
          - ca-certificates
          - grpc
          - protobuf-c
          - lua
          - bubblewrap
          - fuse-overlayfs
          - openssh
          - python
          - jq

    - name: Create cgroup delegation directory
      become: true
      ansible.builtin.file:
        path: /etc/systemd/system/user@.service.d
        state: directory
        mode: '0755'

    - name: Configure cgroup delegation
      become: true
      ansible.builtin.copy:
        dest: /etc/systemd/system/user@.service.d/delegate.conf
        content: |
          [Service]
          Delegate=cpu memory pids
        mode: '0644'
      register: delegate

    - name: Reload systemd
      become: true
      ansible.builtin.systemd:
        daemon_reload: true
      when: delegate.changed

    - name: Enable linger for admin
      become: true
      ansible.builtin.command: "loginctl enable-linger {{ ansible_facts.user_id }}"
      changed_when: false

    - name: Wait for user manager
      ansible.builtin.wait_for:
        path: "/run/user/{{ ansible_facts.user_uid }}/bus"
        timeout: 60
      become: false

    - name: Enable Podman socket for admin
      become: false
      ansible.builtin.systemd_service:
        name: podman.socket
        scope: user
        enabled: true
        state: started
        daemon_reload: true
      environment:
        XDG_RUNTIME_DIR: "/run/user/{{ ansible_facts.user_uid }}"
        DBUS_SESSION_BUS_ADDRESS: "unix:path=/run/user/{{ ansible_facts.user_uid }}/bus"
```

`admin` должен иметь `sudo`; если sudo спрашивает пароль, запускайте playbook с `--ask-become-pass`. У `admin` на invoker также должны быть subordinate UID/GID. Проверьте через Ansible:

```sh
ansible -i deploy/ansible/inventory.yml invokers -m shell \
  -a 'grep "^$(id -un):" /etc/subuid /etc/subgid'
```

Если строк нет, добавьте диапазон в `/etc/subuid` и `/etc/subgid` через Ansible (`ansible.builtin.lineinfile`) до запуска playbook. Если при обновлении сменилось ядро или systemd, перезагрузите invoker и повторите проверку.

Запуск:

```sh
ansible-inventory -i deploy/ansible/inventory.yml --graph
ansible -i deploy/ansible/inventory.yml invokers -m ansible.builtin.raw -a true
ansible-playbook -i deploy/ansible/inventory.yml deploy/ansible/invokers-prep.yml \
  --syntax-check
ansible-playbook -i deploy/ansible/inventory.yml deploy/ansible/invokers-prep.yml \
  --ask-become-pass
```

## 10. Главный сервер: конфиги invoker в Ansible

Сначала выполните раздел 9: после него можно узнать API-версию Podman на invoker.

`deploy/ansible/site/<host>/<format>/invoker.json`:

```json
{
  "invoker_id": "REPLACE_WITH_UUID",
  "state_dir": "/home/admin/.config/podtest/standard/state",
  "podman_socket": "",
  "libpod_api_version": "REPLACE_WITH_PODMAN_API_VERSION",
  "max_active_runs": 1,
  "run_timeout_seconds": 300
}
```

Для `lua` замените `state_dir` на `/home/admin/.config/podtest/lua/state` и используйте UUID из `lua`-сертификата; для Standard — UUID из `standard`-сертификата. `invoker_id` должен совпадать с CN клиентского сертификата.

`deploy/ansible/site/<host>/<format>/invoker.env`:

```dotenv
PODTEST_NATS_URL=nats://127.0.0.1:14222
PODTEST_CONTROL_ENDPOINT=127.0.0.1:17443
PODTEST_CONTROL_CA=/home/admin/.config/podtest/standard/control-ca.crt
PODTEST_CONTROL_CERT=/home/admin/.config/podtest/standard/client.crt
PODTEST_CONTROL_KEY=/home/admin/.config/podtest/standard/client.key
PODTEST_ARTIFACT_ORIGIN=https://127.0.0.1:19000
PODTEST_ARTIFACT_CA=/home/admin/.config/podtest/standard/s3-ca.crt
PODTEST_STANDARD_SH_IMAGE_ID=REPLACE
PODTEST_STANDARD_JS_IMAGE_ID=REPLACE
```

Для `lua` замените пути на `lua/`, добавьте:

```dotenv
PODTEST_LUA_RUNNER=/home/admin/.local/bin/podtest-lua-runner
PODTEST_LUA_LIBRARIES=REPLACE_COLON_SEPARATED_ABSOLUTE_PATHS
```

Для Lua обязателен `PODTEST_STANDARD_SH_IMAGE_ID`; `PODTEST_STANDARD_JS_IMAGE_ID` можно не задавать. Дополнительно: `PODTEST_TESTLIB_IMAGE_ID`, `PODTEST_STANDARD_CPP23_IMAGE_ID`, `PODTEST_STANDARD_PYTHON314_IMAGE_ID`. Если используете эти образы, добавьте их digest в `invoker_images` и получите их ID так же, как в разделе 7.

Пути `/home/admin/...` рассчитаны на домашний каталог `/home/admin`. Если у `admin` другой `$HOME`, поправьте `state_dir`, пути в `invoker.env` и пути в `site/`.

`PODTEST_LUA_LIBRARIES` возьмите из `$RELEASE_DIR/lua-libraries.txt`, полученного в разделе 3. Проверить на самом invoker можно после первого deploy:

```sh
ansible -i deploy/ansible/inventory.yml invokers_lua -m shell \
  -a 'ldd ~/.local/bin/podtest-lua-runner | grep -oE "/[^ ]+" | paste -sd:'
```

`libpod_api_version` получите с invoker-серверов (в JSON-выводе возьмите `Server.APIVersion`):

```sh
ansible -i deploy/ansible/inventory.yml invokers -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) podman version --format json'
```

Если версии Podman на invoker-серверах разные, используйте для каждого хоста своё значение.

## 11. Главный сервер: развёртывание invoker через Ansible

`deploy/ansible/invokers-deploy.yml`:

```yaml
---
- name: Deploy Podtest Invokers
  hosts: invokers
  gather_facts: true
  serial: 1
  any_errors_fatal: true
  become: false
  vars:
    home: "{{ ansible_facts.env.HOME }}"
    cfg: "{{ home }}/.config/podtest"
    site: "{{ playbook_dir }}/site"
    tunnel_key_src: "{{ lookup('env', 'HOME') }}/.ssh/podtest-forward"
  environment:
    XDG_RUNTIME_DIR: "/run/user/{{ ansible_facts.user_uid }}"
    DBUS_SESSION_BUS_ADDRESS: "unix:path=/run/user/{{ ansible_facts.user_uid }}/bus"
  tasks:
    - name: Create base directories
      ansible.builtin.file:
        path: "{{ item }}"
        state: directory
        mode: '0700'
      loop:
        - "{{ home }}/.local/bin"
        - "{{ home }}/.config/systemd/user"
        - "{{ home }}/.config/systemd/user/podtest-execution@.service.d"
        - "{{ home }}/.ssh"
        - "{{ cfg }}"

    - name: Create format directories
      ansible.builtin.file:
        path: "{{ cfg }}/{{ item }}"
        state: directory
        mode: '0700'
      loop: "{{ invoker_formats }}"

    - name: Create state directories
      ansible.builtin.file:
        path: "{{ cfg }}/{{ item }}/state"
        state: directory
        mode: '0700'
      loop: "{{ invoker_formats }}"

    - name: Install binaries
      ansible.builtin.copy:
        src: "{{ release_dir }}/{{ item }}"
        dest: "{{ home }}/.local/bin/{{ item }}"
        mode: '0755'
      loop: "{{ ['podtest-invoker'] + (['podtest-lua-runner'] if 'lua' in invoker_formats else []) }}"

    - name: Install Invoker unit
      ansible.builtin.copy:
        src: "{{ playbook_dir }}/../podtest-execution@.service"
        dest: "{{ home }}/.config/systemd/user/podtest-execution@.service"
        mode: '0644'

    - name: Install tunnel dependency
      ansible.builtin.copy:
        dest: "{{ home }}/.config/systemd/user/podtest-execution@.service.d/tunnel.conf"
        content: |
          [Unit]
          Wants=podtest-tunnel.service
          After=podtest-tunnel.service
        mode: '0644'

    - name: Install tunnel key
      ansible.builtin.copy:
        src: "{{ tunnel_key_src }}"
        dest: "{{ home }}/.ssh/podtest-forward"
        mode: '0600'

    - name: Install tunnel unit
      ansible.builtin.copy:
        dest: "{{ home }}/.config/systemd/user/podtest-tunnel.service"
        mode: '0644'
        content: |
          [Unit]
          Description=Podtest tunnel to app
          StartLimitIntervalSec=0

          [Service]
          ExecStart=/usr/bin/ssh -NT -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -i %h/.ssh/podtest-forward -p {{ podtest_app_port }} -L 127.0.0.1:14222:127.0.0.1:14222 -L 127.0.0.1:17443:127.0.0.1:17443 -L 127.0.0.1:19000:127.0.0.1:19000 {{ podtest_app_user }}@{{ podtest_app_host }}
          Restart=always
          RestartSec=5

          [Install]
          WantedBy=default.target

    - name: Stop Invokers before config update
      ansible.builtin.systemd_service:
        name: "podtest-execution@{{ item }}.service"
        scope: user
        state: stopped
        daemon_reload: true
      loop: "{{ invoker_formats }}"

    - name: Install configs
      ansible.builtin.copy:
        src: "{{ site }}/{{ inventory_hostname }}/{{ item.0 }}/{{ item.1 }}"
        dest: "{{ cfg }}/{{ item.0 }}/{{ item.1 }}"
        mode: '0600'
      loop: "{{ invoker_formats | product(['invoker.json', 'invoker.env', 'client.crt', 'client.key', 'control-ca.crt', 's3-ca.crt']) | list }}"
      no_log: true

    - name: Pull images
      ansible.builtin.command:
        argv: [podman, pull, --policy=missing, "{{ item }}"]
      loop: "{{ invoker_images }}"

    - name: Enable Podman socket
      ansible.builtin.systemd_service:
        name: podman.socket
        scope: user
        enabled: true
        state: started
        daemon_reload: true

    - name: Wait for Podman socket
      ansible.builtin.wait_for:
        path: "/run/user/{{ ansible_facts.user_uid }}/podman/podman.sock"
        timeout: 30
      changed_when: false

    - name: Wait for Podman API
      ansible.builtin.command:
        argv: [podman, ps]
      register: podman_ready
      until: podman_ready.rc == 0
      retries: 10
      delay: 2
      changed_when: false

    - name: Enable tunnel
      ansible.builtin.systemd_service:
        name: podtest-tunnel.service
        scope: user
        enabled: true
        state: restarted
        daemon_reload: true

    - name: Wait for tunnel ports
      ansible.builtin.wait_for:
        host: 127.0.0.1
        port: "{{ item }}"
        timeout: 20
      loop: [14222, 17443, 19000]
      changed_when: false

    - name: Preflight
      ansible.builtin.command:
        argv: ["{{ home }}/.local/bin/podtest-invoker", check, "{{ cfg }}/{{ item }}/invoker.json"]
      loop: "{{ invoker_formats }}"
      changed_when: false

    - name: Start Invokers
      ansible.builtin.systemd_service:
        name: "podtest-execution@{{ item }}.service"
        scope: user
        enabled: true
        state: started
        daemon_reload: true
      loop: "{{ invoker_formats }}"
```

Запуск:

```sh
ansible-playbook -i deploy/ansible/inventory.yml deploy/ansible/invokers-deploy.yml \
  --syntax-check
ansible-playbook -i deploy/ansible/inventory.yml deploy/ansible/invokers-deploy.yml \
  -e release_dir="$RELEASE_DIR"
```

При загрузке invoker может стартовать раньше, чем SSH-туннель поднимет порты. `Restart=on-failure` перезапустит его через 5 секунд; при deploy Ansible ждёт открытия портов до запуска.

## 12. Проверка

```sh
curl -fsS "$PUBLIC_URL/api/v1/health/ready"
curl --cacert ~/.config/podtest/ca.crt -fsS https://127.0.0.1:19000/minio/health/ready
systemctl --user status podtest-stack podtest-artifacts
journalctl --user -u podtest-artifacts -n 100 --no-pager

ansible -i deploy/ansible/inventory.yml invokers -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user is-active podtest-tunnel.service'
ansible -i deploy/ansible/inventory.yml invokers -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user is-active podtest-execution@standard.service'
ansible -i deploy/ansible/inventory.yml invokers_lua -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user is-active podtest-execution@lua.service'
```

В **Admin → Invokers** должны появиться свежие регистрации `standard` и `lua`.

Если Lua-юнит не активен, посмотрите журнал через Ansible:

```sh
ansible -i deploy/ansible/inventory.yml invokers_lua -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) journalctl --user -u podtest-execution@lua -n 100 --no-pager'
```

Чаще всего причина — неверные пути в `PODTEST_LUA_LIBRARIES` или отсутствующий `PODTEST_LUA_RUNNER`.

## 13. Обновление

1. Сохранить старый релиз и получить новый:

```sh
OLD_RELEASE_DIR="$RELEASE_DIR"
RELEASE_DIR="$HOME/podtest-release-$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$RELEASE_DIR"
```

Далее выполнить раздел 3 с новыми `PODTEST_SHA` и `INVOKER_SHA`: собрать `backend` на главном сервере и получить готовые бинарники invoker. При изменении конфигов обновить файлы в `deploy/ansible/site/<host>/<format>/`. Запомните `$OLD_RELEASE_DIR`: он понадобится для отката.

2. Обновить пакеты и runtime на invoker-серверах (раздел 9):

```sh
ansible-playbook -i deploy/ansible/inventory.yml deploy/ansible/invokers-prep.yml \
  --ask-become-pass
```

Если обновилось ядро или systemd, перезагрузите invoker и дождитесь SSH. Если `podman` обновился и `Server.APIVersion` изменился, обновите `libpod_api_version` в `invoker.json` перед шагом 6. Если обновились `grpc`, `protobuf-c` или `lua` и изменился soname, пересоберите invoker по разделу 3.

3. Остановить invoker-серверы через Ansible:

```sh
ansible -i deploy/ansible/inventory.yml invokers_standard -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user stop podtest-execution@standard.service'
ansible -i deploy/ansible/inventory.yml invokers_lua -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user stop podtest-execution@lua.service'
```

4. Остановить app и сохранить состояние:

```sh
systemctl --user stop podtest-grader.service podtest-artifacts.service
systemctl --user stop podtest-stack.service

umask 077
backup="$HOME/podtest-backup-$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -m 0700 "$backup"
for name in postgres minio nats fga-data fga-config; do
  volume="podtest_$name"
  mount=$(podman volume inspect --format '{{.Mountpoint}}' "$volume") || exit 1
  podman unshare stat -c '%u:%g %a' "$mount" > "$backup/$name.owner" || exit 1
  podman volume export "$volume" -o "$backup/$name.tar" || exit 1
done
(cd "$backup" && sha256sum *.tar *.owner > SHA256SUMS)
```

Состояние invoker-серверов:

```sh
ansible -i deploy/ansible/inventory.yml invokers -m shell \
  -a 'umask 077; tar -C "$HOME/.config/podtest" -czf "$HOME/podtest-invoker-$(date -u +%Y%m%dT%H%M%SZ).tgz" .'
```

Архивы с ключами хранить зашифрованно вне серверов.

5. Обновить app:

```sh
cd ~/podtest
git fetch --all
git checkout "$PODTEST_SHA"
install -m 0755 "$RELEASE_DIR/backend" ~/.local/bin/backend
install -m 0644 deploy/podtest-stack.service deploy/podtest-artifacts.service \
  deploy/podtest-grader.service ~/.config/systemd/user/
export PODTEST_DEV_DIR="$HOME/.config/podtest"
podman-compose --env-file "$PODTEST_DEV_DIR/stack.env" -p podtest \
  -f compose.yaml -f compose.dev-invoker.yaml build backend-api nginx
systemctl --user daemon-reload
systemctl --user start podtest-stack.service
curl -fsS http://127.0.0.1:8088/api/v1/health/ready
curl --cacert "$PODTEST_DEV_DIR/ca.crt" -fsS https://127.0.0.1:19000/minio/health/ready
systemctl --user start podtest-artifacts.service
# systemctl --user start podtest-grader.service
```

6. Обновить invoker-серверы через Ansible:

```sh
ansible-playbook -i deploy/ansible/inventory.yml deploy/ansible/invokers-deploy.yml \
  -e release_dir="$RELEASE_DIR"
```

7. Проверить по разделу 12 и отправить тестовую посылку Standard/Lua.

### Откат

Если схема БД совместима со старым кодом — вернуть старые бинарники и образы:

```sh
ansible -i deploy/ansible/inventory.yml invokers_standard -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user stop podtest-execution@standard.service'
ansible -i deploy/ansible/inventory.yml invokers_lua -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user stop podtest-execution@lua.service'
systemctl --user stop podtest-artifacts.service podtest-grader.service podtest-stack.service

cd ~/podtest
OLD_RELEASE_DIR=REPLACE_WITH_OLD_RELEASE_DIR
OLD_PODTEST_SHA=REPLACE_WITH_OLD_PODTEST_SHA
git checkout "$OLD_PODTEST_SHA"
install -m 0755 "$OLD_RELEASE_DIR/backend" ~/.local/bin/backend
install -m 0644 deploy/podtest-stack.service deploy/podtest-artifacts.service \
  deploy/podtest-grader.service ~/.config/systemd/user/
export PODTEST_DEV_DIR="$HOME/.config/podtest"
podman-compose --env-file "$PODTEST_DEV_DIR/stack.env" -p podtest \
  -f compose.yaml -f compose.dev-invoker.yaml build backend-api nginx
systemctl --user daemon-reload
systemctl --user start podtest-stack.service
systemctl --user start podtest-artifacts.service
# systemctl --user start podtest-grader.service

ansible-playbook -i deploy/ansible/inventory.yml deploy/ansible/invokers-deploy.yml \
  -e release_dir="$OLD_RELEASE_DIR"
```

Для полного отката вернуть и `deploy/ansible/site/` со старыми конфигами. Если новый invoker изменил формат `state`, восстановите архив состояния invoker перед запуском старого релиза.

Если схема БД несовместима — восстановить тома из `$backup` в новые пустые тома, затем запустить старый релиз. Перед импортом проверьте `sha256sum -c SHA256SUMS`; подробная процедура физического восстановления с проверкой владельцев и режимов — в `deploy/DEPLOYMENT.md`. Не запускать одновременно старые и новые invoker с одним UUID. Не использовать `down -v`, `volume prune` и удаление рабочего каталога вместо остановки.

## 14. Ограничения и безопасность

- NATS в текущем Compose не использует TLS и аутентификацию. Не выставляйте `14222` в публичную сеть; доступ только через SSH-туннель.
- Не открывайте PostgreSQL (`15432`) для invoker-серверов. Invoker не нужен доступ к БД.
- Invoker работает от `admin` rootless, без root и без проброса Podman socket в backend.
- `invoker_id` должен совпадать с CN клиентского сертификата. Не запускайте два процесса с одним UUID и не меняйте `state_dir` при обычном обновлении.
- `deploy/ansible/site/` содержит ключи и env. Используйте Ansible Vault, права `0600` и шифрованные резервные копии.
- Для production лучше выпускать отдельный туннельный ключ на каждый invoker и ограничивать `from=`; общий ключ из примера проще, но менее изолирован.
- Перед обновлением проверяйте совместимость схемы БД и версии `proto/` между backend и invoker.
