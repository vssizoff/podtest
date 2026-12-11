# Podtest: deployment

Схема:

- `app` — главный сервер, Fedora. Пользователь `admin`. Здесь Compose, artifact-control, Grader, сборка релиза и Ansible.
- `inv1..N` — invoker-серверы, CachyOS. Пользователь `admin` уже существует. Пользователей не создавать.
- Все команды выполняются с главного сервера. Invoker-серверы обслуживаются только через Ansible по SSH.
- Inventory уже настроен. Главный сервер подключается по SSH к invoker под существующим `admin`, у которого есть `sudo`.
- Invoker-серверы подключаются к loopback-портам главного сервера через SSH-туннели, которые ставит Ansible.
- Бинарники invoker собираются вне главного сервера: в GitHub Actions или на машине разработчика в контейнере CachyOS. У Fedora и CachyOS разные soname `liblua`, а версии gRPC могут отличаться, поэтому на главном сервере собирается только `backend`, а invoker получает готовые файлы.

## 1. Подготовка главного сервера и сборка

Выполняйте команды в Bash под `admin` на главном сервере. Задайте параметры релиза:

```sh
PODTEST_REPO=git@github.com:vssizoff/podtest.git
PUBLIC_URL=https://judge.example.org
export PODTEST_DEV_DIR="$HOME/.config/podtest"
INVENTORY="$HOME/podtest/deploy/ansible/inventory.yml"
RELEASE_DIR="$HOME/podtest-release"
PODTEST_SHA=REPLACE_WITH_PODTEST_SHA         # 40-символьный SHA Podtest
INVOKER_SHA=REPLACE_WITH_INVOKER_SHA         # 40-символьный SHA podtestInvoker
```

`RELEASE_DIR` можно вынести в `/srv/podtest-release`, если каталог заранее создан с правами `admin`.

### 1.1. Пакеты и rootless Podman

```sh
sudo dnf install -y podman podman-compose openssl curl python3 ansible-core git golang openssh-clients fuse-overlayfs gh
```

`golang` нужен для сборки host-бинарника `backend` для Grader. Compose-образ backend, из которого запускается `podtest-artifacts`, собирается внутри контейнера по `deploy/backend.Dockerfile`. `gh` нужен для скачивания артефакта из GitHub Actions.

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

### 1.2. Checkout

`backend` собирается на главном сервере из checkout Podtest. Бинарники invoker собираются вне главного сервера — в GitHub Actions или на машине разработчика — и копируются на главный сервер готовыми. На главном сервере нужен checkout Podtest для Compose-файлов, systemd-юнитов и Ansible:

```sh
test -d ~/podtest/.git || git clone "$PODTEST_REPO" ~/podtest
mkdir -p "$RELEASE_DIR"

cd ~/podtest
git fetch --all
git checkout "$PODTEST_SHA"
```

### 1.3. Backend и образы Compose

Соберите `backend` и образы Compose на главном сервере. Для сборки достаточно базового Compose-файла. Образ `backend-api` использует также сервис `podtest-artifacts`, а имя проекта `podtest` задаёт локальный тег образа Nginx.

```sh
cd ~/podtest
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go build -trimpath -o "$RELEASE_DIR/backend" ./cmd/backend
podman-compose --env-file /dev/null -p podtest -f compose.yaml build backend-api nginx
```

### 1.4. Бинарники invoker

Invoker должен быть собран на CachyOS/Arch-библиотеках (важен soname `liblua.so.5.5`). Готовые бинарники собирает workflow `Build release binaries` в репозитории `podtestInvoker`. Артефакт называется `podtest-invoker-$INVOKER_SHA` и содержит `podtest-invoker`, `podtest-lua-runner`, `lua-libraries.txt`, `build-info.txt` и `SHA256SUMS`.

Скачать артефакт можно на главном сервере через `gh`:

```sh
INVOKER_RELEASE=$(mktemp -d)
gh run list --repo vssizoff/podtestInvoker --workflow build-release.yml --commit "$INVOKER_SHA"
gh run download --repo vssizoff/podtestInvoker REPLACE_WITH_RUN_ID \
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
git clone https://github.com/vssizoff/podtestInvoker.git ~/podtestInvoker-build
cd ~/podtestInvoker-build
git fetch --all
git checkout "$INVOKER_SHA"
bash deploy/build-release.sh "$PWD/dist"
scp "$PWD/dist"/* "$APP:$RELEASE_DIR_ON_APP/"
```

На CachyOS/Arch с установленными libcurl, gRPC C, protobuf-c и Lua 5.5 можно собирать нативно:

```sh
PODTEST_BUILD_NATIVE=1 bash deploy/build-release.sh "$PWD/dist"
```

По умолчанию скрипт собирает `ReleaseSafe` с artifact-control, Standard worker и Lua runner. Для x86-64 он использует `-Dcpu=baseline`, чтобы бинарники запускались на узлах без AVX2. Системные библиотеки CachyOS также должны соответствовать CPU узлов. `PODTEST_BUILD_TESTS=1` включает `zig build test`, `PODTEST_LUA_RUNNER=0` отключает Lua runner. Полный список переменных описан в начале `deploy/build-release.sh`.

На главном сервере проверьте артефакты:

```sh
(
  set -e
  cd "$RELEASE_DIR"
  sha256sum -c SHA256SUMS
  test "$(sed -n 's/^commit=//p' build-info.txt)" = "$INVOKER_SHA"
  sha256sum backend podtest-invoker
  test ! -f podtest-lua-runner || sha256sum podtest-lua-runner
  test ! -f lua-libraries.txt || cat lua-libraries.txt
)
```

`lua-libraries.txt` содержит пути CachyOS (`/usr/lib/liblua.so.5.5`, `/usr/lib/libc.so.6`, `/usr/lib64/ld-linux-x86-64.so.2` и т. п.). Эти же пути должны быть в `PODTEST_LUA_LIBRARIES` на invoker. Если обновление invoker изменило soname `grpc`, `protobuf-c` или `lua`, пересоберите артефакт тем же workflow или скриптом и повторите deploy; проверка после deploy — через Ansible: `ldd ~/.local/bin/podtest-invoker` и `ldd ~/.local/bin/podtest-lua-runner`.

## 2. Сертификаты и конфиги главного сервера

### 2.1. CA и серверные сертификаты

Для новой установки создайте CA и серверные сертификаты. При обычном обновлении используйте действующие сертификаты. Сертификат MinIO покрывает `minio` внутри Compose и `127.0.0.1` через туннель.

```sh
umask 077
install -d -m 0700 "$PODTEST_DEV_DIR/pki" "$PODTEST_DEV_DIR/minio"
cd "$PODTEST_DEV_DIR/pki"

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


install -m 0600 ca.crt backend.crt backend.key "$PODTEST_DEV_DIR/"
install -m 0600 minio.crt "$PODTEST_DEV_DIR/minio/public.crt"
install -m 0600 minio.key "$PODTEST_DEV_DIR/minio/private.key"
cd ~/podtest
```

### 2.2. Конфиг Compose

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

Compose-сервис `podtest-artifacts` берёт `DATABASE_URL` и настройки бакета из `stack.env`, а CA и сертификат сервера монтирует из файлов этого раздела. К MinIO он обращается по `https://minio:9000`. Ссылки для воркеров подписываются на `https://127.0.0.1:19000`, доступный через SSH-туннель.


```sh
chmod 700 "$PODTEST_DEV_DIR" "$PODTEST_DEV_DIR/minio"
chmod 600 "$PODTEST_DEV_DIR/stack.env"
```

Настроенный внешний TLS-прокси должен принимать `https://judge.example.org` и проксировать на `127.0.0.1:8088` без буферизации SSE.

## 3. Опционально: настройка Grader

Grader нужен для выполнения пользовательского `grader.py`. Для обычной проверки посылок этот раздел можно пропустить. На главном сервере загрузите доверенный образ с `python3` в `PATH`:

```sh
GRADER_IMAGE=docker.io/library/python@sha256:REPLACE
podman pull "$GRADER_IMAGE"
podman image inspect --format '{{.Id}}' "$GRADER_IMAGE"
```

Сохраните параметры в `~/.config/podtest/grader.env`.

```dotenv
DATABASE_URL=postgres://podtest:REPLACE_URL_ENCODED@127.0.0.1:15432/podtest?sslmode=disable
S3_URL=https://127.0.0.1:19000
S3_BUCKET=podtest
S3_ACCESS_KEY=REPLACE
S3_SECRET_KEY=REPLACE
SSL_CERT_FILE=/home/admin/.config/podtest/ca.crt
GRADER_IMAGE_ID=REPLACE
```

В `GRADER_IMAGE_ID` укажите 64 шестнадцатеричных символа ID загруженного образа.

Укажите те же учётные данные БД и S3, что в `stack.env`. Grader использует опубликованные loopback-порты. Установите бинарник и юнит, а запустите Grader после Compose в разделе 6.

```sh
chmod 600 "$PODTEST_DEV_DIR/grader.env"
install -d -m 0700 ~/.local/bin ~/.config/systemd/user
install -m 0755 "$RELEASE_DIR/backend" ~/.local/bin/backend
install -m 0644 deploy/podtest-grader.service ~/.config/systemd/user/
```

## 4. Подготовка invoker-хостов через Ansible

Используйте готовый `$INVENTORY`. В примерах группа `invokers` содержит все узлы, а `invokers_lua` — узлы с Lua. Для каждого узла playbook использует `invoker_images` со ссылками на образы по digest, `podtest_app_host`, `podtest_app_port` и `podtest_app_user` для туннеля. На узлах с Lua задаётся `invoker_enable_lua: true`.

```sh
ansible-inventory -i "$INVENTORY" --graph
ansible -i "$INVENTORY" invokers -m ansible.builtin.raw -a 'id -un'
ansible -i "$INVENTORY" invokers -m ansible.builtin.raw \
  -a 'grep "^$(id -un):" /etc/subuid && grep "^$(id -un):" /etc/subgid'
```

Вывод первой команды должен содержать `admin` для каждого узла. Проверьте, что в обоих файлах есть диапазон для этого пользователя. Если его нет, выделите свободный диапазон на затронутом узле и добавьте строку вида `admin:REPLACE_WITH_FIRST_ID:65536` в `/etc/subuid` и `/etc/subgid` через `ansible.builtin.lineinfile` с `--become`. Установка пакетов ниже включает Python для Ansible.

### 4.1. CachyOS и rootless Podman

Сохраните playbook как `deploy/ansible/invokers-prep.yml`:

```yaml
---
- name: Prepare CachyOS invokers
  hosts: invokers
  gather_facts: false
  become: false
  serial: 1
  any_errors_fatal: true
  tasks:
    - name: Upgrade CachyOS and install runtime packages
      become: true
      ansible.builtin.raw: >-
        pacman -Syu --needed --noconfirm python podman curl ca-certificates
        grpc protobuf-c lua bubblewrap fuse-overlayfs openssh shadow

    - name: Gather facts
      ansible.builtin.setup:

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

```sh
ansible-playbook -i "$INVENTORY" deploy/ansible/invokers-prep.yml --syntax-check
ansible-playbook -i "$INVENTORY" deploy/ansible/invokers-prep.yml --ask-become-pass
```

Если обновилось ядро или изменилось делегирование cgroups для уже запущенной пользовательской сессии, перезагрузите затронутые узлы через `ansible.builtin.reboot`. Укажите их через `--limit`:

```sh
ansible -i "$INVENTORY" invokers --limit REPLACE_WITH_INVENTORY_HOST \
  --become --ask-become-pass -m ansible.builtin.reboot
```

### 4.2. Ключ и SSH-туннель

```sh
install -d -m 0700 ~/.ssh
test -f ~/.ssh/podtest-forward || ssh-keygen -t ed25519 -f ~/.ssh/podtest-forward -N ''
umask 077

opts='restrict,port-forwarding,command="/bin/false",permitopen="127.0.0.1:14222",permitopen="127.0.0.1:17443",permitopen="127.0.0.1:19000"'
grep -qF "$(cat ~/.ssh/podtest-forward.pub)" ~/.ssh/authorized_keys 2>/dev/null || \
  (printf '%s ' "$opts"; cat ~/.ssh/podtest-forward.pub) >> ~/.ssh/authorized_keys
chmod 600 ~/.ssh/authorized_keys
```

Разрешите local forwarding в `sshd_config` главного сервера (`AllowTcpForwarding local`). Пример использует общий служебный ключ. При отдельных ключах для invoker укажите путь к каждому ключу через `tunnel_key_src` и при необходимости ограничьте адрес источника в `authorized_keys` через `from=`.

#### Как устроен SSH-туннель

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
| `127.0.0.1:17443` | `127.0.0.1:17443` | artifact-control | gRPC + mTLS; Compose-сервис `podtest-artifacts` |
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

`permitopen` в `authorized_keys` ограничивает именно удалённую часть `-L`: с ключом можно попасть только на эти три loopback-порта app. PostgreSQL `15432` и произвольные адреса недоступны. `restrict` выключает forwarding, PTY и другие возможности ключа. `port-forwarding` снова разрешает forwarding, а `command="/bin/false"` блокирует выполнение команд. Ограничение `AllowTcpForwarding local` на стороне sshd закрывает обратный forwarding. Приватный ключ лежит на invoker, публичная часть — в `authorized_keys` пользователя `admin` на app.

На app порты `14222`, `17443`, `19000` слушают только `127.0.0.1`; снаружи они закрыты. `17443` дополнительно защищён mTLS, `19000` — TLS, а `14222` (NATS без TLS) защищён только SSH-туннелем. PostgreSQL `15432` намеренно не прокидывается.

Юнит `podtest-tunnel.service` и порядок его запуска описаны в разделах 5 и 6. `After=podtest-tunnel.service` у invoker задаёт только порядок, но не готовность портов, поэтому invoker перезапускается при неудачном старте, а Ansible при deploy ждёт открытия портов. На одноузловом стенде, где invoker и app на одном хосте, туннель не нужен и будет конфликтовать с уже занятыми loopback-портами.

## 5. Установка и конфиги invoker

### 5.1. Сертификат для каждого invoker

На главном сервере выполните блок для каждого `inventory_hostname` из inventory. При переустановке существующего invoker используйте его текущий UUID, сертификат и каталог состояния.

```sh
INVOKER_HOST=inv1.example.org
INVOKER_ID=$(cat /proc/sys/kernel/random/uuid)
site="$HOME/podtest/deploy/ansible/site/$INVOKER_HOST/standard"
install -d -m 0700 "$site"
(
  umask 077
  cd "$PODTEST_DEV_DIR/pki" || exit 1
  issue "$INVOKER_HOST-standard-client" "$INVOKER_ID" 'extendedKeyUsage=clientAuth'
  install -m 0600 "$INVOKER_HOST-standard-client.crt" "$site/client.crt"
  install -m 0600 "$INVOKER_HOST-standard-client.key" "$site/client.key"
  install -m 0600 ca.crt "$site/control-ca.crt"
  install -m 0600 ca.crt "$site/s3-ca.crt"
)
printf '%s %s\n' "$INVOKER_HOST" "$INVOKER_ID"
```

Если открыли новый сеанс Bash, определите функцию `issue` из раздела 2 перед выполнением блока. Храните `site/` с закрытыми ключами и env с правами `0600`, используйте Ansible Vault для хранения и зашифрованные резервные копии.

### 5.2. Образы и конфиги

Загрузите образы, указанные в `invoker_images`, в rootless-хранилище `admin`. Команды выведут образ и локальный ID для каждого узла, а также API-версию сервера Podman:

```sh
ansible -i "$INVENTORY" invokers -m ansible.builtin.shell -a '
  export XDG_RUNTIME_DIR=/run/user/$(id -u)
  for image in {{ invoker_images | map("quote") | join(" ") }}; do
    podman pull --policy=missing "$image" >/dev/null || exit 1
    details=$(podman image inspect "$image") || exit 1
    id=$(printf "%s" "$details" | python3 -c '\''import json, sys; print(json.load(sys.stdin)[0]["Id"])'\'') || exit 1
    printf "%s %s\n" "$image" "$id"
  done
'
ansible -i "$INVENTORY" invokers -m ansible.builtin.shell -a '
  export XDG_RUNTIME_DIR=/run/user/$(id -u)
  podman --remote version --format json
'
```

В `invoker.env` укажите ID образов Shell и JavaScript по их ссылкам из вывода. Используйте 64 шестнадцатеричных символа без `sha256:`. В `invoker.json` укажите `Server.APIVersion` соответствующего узла.

`deploy/ansible/site/<inventory_hostname>/standard/invoker.json`:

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

Для обоих форматов на одном invoker используйте этот же `state_dir`. `invoker_id` должен совпадать с CN клиентского сертификата соответствующего хоста.

`deploy/ansible/site/<inventory_hostname>/standard/invoker.env`:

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

На узлах с `invoker_enable_lua: true` добавьте в тот же `standard/invoker.env`:

```dotenv
PODTEST_LUA_RUNNER=/home/admin/.local/bin/podtest-lua-runner
PODTEST_LUA_LIBRARIES=REPLACE_COLON_SEPARATED_ABSOLUTE_PATHS
PODTEST_LUA_BUILD_NETWORK=private
PODTEST_LUA_BUILD_TIMEOUT_SECONDS=300
```

`PODTEST_LUA_BUILD_NETWORK` управляет сетью сборки пользовательских образов Scripted Lua (`private`, `host` или `none`). `private` включён по умолчанию и позволяет `RUN` скачивать зависимости.

Для `serve-standard` с обоими форматами нужны образы SH и JS. Дополнительные образы задаются через `PODTEST_TESTLIB_IMAGE_ID`, `PODTEST_STANDARD_CPP23_IMAGE_ID`, `PODTEST_STANDARD_PYTHON314_IMAGE_ID`. Если используете эти образы, добавьте их digest в `invoker_images` и получите их ID той же командой.

Пути `/home/admin/...` рассчитаны на домашний каталог `/home/admin`. Если у `admin` другой `$HOME`, поправьте `state_dir`, пути в `invoker.env` и пути в `site/`.

`PODTEST_LUA_LIBRARIES` возьмите из `$RELEASE_DIR/lua-libraries.txt`, полученного в разделе 1. Проверить на самом invoker можно после установки:

```sh
ansible -i "$INVENTORY" invokers_lua -m shell \
  -a 'ldd ~/.local/bin/podtest-lua-runner | grep -oE "/[^ ]+" | paste -sd:'
```


### 5.3. Установка через Ansible

Сохраните `deploy/ansible/invokers-deploy.yml`. Тег `install` устанавливает файлы, а тег `start` запускает службы после старта приложения. Для Standard и Standard с Lua используется один экземпляр `podtest-execution@standard`.

Если плейбук лежит вне `deploy/ansible`, разместите `site/` рядом с плейбуком или передайте `-e site=/абсолютный/путь/к/site`. Перед запуском `install` на всю группу подготовьте каталог `site/<inventory_hostname>/standard/` для каждого узла из inventory.

```yaml
---
- name: Deploy Podtest Invokers
  hosts: invokers
  gather_facts: true
  serial: 1
  any_errors_fatal: true
  vars:
    ansible_become: false
    home: "{{ ansible_facts.env.HOME }}"
    cfg: "{{ home }}/.config/podtest"
    site: "{{ playbook_dir }}/site"
    invoker_config_files: [invoker.json, invoker.env, client.crt, client.key, control-ca.crt, s3-ca.crt]
    tunnel_key_src: "{{ lookup('env', 'HOME') }}/.ssh/podtest-forward"
    user_systemd_env:
      XDG_RUNTIME_DIR: "/run/user/{{ ansible_facts.user_uid }}"
      DBUS_SESSION_BUS_ADDRESS: "unix:path=/run/user/{{ ansible_facts.user_uid }}/bus"
  tasks:
    - name: Install Invoker files
      tags: [install]
      environment: "{{ user_systemd_env }}"
      block:
        - name: Check config sources on the controller
          ansible.builtin.assert:
            that: config_source is file
            fail_msg: "Missing Invoker config source on the controller: {{ config_source }}"
          vars:
            config_source: "{{ site }}/{{ inventory_hostname }}/standard/{{ item }}"
          loop: "{{ invoker_config_files }}"

        - name: Check whether the Invoker unit is installed
          ansible.builtin.stat:
            path: "{{ home }}/.config/systemd/user/podtest-execution@.service"
          register: installed_unit

        - name: Stop Invokers before config update
          ansible.builtin.systemd_service:
            name: podtest-execution@standard.service
            scope: user
            state: stopped
            daemon_reload: true
          when: installed_unit.stat.exists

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

        - name: Create Standard configuration and state directories
          ansible.builtin.file:
            path: "{{ cfg }}/{{ item }}"
            state: directory
            mode: '0700'
          loop: [standard, standard/state]

        - name: Install binaries
          ansible.builtin.copy:
            src: "{{ release_dir }}/{{ item }}"
            dest: "{{ home }}/.local/bin/{{ item }}"
            mode: '0755'
          loop: "{{ ['podtest-invoker'] + (['podtest-lua-runner'] if invoker_enable_lua | default(false) | bool else []) }}"

        - name: Install Invoker unit
          ansible.builtin.copy:
            src: "{{ lookup('env', 'HOME') }}/podtest/deploy/podtest-execution@.service"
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

        - name: Install configs
          ansible.builtin.copy:
            src: "{{ site }}/{{ inventory_hostname }}/standard/{{ item }}"
            dest: "{{ cfg }}/standard/{{ item }}"
            mode: '0600'
          loop: "{{ invoker_config_files }}"
          no_log: true

    - name: Start Invoker services
      tags: [start]
      environment: "{{ user_systemd_env }}"
      block:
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
            argv: [podman, --remote, ps]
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
            argv: ["{{ home }}/.local/bin/podtest-invoker", check, "{{ cfg }}/standard/invoker.json"]
          changed_when: false

        - name: Start Invokers
          ansible.builtin.systemd_service:
            name: podtest-execution@standard.service
            scope: user
            enabled: true
            state: started
            daemon_reload: true
```

```sh
ansible-playbook -i "$INVENTORY" deploy/ansible/invokers-deploy.yml --syntax-check
ansible-playbook -i "$INVENTORY" deploy/ansible/invokers-deploy.yml \
  --tags install -e release_dir="$RELEASE_DIR"
```

## 6. Запуск и проверка

### 6.1. Compose на главном сервере

```sh
cd ~/podtest
install -d -m 0700 ~/.config/systemd/user
install -m 0644 deploy/podtest-stack.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now podtest-stack.service
curl -fsS http://127.0.0.1:8088/api/v1/health/ready
curl --cacert "$PODTEST_DEV_DIR/ca.crt" -fsS https://127.0.0.1:19000/minio/health/ready
```

`podtest-stack` запускает PostgreSQL, NATS и MinIO, применяет миграции и запускает API, publisher, контейнерный Nginx и `podtest-artifacts`. Для защищённого профиля NATS выполните bootstrap по его runbook до запуска invoker. [Защищённый профиль JetStream](deploy/NATS_PROTECTED.md)

Если настроили Grader в разделе 3:

```sh
systemctl --user enable --now podtest-grader.service
```

### 6.2. Туннели и invoker

```sh
ansible-playbook -i "$INVENTORY" deploy/ansible/invokers-deploy.yml --tags start
```

При загрузке invoker может стартовать раньше, чем SSH-туннель поднимет порты. `Restart=on-failure` перезапустит его через 5 секунд; при deploy Ansible ждёт открытия портов до запуска.

### 6.3. Проверка

```sh
curl -fsS "$PUBLIC_URL/api/v1/health/ready"
curl --cacert ~/.config/podtest/ca.crt -fsS https://127.0.0.1:19000/minio/health/ready
systemctl --user status podtest-stack
podman logs --tail 100 podtest_podtest-artifacts_1

ansible -i "$INVENTORY" invokers -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user is-active podtest-tunnel.service'
ansible -i "$INVENTORY" invokers -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user is-active podtest-execution@standard.service'
```

В **Admin → Invokers** сверяйте регистрации с inventory. На узлах с Lua один процесс объявляет Standard и Scripted Lua, выбирает движок по `execution_format` и обрабатывает по одному заданию за раз. Все invoker читают `podtest.judging.jobs.v1` через durable `podtest-standard`. Отправьте тестовую посылку Standard и, если Lua включён, тестовую посылку Scripted Lua.

Если invoker с Lua не запускается, посмотрите журнал через Ansible:

```sh
ansible -i "$INVENTORY" invokers_lua -m shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) journalctl --user -u podtest-execution@standard -n 100 --no-pager'
```

Чаще всего причина — неверные пути в `PODTEST_LUA_LIBRARIES` или отсутствующий `PODTEST_LUA_RUNNER`.

## 7. Обновление и откат

### 7.1. Подготовка релиза

На главном сервере сохраните SHA работающего приложения и каталог прежнего релиза. Задайте новые `PODTEST_SHA` и `INVOKER_SHA`. Можно заранее скачать бинарники invoker по разделу 1.4. Рабочий checkout `~/podtest` переключите после остановки стека, чтобы текущий systemd-юнит остановил контейнеры с прежними Compose-файлами.

```sh
OLD_PODTEST_SHA=$(git -C ~/podtest rev-parse HEAD)
OLD_RELEASE_DIR="$RELEASE_DIR"
RELEASE_DIR="$HOME/podtest-release-$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$RELEASE_DIR"
```

### 7.2. Остановка и резервная копия

Закройте приём посылок и дождитесь окончания активных запусков. При переходе с двух очередей дождитесь обработки старой очереди прежними Lua-воркерами. В JetStream должно остаться ноль сообщений на `podtest.judging.lua.v1`, а у durable `podtest-scripted-lua` — ноль `pending` и `ack pending`. Затем остановите старый Lua-юнит на узлах, где он был установлен:

```sh
ansible -i "$INVENTORY" invokers_lua -m ansible.builtin.shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user disable --now podtest-execution@lua.service'
```

Остановите Standard, затем Grader, прежний хостовый `podtest-artifacts` и стек:

```sh
ansible -i "$INVENTORY" invokers -m ansible.builtin.shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user stop podtest-execution@standard.service'

if [ "$(systemctl --user show -p LoadState --value podtest-grader.service)" = loaded ]; then
  systemctl --user stop podtest-grader.service
fi
if [ "$(systemctl --user show -p LoadState --value podtest-artifacts.service)" = loaded ]; then
  systemctl --user disable --now podtest-artifacts.service
fi
systemctl --user stop podtest-stack.service
```

Убедитесь, что Compose-контейнеры остановились. Сохраните тома, конфиги, сертификаты, playbook и готовый inventory. В архив конфигов приложения попадёт `artifacts.env`, если он нужен для отката к старому юниту.

```sh
cd ~/podtest
umask 077
backup="$HOME/podtest-backup-$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -m 0700 "$backup"
for name in postgres minio nats fga-data fga-config; do
  volume="podtest_$name"
  mount=$(podman volume inspect --format '{{.Mountpoint}}' "$volume") || exit 1
  podman unshare stat -c '%u:%g %a' "$mount" > "$backup/$name.owner" || exit 1
  podman volume export "$volume" -o "$backup/$name.tar" || exit 1
done
tar -C "$PODTEST_DEV_DIR" -czf "$backup/app-config.tar.gz" .
tar -C deploy/ansible -czf "$backup/invoker-site.tar.gz" site invokers-prep.yml invokers-deploy.yml
install -m 0600 "$INVENTORY" "$backup/inventory.yml"
(cd "$backup" && sha256sum *.tar *.owner *.tar.gz inventory.yml > SHA256SUMS)
```

Сохраните состояние остановленных invoker через Ansible:

```sh
ansible -i "$INVENTORY" invokers -m ansible.builtin.shell \
  -a 'umask 077; tar -C "$HOME/.config/podtest" -czf "$HOME/podtest-invoker-$(date -u +%Y%m%dT%H%M%SZ).tgz" .'
```

Храните архивы с ключами зашифрованно вне серверов.

### 7.3. Установка нового релиза

1. Переключите checkout и соберите `backend` и Compose-образы по разделам 1.2–1.3. Проверьте бинарники invoker по разделу 1.4. При необходимости обновите `stack.env` по разделу 2.2. Если используете Grader, замените его бинарник и юнит по разделу 3.
2. При обновлении пакетов CachyOS повторите раздел 4.1 и при необходимости перезагрузите invoker через Ansible. Сверьте `Server.APIVersion` по разделу 5.2. Если изменился soname gRPC, protobuf-c или Lua, получите совместимый артефакт по разделу 1.4.
3. Обновите `invoker.json`, `invoker.env` и образы по разделу 5.2. При переходе с двух очередей добавьте параметры Lua в существующий `standard/invoker.env` узлов с Lua. Сохраните UUID, клиентский сертификат и `state_dir` каждого Standard invoker. Выполните установку с `--tags install` по разделу 5.3.
4. Запустите всё в порядке раздела 6. Новый backend перенесёт неопубликованные Lua-задания на общий subject и уберёт старый Lua consumer после проверки очереди. Для защищённого NATS выполните bootstrap по его runbook. [Защищённый профиль JetStream](deploy/NATS_PROTECTED.md)
5. Проверьте готовность, отправьте тестовые посылки Standard и Lua и убедитесь, что очередь обрабатывается. Затем откройте приём.

### 7.4. Откат

Перед откатом на версию с двумя очередями закройте приём и дождитесь обработки заданий общей очереди и outbox. Для старого релиза восстановите его inventory и конфиги с отдельным Lua-юнитом. При откате на релиз с хостовым `podtest-artifacts` восстановите также его `artifacts.env` перед запуском. После запуска старого backend он восстановит конфигурацию второй очереди. Для защищённого NATS восстановите прежние ACL и выполните bootstrap прежним backend по [runbook профиля](deploy/NATS_PROTECTED.md).

Если схема БД совместима со старым кодом, верните старые бинарники и образы. После остановки восстановите из копии конфиги приложения, `deploy/ansible/site/`, inventory и playbook прежнего релиза. Если формат `state` изменился, восстановите архив состояния invoker через Ansible до запуска старых процессов.

```sh
ansible -i "$INVENTORY" invokers -m ansible.builtin.shell \
  -a 'XDG_RUNTIME_DIR=/run/user/$(id -u) systemctl --user stop podtest-execution@standard.service'
if [ "$(systemctl --user show -p LoadState --value podtest-grader.service)" = loaded ]; then
  systemctl --user stop podtest-grader.service
fi
systemctl --user stop podtest-stack.service

# Восстановите конфиги и playbook из резервной копии, прежде чем продолжить.
cd ~/podtest
OLD_RELEASE_DIR=REPLACE_WITH_OLD_RELEASE_DIR
OLD_PODTEST_SHA=REPLACE_WITH_OLD_PODTEST_SHA
git checkout "$OLD_PODTEST_SHA"
install -m 0644 deploy/podtest-stack.service ~/.config/systemd/user/
if [ -f "$PODTEST_DEV_DIR/grader.env" ] || [ -f deploy/podtest-artifacts.service ]; then
  install -d -m 0700 ~/.local/bin
  install -m 0755 "$OLD_RELEASE_DIR/backend" ~/.local/bin/backend
fi
if [ -f "$PODTEST_DEV_DIR/grader.env" ]; then
  install -m 0644 deploy/podtest-grader.service ~/.config/systemd/user/
fi
if [ -f deploy/podtest-artifacts.service ]; then
  install -m 0644 deploy/podtest-artifacts.service ~/.config/systemd/user/
fi
export PODTEST_DEV_DIR="$HOME/.config/podtest"
podman-compose --env-file "$PODTEST_DEV_DIR/stack.env" -p podtest \
  -f compose.yaml -f compose.dev-invoker.yaml build backend-api nginx
systemctl --user daemon-reload
systemctl --user start podtest-stack.service
if [ -f deploy/podtest-artifacts.service ]; then
  systemctl --user enable --now podtest-artifacts.service
fi
# Если настроен Grader: systemctl --user start podtest-grader.service

ansible-playbook -i "$INVENTORY" deploy/ansible/invokers-deploy.yml \
  -e release_dir="$OLD_RELEASE_DIR"
```

После запуска выполните проверки раздела 6.3.

Если схема БД несовместима — восстановить тома из `$backup` в новые пустые тома, затем запустить старый релиз. Перед импортом проверьте `sha256sum -c SHA256SUMS`; подробная процедура физического восстановления с проверкой владельцев и режимов — в `deploy/DEPLOYMENT.md`. Не запускать одновременно старые и новые invoker с одним UUID. Не использовать `down -v`, `volume prune` и удаление рабочего каталога вместо остановки.
