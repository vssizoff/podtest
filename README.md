# Podtest

Система индивидуальных соревнований по программированию. Архитектура описана в `backend_frontend_architecture.md`, публичный REST API — в `openapi/openapi.yaml`. Приоритеты и критерии приёмки собраны в [плане доработки](IMPLEMENTATION_PLAN.md).

**[Единая инструкция по развёртыванию и обновлению](deploy/DEPLOYMENT.md)** — ручная установка, Ansible, Standard/Lua Invoker, Grader, резервное копирование и откат.

## Локальный запуск

Нужны rootless Podman и `podman-compose`. Для удобства локального запуска Compose подставляет пароль PostgreSQL `podtest-local-db` и соответствующий `DATABASE_URL`, если переменные не заданы.

```sh
sh deploy/up.sh --dev
curl -fsS http://localhost:8088/api/v1/health/ready
```

Открывайте приложение по `http://localhost:8088`. Войдите через локальный Dex (`http://localhost:8088/dex`), используя `smoke@podtest.test` и пароль `podtest-local`. Dex доступен через Nginx: отдельный порт на хосте и запись в `/etc/hosts` не нужны. Тестовые credentials из `deploy/dev.env` и `deploy/dex.dev.yaml` предназначены для локальной разработки.

```sh
podman-compose --env-file deploy/dev.env -f compose.yaml -f compose.dev.yaml ps
podman-compose --env-file deploy/dev.env -f compose.yaml -f compose.dev.yaml logs backend-api backend-worker nginx
podman-compose --env-file deploy/dev.env -f compose.yaml -f compose.dev.yaml down
```

Скрипт запуска собирает образы, запускает инфраструктуру, выполняет одноразовые миграции PostgreSQL и OpenFGA, создаёт бакет и загружает модель авторизации. API и worker запускаются после успешного завершения этих команд. Поэтапный запуск учитывает поведение `podman-compose` 1.6, который передаёт завершившиеся контейнеры в `podman --requires`. Повторный запуск сохраняет данные в именованных томах.

В dev-профиле можно публиковать задачи Scripted Lua с собственными языками из ZIP. Для исполнения посылок используйте dev-стенд с Lua Invoker.

Не заменяйте dev-скрипт на `podman-compose up -d --force-recreate`: эта команда не загружает `deploy/dev.env` и может не запустить зависимости после миграций. Если уже запускали основной Compose напрямую, выполните `podman-compose down` без `-v`, затем `sh deploy/up.sh --dev`. Если порт 8088 занят другим Compose-проектом, сначала остановите именно этот проект.

## Dev-стенд с Invoker

Overlay `compose.dev-invoker.yaml` включает очередь проверки и сервис `podtest-artifacts`. PostgreSQL, NATS, mTLS artifact-control и HTTPS MinIO доступны на loopback хоста. Не запускайте одновременно обычный dev-стенд на том же порту `8088`.

```sh
export PODTEST_DEV_DIR="$HOME/.config/podtest-dev"
systemctl --user start podman.socket
bash deploy/dev-invoker-config.sh
if [ "$(systemctl --user show -p LoadState --value podtest-dev-artifacts.service)" = loaded ]; then
  systemctl --user disable --now podtest-dev-artifacts.service
fi
sh deploy/up.sh --dev -p podtest-dev -f compose.dev-invoker.yaml
```

После обновления Podman при ошибке `LibpodVersionMismatch` снова запустите `bash deploy/dev-invoker-config.sh` и выполните `systemctl --user restart podtest-dev-invoker.service`. Скрипт сверяет `libpod_api_version` с сервером по сокету из `invoker.json` и при необходимости обновляет это поле.

На новом хосте установите ReleaseSafe `podtest-invoker` в `$PODTEST_DEV_DIR/bin`. Invoker собирается с `-Dartifact-control=true -Dstandard-worker=true`. Детали сборки и параметры `serve-standard` описаны в `docs/deployment.md` репозитория Invoker. Пользовательский unit `podtest-dev-invoker` запускает `podtest-invoker serve-standard "$PODTEST_DEV_DIR/invoker.json"` с `invoker.env` из этого же каталога. При обновлении существующего dev unit уберите зависимость от `podtest-dev-artifacts.service` и выполните `systemctl --user daemon-reload`.

Compose запускает `podtest-artifacts` с настройками БД и S3 из `deploy/dev.env` и сертификатами из `$PODTEST_DEV_DIR`. Invoker использует `127.0.0.1:17443` для control, `https://127.0.0.1:19000` для MinIO, `invoker.crt` и `invoker.key` для mTLS, `ca.crt` для control и MinIO, `nats://127.0.0.1:14222` и зафиксированные локальные ID образов для Shell и JavaScript.

```sh
curl -fsS http://localhost:8088/api/v1/health/ready
curl --cacert "$PODTEST_DEV_DIR/ca.crt" -fsS https://127.0.0.1:19000/minio/health/ready
systemctl --user start podtest-dev-invoker.service
python3 deploy/smoke-authoring.py --standard
```

Smoke-тест через Dex и HTTP API публикует Standard ZIP, отправляет shell-решение и проверяет `accepted`, общий балл `1.000000` и результат теста. Созданные записи остаются в базе. Если npm-реестр недоступен, `PODTEST_NPM_REGISTRY` позволяет указать доверенное зеркало для сборки без изменения lockfile.

Если образы Backend и Nginx уже собраны или доставлены на хост, запустите `PODTEST_SKIP_BUILD=1 sh deploy/up.sh --dev -p <project>`. Скрипт выполнит миграции и проверки готовности без повторной сборки.

Для C++-чекеров testlib задайте `PODTEST_TESTLIB_IMAGE_ID` в `invoker.env`: это ID локального доверенного образа GCC с `g++` в `/usr/local/bin/g++`. Для решений на C++23 и Python 3.14 задайте `PODTEST_STANDARD_CPP23_IMAGE_ID` (можно использовать тот же образ GCC) и `PODTEST_STANDARD_PYTHON314_IMAGE_ID` (образ с `/usr/local/bin/python3.14`). Проверка исходного архива «Сгенерируй графы!» на всех трёх языках:

```sh
python3 deploy/smoke-authoring.py --polygon-graphs "$HOME/Downloads/gen-graph-3\$linux.zip"
```

Для остановки с сохранением данных:

```sh
systemctl --user stop podtest-dev-invoker.service
podman-compose -p podtest-dev --env-file deploy/dev.env -f compose.yaml -f compose.dev.yaml -f compose.dev-invoker.yaml down
```

## Запуск со своим OIDC

Скопируйте `.env.example` в `.env` и заполните пароль PostgreSQL, `DATABASE_URL`, ключи S3 и параметры OIDC. Не используйте локальное значение пароля `podtest-local-db` вне dev-среды. Укажите HTTPS origin в `PUBLIC_URL` и зарегистрируйте `${PUBLIC_URL}/auth/callback` в OIDC-провайдере. Для основного Compose настройте завершение TLS перед HTTP-портом Nginx и оставьте этот порт доступным только TLS-прокси. Запустите `sh deploy/up.sh`. Порты PostgreSQL, OpenFGA, NATS и MinIO остаются внутри сети Compose.

### Администрирование

Первый пользователь, успешно вошедший через OIDC, получает права администратора. При обновлении существующей базы выбирается пользователь с самой ранней сохранённой сессией. На новом стенде войдите под нужным аккаунтом до открытия доступа остальным пользователям.

В **Admin → Users** можно назначать администратора из уже входивших пользователей. В **Admin → Invokers** видны все Invoker с зарегистрированным heartbeat: `online` — свежий heartbeat и ненулевая ёмкость, `unavailable` — свежий heartbeat без доступной для планирования ёмкости, `offline` — heartbeat не обновлялся 30 секунд. Во вкладках **Courses**, **Contests** и **Problems** доступны полные списки, а в **Submissions** — посылки и общая длина очереди с временем самой старой ожидающей записи.

## Проверки

В **Theory** смена закреплённой ревизии существующего материала не изменяет видимость или позицию. Для них используйте отдельное действие **Edit attachment settings**.

На странице контеста в **Problems** можно закрепить опубликованную ревизию существующей задачи (**Attach problem**) или создать и сразу добавить задачу из полного Polygon ZIP (**Import and attach**). Требуется `problem.xml` в корне; ZIP до 64 МиБ сохраняется целиком в приватном хранилище. Один набор готовых тестов с C++-чекером testlib, стандартным вводом и выводом, без групп и явных баллов конвертируется в исполняемый Standard-пакет с JavaScript, GNU C++23 (`g++ -std=c++23`) и Python 3.14. Ранее опубликованные ревизии не меняются: для новых языков архив нужно импортировать заново. Остальные архивы импортируются для диагностики с указанием причины. Секции условия отображаются как текст, без рендеринга LaTeX.

Для пробной отправки выберите **Settings → Open**, разрешите самостоятельную регистрацию и сохраните настройки, затем нажмите **Join contest**. Посылку можно отправить из редактора кода или файлом (до 256 КиБ). В режиме `tests` участник видит только вердикты отдельных тестов; `summary` показывает итог, `hidden` скрывает результаты. Менеджер видит полный доступный протокол, а исходник виден владельцу посылки и менеджерам контеста.

Создавайте курсы, контесты и задачи во вкладке **Workspace**. В карточке задачи создайте Standard или Scripted Lua draft, сохраните условие, включите язык и загрузите ZIP до 16 МиБ с `standard.json` или `runner.lua` в корне. **Validate and publish** не меняет ревизии, уже закреплённые в контестах. Измените их явно через **Configure**. В **Theory** можно сохранить и явно закрепить ревизию Markdown/LaTeX с опциональным вложением до 8 МиБ.

### Lua и Grader

- Собственные языки можно описать в файлах ZIP: [формат пакета `scripted_lua`](docs/scripted-lua.md) и [пример HTTP Ping на FastAPI](examples/http-ping-fastapi/README.md).
- Lua-допуск включается при публикации с `JUDGING_ENABLE_LUA=true`. Для собственных языков обновите Backend и Lua Invokers, затем включите `JUDGING_ENABLE_LUA_IMAGES=true`. Автор может указать локальный ID или образ из настроенного registry по digest, аргументы запуска и необязательный Containerfile с `FROM`, `COPY` и `RUN`. Сборка образа выполняется с сетью (режим `PODTEST_LUA_BUILD_NETWORK`, по умолчанию `private`), поэтому `RUN` может устанавливать конкретные зависимости; таймаут задаётся `PODTEST_LUA_BUILD_TIMEOUT_SECONDS`. Скрипт вызывает `container_open('solution/source')`; Invoker запускает команду выбранного языка и монтирует исходник только для чтения по пути `/podtest-source`. Старые задачи с `posix_sh` сохраняют прежнее поведение. Настройки описаны в [инструкции развёртывания](deploy/DEPLOYMENT.md#23-invoker-и-grader).
- Для Standard и Lua используется общий durable `podtest-standard` на `podtest.judging.jobs.v1`. Чтобы один `serve-standard` исполнял оба формата, соберите Invoker с `-Dartifact-control=true -Dstandard-worker=true -Dlua-runner=true`, установите Bubblewrap и задайте `PODTEST_LUA_RUNNER` и `PODTEST_LUA_LIBRARIES` (разделённые двоеточием абсолютные пути зависимостей runner). Для `serve-standard` также нужны ID образов SH и JS.
- Grader запускается отдельно от Compose: используйте `deploy/podtest-grader.service` как пользовательский systemd unit на узле с rootless Podman. Установите Backend в `~/.local/bin/backend`, а в `~/.config/podtest/grader.env` (права `0600`) задайте `DATABASE_URL`, `S3_URL`, `S3_BUCKET`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, при необходимости `SSL_CERT_FILE`, и `GRADER_IMAGE_ID` — ID локально установленного доверенного Python-образа. Запускайте после миграций. Подключайте worker к PostgreSQL и MinIO по приватному маршруту; не публикуйте эти порты в интернет. Сервис не требует проброса сокета Podman в Backend.
- Включите **Grader trigger** при создании черновика. Добавьте `grader.py` в корень ZIP либо через **Edit package files**. При публикации скрипт сохраняется отдельно от пакета Invoker и привязывается к ревизии. Функция `grade(snapshot)` получает `run`, `participants` и `inputs` (ID посылки, попытки и участника, язык, итоговый вердикт и базовый балл). Она возвращает `{"scores": [{"participant_id": "…", "contest_problem_id": "…", "score": "0.75"}], "log": "…"}`; для каждого участника снимка нужно явно вернуть один балл. Исходники и тестовые ресурсы в снимок не входят. Python получает данные через stdin, без сети, capability-токена и учётных данных.
- Без `grader.py` используется встроенный максимум базовых баллов (ноль при отсутствии оценённой попытки); это не согласованная продуктовая политика. Автоматический запуск создаёт только preview. Менеджер может проверить его и опубликовать оценки отдельно. Таймаут аренды помечает запуск failed. На dev-стенде с запущенным worker этот сценарий проверяет `python3 deploy/smoke-grader.py`.
- `JUDGING_NO_INVOKER=true` сохраняет исходник исполняемой посылки, но завершает её с `testing_error` без исполнения.

Для явно запрошенного запуска Grader в режиме `publish` оценки, завершение запуска и переключение scoreboard фиксируются в одной транзакции. Preview не публикуется без отдельного действия менеджера.

```sh
go test ./...
go vet ./...
go build ./...
npm --prefix frontend ci
npm --prefix frontend run build
protoc -I proto --descriptor_set_out=/tmp/podtest.pb proto/podtest/invoker/v1/control.proto
```

`python3 deploy/smoke-authoring.py` проверяет работу с задачами и курсами на запущенном dev-стеке. Нужен пакет Python `requests`; тест оставляет в базе созданные записи с префиксом `Authoring smoke`.

Для проверки допуска задач к исполнению укажите URL отдельной тестовой базы PostgreSQL в `PODTEST_ADMISSION_TEST_DATABASE_URL` и запустите `go test ./internal/judging -run '^TestExecutionAdmission$' -count=1`. Тест применяет миграции и создаёт тестовые записи.

`deploy/smoke-submissions.py` проверяет REST и SSE под тремя локальными Dex-аккаунтами (`smoke`, `owner`, `unrelated`); одноимённые дополнительные тестовые записи Dex настройте на отдельном стенде. Аргумент с именем контейнера PostgreSQL разрешён только на одноразовом стенде: тест добавляет в БД результаты своей попытки. URL можно задать через `PODTEST_SMOKE_URL`.

Для согласованной резервной копии остановите запись и сохраните тома PostgreSQL, MinIO, JetStream, OpenFGA и конфигурации модели OpenFGA. При использовании `podman volume export` и `podman volume import` отдельно сохраните и восстановите владельца корня каждого тома. Для SQLite OpenFGA процессу нужен доступ на запись к каталогу БД, в том числе для создания WAL-файла. Сохраните прежний URL OIDC issuer для входа в существующие аккаунты. Проверьте на восстановленном стенде права менеджера и владельца посылки и скачивание исходников из MinIO.
