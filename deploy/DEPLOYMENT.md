# Podtest: развёртывание, обновление и восстановление

Один порядок для двух способов: **подготовить узлы, сертификаты, конфигурацию и совместимый релиз → запустить Compose и миграции → запустить artifact-control → запустить Invoker/Grader → проверить реальные посылки**. При ручной установке эти операции выполняются командами из раздела 4, при автоматической — playbook из раздела 5. Обновление и откат общие для обоих способов.

## 1. Схема и требования

| Где | Что запускается | Сеть |
|---|---|---|
| Узел приложения | Compose: Vue/Nginx, Backend API, Backend worker, PostgreSQL, OpenFGA, JetStream, MinIO | Публичный HTTPS → внешний TLS-прокси → `127.0.0.1:8088`. Из контейнеров API доступно PostgreSQL, OpenFGA, NATS и MinIO по именам сервисов. |
| Узел приложения | `backend invoker-artifacts` | mTLS `127.0.0.1:17443` по умолчанию; PostgreSQL `127.0.0.1:15432` и HTTPS MinIO `127.0.0.1:19000`. |
| Узлы исполнения | `serve-standard` и/или `serve-lua`, rootless Podman | NATS `127.0.0.1:14222`, mTLS control и HTTPS MinIO в одноузловом варианте. На отдельных узлах — только по приватному маршруту (см. ниже). Доступ к БД или ключам S3 не нужен. |
| Опционально, здесь на узле приложения | `backend grader-worker`, rootless Podman | Нужны PostgreSQL и HTTPS MinIO. Контейнер, исполняющий `grader.py`, не получает сетевого доступа, паролей БД или ключей S3. |

Этот runbook использует стабильный Compose project `podtest` и каталог `~/podtest`. Для одноузловой установки `compose.dev-invoker.yaml` используется **без** `--dev` и **без** `compose.dev.yaml`: это только loopback-порты, HTTPS MinIO и включённый Invoker, без тестового Dex и его паролей. Это базовая топология, не HA; размещение production-узлов, TLS/OIDC конкретной площадки и пропускную способность нужно принять отдельно. На общей машине аккаунт и ядро общие; для недоверенных посылок в production предпочтительны выделенные узлы исполнения.

На Linux-узлах подготовьте выделенного непривилегированного пользователя (например, `podtest`), диапазоны в `/etc/subuid` и `/etc/subgid`, rootless Podman, cgroups v2 с делегированием `cpu`, `memory`, `pids`, systemd user manager, `curl`, OpenSSL. На узле приложения нужен `podman-compose` (порядок запуска проверялся с 1.6), на узле Lua — Bubblewrap по `/usr/bin/bwrap`, доступные непривилегированные user namespaces и зависимости Lua runner. Ansible требует SSH и Python 3 на узлах. Диск состояния Invoker: свободно не менее 2 ГиБ и 16 384 inode (исключение для Btrfs, если число inode не сообщается); задайте отдельные квоты и мониторинг. Не запускайте workers от root и не пробрасывайте Podman socket в Backend или в песочницы.

Администратор на каждом узле один раз выполняет `sudo loginctl enable-linger podtest`. Далее работайте от сервисного пользователя с рабочим пользовательским systemd. Проверьте:

```sh
systemctl --user show-environment >/dev/null
podman info --format '{{.Host.Security.Rootless}}'  # true
podman version --format '{{.Server.APIVersion}}'
```

На узлах исполнения и Grader: `systemctl --user enable --now podman.socket`. Для SSH без PAM установите `XDG_RUNTIME_DIR=/run/user/$(id -u)` и `DBUS_SESSION_BUS_ADDRESS=unix:path=$XDG_RUNTIME_DIR/bus`; не создавайте этот каталог вручную. Compose и локальные образы всегда принадлежат тому же пользователю, от которого запущены соответствующие сервисы.

### Раздельные узлы

Оставьте `15432`, `14222`, `19000`, `17443` на loopback. Предоставьте узлам исполнения приватный доступ только к NATS, control и S3 (например, через управляемые SSH local forwards с автоматическим переподключением и проверкой ключа узла). При туннеле с сохранением локальных портов используйте те же loopback-адреса и сертификаты из примера ниже. NATS текущего Compose не настроен на TLS/аутентификацию: не выставляйте его на публичную сеть и не используйте открытый межузловой TCP. Не открывайте PostgreSQL для Invoker. Если вместо туннелей используете приватные DNS/адреса и другой overlay, ограничьте ingress узлами исполнения; SAN сертификатов и `PODTEST_ARTIFACT_ORIGIN` должны соответствовать **реальным** адресам, а TLS и авторизацию NATS придётся настраивать отдельно и проверять с используемой сборкой клиента. `S3_URL` artifact-control и `PODTEST_ARTIFACT_ORIGIN` должны совпадать по схеме, хосту и порту: control подписывает URL именно для этого origin. Не заменяйте hostname в уже подписанной ссылке.

Пример проверки маршрута с execution-узла. `judge-forward` — отдельная SSH-учётная запись на узле приложения, ограниченная локальным TCP forwarding только на три указанных назначения, без shell-доступа; заранее установите доверенный ключ хоста в `known_hosts`:

```sh
ssh -NT -o BatchMode=yes -o StrictHostKeyChecking=yes -o ExitOnForwardFailure=yes \
  -o ServerAliveInterval=15 -o ServerAliveCountMax=3 \
  -L 127.0.0.1:14222:127.0.0.1:14222 \
  -L 127.0.0.1:17443:127.0.0.1:17443 \
  -L 127.0.0.1:19000:127.0.0.1:19000 judge-forward@app.example.org
```

Для постоянной работы запускайте эту команду без `-f` под отдельным systemd unit с `Restart=always`; установите его до Invoker и добавьте `Wants=`/`After=` на этот unit в drop-in `podtest-execution@.service`. Не запускайте туннель на одноузловом стенде: адреса уже слушает локальный стек.

## 2. Подготовка релиза и конфигурации

### 2.1. Соберите совместимый релиз

Зафиксируйте SHA **двух** репозиториев, версии инструментов, ревизию инфраструктурного конфига, digests образов и контрольные суммы артефактов. Собирайте Backend/Frontend из одного коммита Podtest; **хостовый `backend` для artifact-control и Grader должен быть из того же коммита, что и Backend в Compose**. Не копируйте поверх текущего релиза бинарники из старого dev-каталога. В доверенной build-среде, под целевые Linux/архитектуру:

```sh
# В checkout Podtest, Go 1.25, зависимости из go.sum:
mkdir -p "$RELEASE_DIR"
go test ./...
CGO_ENABLED=0 go build -trimpath -o "$RELEASE_DIR/backend" ./cmd/backend

# В checkout podtestInvoker: готовые CachyOS-бинарники из workflow
# "Build release binaries" или deploy/build-release.sh на машине разработчика.
deploy/build-release.sh "$RELEASE_DIR"
```

`deploy/build-release.sh` по умолчанию собирает в CachyOS-контейнере через rootless Podman или Docker; на CachyOS/Arch используйте `PODTEST_BUILD_NATIVE=1`. Не собирайте invoker на узле приложения. Для Standard без Lua задайте `PODTEST_LUA_RUNNER=0`. Если gRPC установлен отдельно, укажите `PODTEST_GRPC_PREFIX=/path/to/prefix`; обеспечьте загрузку доверенных библиотек на целевом хосте (проверьте `ldd`, при необходимости задайте `LD_LIBRARY_PATH` в env). Для Lua проверьте `zig build test-lua-runner -Dlua-runner=true` на совместимом хосте. Не отключайте sandbox для обхода ошибок запуска. В каталоге релиза проверьте/зафиксируйте `sha256sum backend podtest-invoker podtest-lua-runner`; при доставке сверяйте с доверенным манифестом. Храните предыдущий комплект и копии образов/конфигов, не полагайтесь на перезаписываемые Compose-теги.

Образы Backend и Nginx по инструкции ниже собирает `podman-compose build` из зафиксированного checkout. Для воспроизводимых production-сборок фиксируйте также digests базовых образов Dockerfile; используйте доверенный Go/npm registry, не отключайте проверку TLS. Можно заранее доставить образы через `podman save`/`podman load` и назначить им имена, ожидаемые Compose (`localhost/podtest-backend:dev` и тег Nginx проекта `podtest`), тогда ручную сборку можно пропустить. `podtest-stack.service` **не** выполняет сборку при запуске.

### 2.2. OIDC, HTTPS, секреты

Создайте OIDC confidential client; issuer должен быть доступен и браузеру, и Backend. При `PUBLIC_URL=https://judge.example.org` callback — ровно `https://judge.example.org/auth/callback`. При восстановлении не меняйте issuer и привязку идентификаторов пользователей без отдельного плана миграции. На внешнем HTTPS-прокси передавайте исходный `Host`, отключите буферизацию SSE, разрешите тело запроса не менее 65 МиБ, настройте тайм-ауты для долгих SSE-соединений. Не публикуйте внутренние порты. Логи прокси не должны содержать query string OIDC callback, токены или подписанные URL. Обычная проверка TLS должна проходить без `curl -k`.

Минимальный пример внешнего Nginx на узле приложения (сертификат и DNS уже настроены):

```nginx
# В контексте http:
log_format podtest_no_query '$remote_addr $request_method $uri $status';
server {
    listen 443 ssl;
    server_name judge.example.org;
    ssl_certificate /etc/nginx/tls/judge.fullchain.pem;
    ssl_certificate_key /etc/nginx/tls/judge.key;
    access_log /var/log/nginx/podtest.log podtest_no_query;
    client_max_body_size 65m;
    location / {
        proxy_pass http://127.0.0.1:8088;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Connection "";
        proxy_buffering off;
        proxy_read_timeout 120s;
    }
}
```

Проверьте `nginx -t` перед reload; HTTP можно закрыть или перенаправить на HTTPS. `HTTP_BIND` оставьте на loopback. В одноузловой схеме этот прокси обслуживает только пользовательский сайт, не control и не MinIO.

Общая раскладка (каталоги `0700`, файлы конфигурации/ключи `0600`):

```text
~/.config/podtest/
  stack.env                 # только приложение: Compose
  artifacts.env             # только приложение: host artifact-control
  ca.crt                    # доверенный bundle для HTTPS MinIO внутри Compose
  backend.crt, backend.key  # mTLS сервер artifact-control; ключ только здесь
  minio/public.crt, minio/private.key
  grader.env                # опционально; только хост Grader
  standard/                 # только там, где запускается эта роль
    invoker.json, invoker.env, client.crt, client.key, control-ca.crt, s3-ca.crt
    state/                  # создаётся один раз; не заменяется при обновлении
  lua/                      # та же структура, но свой UUID, ключ и state/
```

Для площадки используйте доверенную PKI. Выпустите serverAuth-сертификат MinIO с SAN `DNS:minio,IP:127.0.0.1` для этой топологии, serverAuth-сертификат control с SAN `IP:127.0.0.1` и отдельный clientAuth-сертификат для каждого экземпляра Invoker. В сертификате клиента **CN — стабильный канонический UUID, совпадающий с `invoker_id`**. UUID можно сгенерировать через `cat /proc/sys/kernel/random/uuid`. Не выдавайте два работающих экземпляра с тем же UUID даже на разных узлах. `control-ca.crt` доверяет серверу control, `s3-ca.crt` — MinIO. `INVOKER_CLIENT_CA` задаёт CA, которому control доверяет клиентские сертификаты (в примере один выделенный CA для всех трёх назначений; для разных CA положите отдельный файл, укажите его в env и добавьте его в список файлов playbook). Закрытый ключ CA не выкладывайте на узлы. Ротация: сначала разверните bundles с новым доверенным CA, затем замените сертификаты/ключи и перезапустите зависимые сервисы, после smoke уберите старый CA. Не меняйте UUID при плановой ротации ключа.

Проверьте `openssl verify -purpose sslclient -CAfile CLIENT_CA.crt client.crt`, TLS-цепочки серверов и срок действия; для диагностического dev CA допустим `deploy/dev-invoker-config.sh` (см. раздел 7). Если включён SELinux, сохраните маркировку, предусмотренную в overlay; не выключайте SELinux вместо исправления прав. На хосте проверьте время/NTP: срок аренды и подписи S3 зависят от синхронизации часов.

Пример выпуска leaf-сертификата для собственной выделенной PKI на OpenSSL 3. Ключ leaf создайте на целевом узле, CA получает только CSR. Для production используйте собственную политику сроков и хранения ключей:

```sh
# На целевом узле; для следующего сертификата смените name и cn.
umask 077
name=backend
cn=127.0.0.1
openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -noenc \
  -subj "/CN=$cn" -keyout "$name.key" -out "$name.csr"

# На машине PKI, где нет доступа из сети исполнения:
cat > leaf.ext <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=serverAuth
subjectAltName=IP:127.0.0.1
EOF
openssl x509 -req -in "$name.csr" -CA ca.crt -CAkey ca.key \
  -set_serial "0x$(openssl rand -hex 16)" -days 90 -extfile leaf.ext -out "$name.crt"
```

Для MinIO используйте `cn=minio` и строку `subjectAltName=DNS:minio,IP:127.0.0.1`, затем установите сертификат как `minio/public.crt`, а ключ как `minio/private.key`. Для каждого Invoker используйте его UUID в `cn`, расширение `extendedKeyUsage=clientAuth` и уберите строку `subjectAltName` из `leaf.ext`. Если есть промежуточный CA, установите требуемую цепочку вместе с leaf. Для Ansible безопасно доставляйте ключи либо оставляйте ключи на узлах и адаптируйте задачу копирования под вашу PKI.

`stack.env` — не копируйте значения-заглушки в реальный деплой:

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

Для встроенного PostgreSQL пароль можно сгенерировать через `openssl rand -hex 32`; пароль в URL должен быть URL-encoded. `sslmode=disable` здесь только для внутренней сети Compose/loopback, не для внешней БД. `POSTGRES_PASSWORD` применяется при первичной инициализации тома; смена файла не меняет пароль существующей роли PostgreSQL. Не меняйте `FGA_STORE_ID`, `FGA_MODEL_ID`, DSN или имя бакета у существующего стенда без миграции данных. OpenFGA по умолчанию использует SQLite и сохраняет идентификаторы модели в томе `fga-config`.

`artifacts.env` (systemd: абсолютные пути, без `~`, `$HOME` или shell-подстановок):

```dotenv
DATABASE_URL=postgres://podtest:REPLACE_URL_ENCODED@127.0.0.1:15432/podtest?sslmode=disable
S3_URL=https://127.0.0.1:19000
S3_BUCKET=podtest
S3_ACCESS_KEY=REPLACE
S3_SECRET_KEY=REPLACE
SSL_CERT_FILE=/home/podtest/.config/podtest/ca.crt
INVOKER_ARTIFACTS_ADDR=127.0.0.1:17443
INVOKER_TLS_CERT=/home/podtest/.config/podtest/backend.crt
INVOKER_TLS_KEY=/home/podtest/.config/podtest/backend.key
INVOKER_CLIENT_CA=/home/podtest/.config/podtest/ca.crt
```

### 2.3. Invoker и Grader

Загрузите проверенные образы по `registry/name@sha256:…` в **rootless storage пользователя сервиса**. Используйте локальный ID, возвращаемый `podman image inspect --format '{{.Id}}' "$IMAGE_REF"`. Standard требует Shell (`/bin/sh`) и JavaScript (`/usr/local/bin/node`); Lua сохраняет Shell для старых задач. Для дополнительных языков и testlib подготовьте образы с `/usr/local/bin/g++` и/или `/usr/local/bin/python3.14`. Grader нужен доверенный образ с `python3` в `PATH`.

Для собственных языков Scripted Lua обновите API, artifact-control и все Lua Invokers, затем задайте `JUDGING_ENABLE_LUA_IMAGES=true` в окружении Compose. В черновике автор задаёт локальный ID либо `registry.example.org/team/image@sha256:…` и массив аргументов с абсолютным путём к исполняемому файлу. Для автоматической загрузки настройте `PODTEST_LUA_REGISTRIES` (список хостов через запятую) на каждом Lua Invoker. Используйте доверенные registry и выделенное хранилище Podman с квотой: загруженные базовые образы сохраняются в локальном кэше.

Авторский Containerfile поддерживает `FROM $BASE` и явные `COPY <file> /<destination>`; файлы берутся из `build/<language-code>/` в ZIP ревизии. Сборка выполняется на Invoker без сети; `RUN`, `ADD` и многостадийная сборка пока не поддерживаются. `container_open('solution/source')` предоставляет исходник по пути `/podtest-source` только для чтения.

Для объявления языка в ZIP используйте [`scripted_lua.json`](../docs/scripted-lua.md) и отдельный Containerfile в `build/<language-code>/`. Временный образ удаляется после прогона; базовый образ остаётся в локальном кэше.

`standard/invoker.json` (для `lua/` поменяйте UUID и `state_dir`):

```json
{
  "invoker_id": "REPLACE_WITH_UUID",
  "state_dir": "/home/podtest/.config/podtest/standard/state",
  "podman_socket": "",
  "libpod_api_version": "REPLACE_WITH_SERVER_API_VERSION",
  "max_active_runs": 1,
  "run_timeout_seconds": 300
}
```

Пустой `podman_socket` использует `$XDG_RUNTIME_DIR/podman/podman.sock`. Standard и Lua в текущей сборке по одному слоту на процесс; увеличение `max_active_runs` не превращает один worker в параллельный. Для масштабирования добавляйте узлы/экземпляры с отдельным состоянием и идентичностью. При нескольких экземплярах **одного** формата на одном узле нужны дополнительные unit и конфиги; поставляемый шаблон задаёт один экземпляр каждого формата на пользователя.

`standard/invoker.env`:

```dotenv
PODTEST_NATS_URL=nats://127.0.0.1:14222
PODTEST_CONTROL_ENDPOINT=127.0.0.1:17443
PODTEST_CONTROL_CA=/home/podtest/.config/podtest/standard/control-ca.crt
PODTEST_CONTROL_CERT=/home/podtest/.config/podtest/standard/client.crt
PODTEST_CONTROL_KEY=/home/podtest/.config/podtest/standard/client.key
PODTEST_ARTIFACT_ORIGIN=https://127.0.0.1:19000
PODTEST_ARTIFACT_CA=/home/podtest/.config/podtest/standard/s3-ca.crt
PODTEST_STANDARD_SH_IMAGE_ID=REPLACE
PODTEST_STANDARD_JS_IMAGE_ID=REPLACE
```

При необходимости дополните `PODTEST_TESTLIB_IMAGE_ID`, `PODTEST_STANDARD_CPP23_IMAGE_ID`, `PODTEST_STANDARD_PYTHON314_IMAGE_ID`. В `lua/invoker.env` замените пути на `lua/`, включите Shell и добавьте:

```dotenv
PODTEST_LUA_RUNNER=/home/podtest/.local/bin/podtest-lua-runner
PODTEST_LUA_LIBRARIES=REPLACE_WITH_COLON_SEPARATED_ABSOLUTE_PATHS
```

Получите пути **на узле, где runner будет исполняться**, включая динамический загрузчик:

```sh
ldd "$HOME/.local/bin/podtest-lua-runner"
ldd "$HOME/.local/bin/podtest-lua-runner" |
  awk '$2 == "=>" && $3 ~ /^\// {print $3} $1 ~ /^\// {print $1}' | paste -sd:
```

Если `ldd` сообщает `not found`, сначала установите совместимые библиотеки. Не монтируйте в Lua sandbox целые каталоги вместо списка требуемых файлов.

Для `grader.env` перенесите из `artifacts.env` только `DATABASE_URL`, `S3_URL`, `S3_BUCKET`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `SSL_CERT_FILE` и добавьте `GRADER_IMAGE_ID=…`. Grader не нужен для обычной проверки посылок. Автоматический запуск Grader рассчитывает preview; изменение публичного scoreboard требует явной публикации менеджером.

## 3. Подготовка перед запуском

- Проверьте OIDC, сертификаты, DNS, образы, API-версию Podman и права на конфиги. `REPLACE` не должно остаться ни в одном установленном файле.
- Для существующей системы — окно обслуживания и резервная копия по разделу 6. Перед работой на существующем dev-стенде уточните его имя проекта и список контейнеров; не запускайте второй проект на тех же портах и не заменяйте dev credentials production-файлами, пока не готовы перенести данные.
- Не запускайте одновременно старый transient Invoker и новый постоянный экземпляр, если они используют одну идентичность или один `state_dir`. Два процесса Standard/Lua должны быть видны как две разные регистрации.

## 4. Ручная установка

На узле приложения, от сервисного пользователя, с checkout нужного SHA в `~/podtest`, установленной конфигурацией и подготовленным `$RELEASE_DIR`:

```sh
cd "$HOME/podtest"
umask 077
install -d -m 0700 "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 "$RELEASE_DIR/backend" "$HOME/.local/bin/backend"
install -m 0644 deploy/podtest-stack.service deploy/podtest-artifacts.service \
  deploy/podtest-grader.service "$HOME/.config/systemd/user/"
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

`podtest-stack.service` вызывает `deploy/up.sh`: ждёт БД, применяет миграции Podtest и OpenFGA, настраивает бакет и модель доступа, пересоздаёт API, worker и Nginx. Для разового запуска без unit используйте ту же команду из его `ExecStart` (с `PODTEST_DEV_DIR` из примера, абсолютным путём к env-файлу и `PODTEST_SKIP_BUILD=1`); не управляйте одним проектом одновременно обоими способами.

На каждом execution-узле установите шаблон из того же релиза, программы и конфиг. Пример для обоих форматов; на узле только Standard не ставьте Lua runner, не создавайте Lua state и не включайте Lua unit:

```sh
umask 077
install -d -m 0700 "$HOME/.local/bin" "$HOME/.config/systemd/user" \
  "$HOME/.config/podtest/standard/state" "$HOME/.config/podtest/lua/state"
install -m 0755 "$RELEASE_DIR/podtest-invoker" "$RELEASE_DIR/podtest-lua-runner" "$HOME/.local/bin/"
install -m 0644 ./deploy/podtest-execution@.service "$HOME/.config/systemd/user/"
systemctl --user daemon-reload
systemctl --user enable --now podman.socket
"$HOME/.local/bin/podtest-invoker" check "$HOME/.config/podtest/standard/invoker.json"
"$HOME/.local/bin/podtest-invoker" check "$HOME/.config/podtest/lua/invoker.json"
systemctl --user enable --now podtest-execution@standard.service podtest-execution@lua.service
```

`check` занимает тот же lock, что и worker: запускайте только для остановленного экземпляра. Он проверяет хост и Podman, а не выполнение задания; его успешное завершение не заменяет smoke. Диагностическая команда `serve-diagnostics` очередь не читает. Начальная строка `container_sweep … execution_ready:false` сама по себе не признак отказа `serve-standard`/`serve-lua`: смотрите heartbeat и результат посылки.

## 5. Установка и обновление через Ansible

Для релиза используйте [скомплектованную и проверенную SHA-пару](release/README.md).
Для раздельных узлов см. также [защищённый профиль NATS](NATS_PROTECTED.md).

[`ansible/deploy.yml`](ansible/deploy.yml) реализует установку **на подготовленные хосты**: не создаёт пользователей, не выпускает PKI, не конфигурирует сетевые туннели и внешний TLS/OIDC, не делает бэкап за оператора. Использует `ansible-core` без внешних коллекций. Запуск SSH — от rootless пользователя; не добавляйте `--become` для Compose/Invoker. На controller должен быть проверенный комплект релиза из раздела 2.1. Backend-бинарник и SHA `podtest_revision` обязаны относиться к одному релизу. При обновлении сначала выполните раздел 6, включая остановку прежних Invoker/Grader и бэкап.

```sh
python3 -m venv ~/.venvs/podtest-ansible
. ~/.venvs/podtest-ansible/bin/activate
python -m pip install 'ansible-core>=2.19,<2.21'
umask 077
mkdir -p deploy/ansible/site
cp deploy/ansible/inventory.example.yml deploy/ansible/site/inventory.yml
```

В inventory заполните SSH-узлы, URL репозитория, оба полных SHA и `release_dir` на controller. Для одного хоста одна запись `app` входит в обе группы. Для разнесения оставьте `app` в `podtest_stack`, добавьте worker-узлы в `podtest_invokers` и задайте им `invoker_formats: [standard]`, `[lua]` или оба. В `invoker_images` перечислите используемые образы по digest из манифеста. При `podtest_grader: true` заранее загрузите его образ на узел стека. Проверяйте контейнерные ID **на целевых узлах**, а не в чужом Podman storage.

В `deploy/ansible/site/<inventory_hostname>/` положите файлы в структуре раздела 2.2 без каталогов `state/`; для приложения — `stack.env`, `artifacts.env`, `ca.crt`, `backend.crt`, `backend.key`, `minio/`, при необходимости `grader.env`; для workers — только каталоги форматов. Используйте Ansible Vault для секретных исходных файлов (`ansible-vault encrypt …` и `--ask-vault-pass` при запуске); на узле systemd/Compose читают уже расшифрованные файлы с правами `0600`. `site/` игнорируется Git, но это не замена Vault, ограничению доступа и резервному копированию. Не выводите env, секреты или diff конфигов в CI-лог.

```sh
INV=deploy/ansible/site/inventory.yml
PLAY=deploy/ansible/deploy.yml
ansible-inventory -i "$INV" --graph
ansible -i "$INV" all -m ansible.builtin.ping
ansible-playbook -i "$INV" "$PLAY" --syntax-check
# Только после подтверждения окна и наличия резервной копии при обновлении:
ansible-playbook -i "$INV" "$PLAY" -e maintenance_confirmed=true --ask-vault-pass
```

Если исходные файлы не зашифрованы, уберите `--ask-vault-pass`. Playbook загружает проверенные OCI-архивы вместо пересборки и перезапускает сервисы, даже если SHA не изменился. При ручной установке сначала выполните те же проверки комплекта и образов. `serial: 1` ограничивает обновление execution-узлов, но не гарантирует непрерывную проверку: миграции и остановка стека выполняются в окне. Для вывода формата/хоста из эксплуатации явно выполните `systemctl --user disable --now podtest-execution@lua.service` (или `@standard`); простое удаление из inventory не отключает прежнюю службу. `--check`/`--syntax-check` не проверяют совместимость пакетов, миграций или рантаймов.

## 6. Обновление, бэкап и откат

**Пределы контеста.** Перед обновлением выполните аудит на PostgreSQL под ролью только для чтения:

```sql
SELECT contest_id, 'attached_tasks' AS dimension, count(*) AS actual, 250 AS supported
FROM contest_problems WHERE detached_at IS NULL GROUP BY contest_id HAVING count(*) > 250
UNION ALL
SELECT contest_id, 'active_participants', count(*), 5000
FROM contest_participants WHERE status = 'active' GROUP BY contest_id HAVING count(*) > 5000
ORDER BY contest_id, dimension;
```

Превышения не исправляются автоматически. Новые прикрепления или активации сверх предела отклоняются; рейтинг такого контеста возвращает `409 scoreboard_contest_limit` вместо неполных мест. Согласуйте с менеджером, какие задачи снять или каких участников деактивировать, не удаляя историю. Запрос предназначен для операторов, не для показа участникам.

**Publisher JetStream.** До миграции остановите старые процессы `worker`: они не учитывают резерв публикации. После запуска новых проверяйте журнал `judging outbox health` (`oldest_seconds`, `expired_reservations`), ошибки отправки и `judging publish latency` на уровне debug. При откате сначала остановите новый publisher: старый подберёт ещё не подтверждённые строки по `published_at IS NULL` с тем же `Nats-Msg-Id`. Stream и durable consumers не сбрасывайте.

Перед переходом на атомарную публикацию Grader проверьте старые завершённые `publish`, для которых не был создан снимок. Запрос только читает данные:

```sql
SELECT g.id, g.contest_id, g.contest_problem_id, g.finished_at,
       c.current_score_publication_id
FROM grader_runs g
JOIN contests c ON c.id = g.contest_id
WHERE g.mode = 'publish' AND g.status = 'completed'
  AND NOT EXISTS (SELECT 1 FROM score_publications p WHERE p.grader_run_id = g.id)
ORDER BY g.finished_at;
```

Не перепубликовывайте найденные запуски автоматически: старый расчёт может вытеснить более свежие оценки. Менеджер должен сверить текущий снимок и решить, нужен ли новый расчёт или явная публикация найденного запуска.

1. **До окна:** проверьте совместимость Backend ↔ Invoker и изменения `proto/`, миграций, образов, рантаймов, OpenFGA и Podman API. Прогоните новый релиз на тестовом узле. Сохраните предыдущие SHA, бинарники, образы, env и сертификаты. Не совмещайте обновление приложения с major upgrade PostgreSQL или других хранилищ без собственного плана восстановления.
2. **Закройте приём** на внешнем прокси (страница обслуживания для пользователей) и дождитесь окончания активных запусков, если это возможно. Не включайте `JUDGING_NO_INVOKER=true` в качестве паузы: он переводит попытки в ошибку, а не замораживает очередь. Запишите число ожидающих/активных заданий и отметьте проблемные попытки. Остановите Invoker и Grader на всех соответствующих узлах, затем artifact-control и стек. Не удаляйте журналы Invoker. Принудительно прерванные активные попытки восстанавливаются по аренде/журналам; сначала дайте системе это сделать.

   ```sh
   # На execution-узлах: перечислите только реально установленные экземпляры.
   systemctl --user stop podtest-execution@standard.service podtest-execution@lua.service
   # На узле приложения: сначала host-процессы, затем Compose.
   systemctl --user stop podtest-grader.service podtest-artifacts.service
   systemctl --user stop podtest-stack.service
   ```

   Если проект запущен вручную, остановите его `podman-compose` с **теми же** `-p`, `--env-file`, `-f`, что использовались при запуске. Не используйте `down -v`, `volume prune` или очистку рабочего каталога вместо остановки.

   Перед экспортом убедитесь, что `podman ps --filter label=com.docker.compose.project=podtest` не показывает работающих контейнеров стека, включая сервисы из локального overlay.

3. **Согласованная копия:** когда все писатели остановлены, скопируйте тома PostgreSQL, MinIO, NATS JetStream, OpenFGA SQLite и `fga-config`, а также журналы/состояние остановленных Invoker, конфиги и данные TLS/OIDC, необходимые для восстановления. Копии с ключами и исходниками храните зашифрованно, вне узла. Проверьте фактические имена томов в `podman volume ls` (в примере `podtest_*`). Пример физической копии на том же типе системы:

   ```sh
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

   В дополнение можно хранить логический `pg_dump`; отдельно от остального снимка он не восстанавливает согласованность SQL, blobs, очереди и ролей. Проверьте восстановление на изолированном проекте, не импортируйте tar в работающие тома.

4. **Установка:** вручную переключите checkout на новый SHA (чистое дерево), соберите/загрузите образы и замените хостовые бинарники комплектом релиза. Выполните раздел 4; для уже включённых unit после замены файлов используйте явные `start` после остановки, либо `restart`, если они всё ещё active (`enable --now` не перезапускает имеющийся процесс). Или запустите playbook из раздела 5. Не меняйте Compose project и `invoker_id`/`state_dir` во время обычного апгрейда. Если изменили overlay и существующие инфраструктурные контейнеры сохранили старые настройки портов/маунтов, в окне выполните `down` **без `-v`** старой конфигурацией и снова запустите новый стек.
5. **Проверка:** выполните раздел 7 через закрытый административный доступ/на staging. Открывайте внешний приём после проверки авторизации, артефактов, Standard, Lua (если включён) и Grader (если включён). Убедитесь, что backlog уменьшается. Rejudge ставит новую попытку на текущей закреплённой ревизии; он не заменяет старый протокол и не переключает контест на новую ревизию автоматически.

**Откат:** снова закройте приём и остановите процессы. Если база мигрировала, откат только образов допустим **лишь при подтверждённой совместимости** старого кода с новой схемой/моделью и очередью. Иначе восстановите согласованный снимок в **новые, пустые** тома прежнего релиза. Изменения после снимка не появятся в восстановленном экземпляре; перед переключением сохраните неудачный экземпляр отдельно для разбора и согласуйте потерю/перенос новых данных. Не запускайте рядом старых и восстановленных Invoker с одной идентичностью. Не смешивайте состояние Invoker и очередь разных моментов времени.

Для физического импорта сначала `sha256sum -c SHA256SUMS`. Для каждого **нового** целевого тома: `podman volume create "$new_volume"`, `podman volume import "$new_volume" "$backup/$name.tar"`, затем проверьте владельца и режим корня по `$name.owner` через `podman unshare stat`. Если отличаются, исправьте через `podman unshare chown UID:GID "$mount"` и `podman unshare chmod MODE "$mount"` на новом томе, где `$mount` получен через `podman volume inspect` **нового** тома. В частности, OpenFGA должен иметь право создать WAL рядом с SQLite. Запускайте восстановленный Compose с проектом, которому соответствуют имена новых томов; если меняете `-p`, измените его во всех связанных командах/unit и подготовьте соответствующий тег Nginx. Проверьте вход с прежним issuer, права владельца/менеджера, запрет доступа постороннему, исходники из MinIO и движение восстановленной очереди до переключения трафика.

## 7. Проверка и диагностика

### Быстрый dev-стенд для приёмки

Отдельный от production проект/узел. Если `8088` и loopback-порты заняты, не запускайте второй стек параллельно поверх рабочего; используйте отдельный хост или свой overlay. Используйте прежнее `-p`, если нужно сохранить данные уже существующего dev-стенда. Команды ниже рассчитаны на локальный Dex и одноразовые данные:

```sh
export PODTEST_DEV_DIR="$HOME/.config/podtest-dev"
export JUDGING_ENABLE_LUA=true          # убрать, если нужен только Standard
systemctl --user enable --now podman.socket
bash deploy/dev-invoker-config.sh
sh deploy/up.sh --dev -p podtest -f compose.dev-invoker.yaml
curl -fsS http://localhost:8088/api/v1/health/ready
```

Настройте artifact-control и Invoker по разделу 2: dev helper создаёт `ca.crt`, `backend.*`, `minio/`, `invoker.*`, `invoker.json` и `state/`, но не устанавливает сервисы и не создаёт вторую идентичность для Lua. В `artifacts.env` для dev используйте значения БД/S3 из `deploy/dev.env` с loopback-адресами из раздела 2.2. Для долговременного dev можно использовать шаблоны этого runbook с отдельным именем unit и путями, настроенными под dev; в частности, stack unit должен вызывать `deploy/up.sh --dev`, а artifact-control зависеть от этого dev stack. Не заменяйте текущий dev unit production unit с другим env. `PODTEST_SKIP_BUILD=1` допустим, если нужные образы уже собраны или загружены.

### Сквозной smoke

- API: `curl -fsS "$PUBLIC_URL/api/v1/health/ready"`, затем вход через реальный OIDC. Readiness не подтверждает работу Invoker.
- Standard: опубликуйте Standard v1 ZIP с `standard.json` и тестами, закрепите ревизию в тестовом контесте и отправьте эталон. Ожидается `accepted`, правильный балл и доступ менеджера к протоколу. На одноразовом dev: `python3 deploy/smoke-authoring.py --standard` (нужен `requests`). Скрипт создаёт записи и использует тестовый аккаунт Dex; не запускайте его с production URL.
- Lua: убедитесь, что `JUDGING_ENABLE_LUA=true` в API; создайте **новую** ревизию Scripted Lua, включите `posix_sh`, загрузите пакет, опубликуйте и **явно закрепите** её в контесте. Для примера `testProblems/ping.zip` и `testProblems/ping/solution.sh` ожидаются `accepted`/1 и `wrong_answer`/0 при замене `pong` на `nope`. `testProblems/` игнорируется Git: на чистый checkout перенесите fixture отдельно либо подготовьте свою задачу. `/ping` в этом примере — проверка HTTP-ответа через stdout, не сетевой сервер.
- Проверьте редактор и загрузку исходника файлом, видимость своего исходника участником, протокол менеджера и отсутствие доступа постороннего. Если включён Grader, проверьте preview и отдельно публикацию тестового scoreboard; Dex-скрипты `deploy/smoke-submissions.py`, `deploy/smoke-grader.py` предназначены для отдельного тестового стенда.

| Симптом | С чего начать |
|---|---|
| `This revision does not accept submissions.` | Проверьте `execution_available` текущей **закреплённой** ревизии, наличие пакета и языка. Если Lua опубликована с `execution_ready=false`, включите Lua, опубликуйте новую ревизию и явно переключите **Configure → Pinned revision**. Перезапуск не меняет опубликованную ревизию. |
| `testing_error` сразу после отправки | Проверьте `JUDGING_NO_INVOKER` в `backend-worker`, запуск с нужным overlay и формат ревизии. После исправления отправьте заново или выполните Rejudge. |
| Попытка висит в `queued` | Сверьте SHA `backend` в Compose и хостового `backend invoker-artifacts`; проверьте публикацию outbox, доставку и ACK в JetStream, а также стадии Claim по журналам. Stream `PODTEST_JUDGING`, durable `podtest-standard` (`podtest.judging.jobs.v1`) и `podtest-scripted-lua` (`podtest.judging.lua.v1`). Не сбрасывайте stream или consumer для диагностики. |
| Потеря heartbeat, mTLS/Claim ошибки | Проверьте статус/журналы units, разные UUID, совпадение UUID/CN, свежесть heartbeat, доступность порта и сертификаты. В `invokers` ожидаются свежие регистрации `{standard}` и `{scripted_lua}`; capacity может временно стать нулевой при работе. |
| Не скачиваются исходник или пакет / `403` от S3 | Проверьте точное совпадение origin, SAN/CA, время на всех узлах, доступность MinIO. Не публикуйте полный presigned URL в логах. |
| Упал Lua или контейнеры не стартуют | Проверьте `PODTEST_LUA_LIBRARIES`, bwrap и namespaces, Podman socket/API, rootless cgroups, дисковое место и ID доверенных образов. Не обходите sandbox привилегиями. |

Команды наблюдения (на соответствующих хостах, без вывода env и ключей):

```sh
systemctl --user status podtest-stack podtest-artifacts
journalctl --user -u podtest-execution@standard -u podtest-execution@lua -n 100 --no-pager
journalctl --user -u podtest-artifacts -u podtest-grader -n 100 --no-pager
podman logs --tail 100 podtest_backend-worker_1
podman exec podtest_postgres_1 psql -U podtest -d podtest -c \
  'SELECT id,capabilities,capacity,clock_timestamp()-last_heartbeat AS age FROM invokers;'
```

При зависшей **старой** попытке после починки сначала подтвердите `accepted` на новой. Если старое сообщение уже ACK/TERM и попытка осталась `queued`, менеджер может отменить её и запустить Rejudge или попросить участника переслать решение. Не редактируйте таблицы аренды вручную и не переотправляйте содержимое outbox вслепую.
