# Диагностика

Сначала определите уровень сбоя:

1. **Публикация** — ZIP или настройки не прошли проверку.
2. **Исполнение** — `runner.lua` или контейнер упали, попытка получила
   `testing_error` / `timeout`.
3. **Логика проверки** — прогон завершился, но вердикт или балл не тот.
4. **Стенд** — не работает Invoker, Podman, Bubblewrap или образ.

## 1. Где смотреть

| Источник | Что даёт |
|---|---|
| Карточка попытки | статус, вердикт, балл, тесты, подгруппы |
| `GET /submissions/{id}/attempts` | для менеджера: тесты, подгруппы, артефакты |
| Артефакт `runner_log` | вывод `print`, ошибки Lua, финальная строка runner |
| Лог Invoker | ошибки образа, Podman, bwrap, RPC, сборки Containerfile |
| `podman ps -a`, `podman images` | зависшие контейнеры и образы |

Финальная строка `runner.log` выглядит так:

```text
Lua exit status 0, 3 test verdicts, problem score supplied: true
```

Она сразу отвечает на главные вопросы: завершился ли Lua, сколько вердиктов
записано и был ли `problem_score`.

## 2. Ошибки публикации

| Сообщение | Причина | Что делать |
|---|---|---|
| `save a statement and enable at least one language before publishing` | нет условия или языка | сохраните условие и включите язык |
| `upload an execution package before publishing` | ZIP не загружен | загрузите пакет |
| `ZIP must contain a non-empty runner.lua at its root` | нет `runner.lua` в корне | добавьте непустой файл |
| `podtest-manifest.json is reserved; remove it from the uploaded ZIP` | служебный файл в авторском ZIP | удалите его |
| `archive must contain unique relative regular files within size limits` | битый ZIP, symlink, дубликат, слишком большой файл | проверьте `unzip -l`, уберите symlink'и и лишние файлы |
| `scripted_lua.json must be a UTF-8 JSON object up to 64 KiB with version and languages` | не JSON, не UTF-8, больше 64 КиБ, лишние поля | проверьте `python3 -m json.tool` |
| `scripted_lua.json requires version 1 and 1–16 custom languages` | неверная версия или число языков | исправьте `version` и массив |
| `invalid language code "…"` | код не соответствует `[a-z][a-z0-9_-]{0,31}` | используйте строчные буквы, цифры, `_`, `-` |
| `duplicate language "…"` | один код объявлен дважды | уберите дубликат |
| `language "…" is already enabled on the draft; remove it there to use scripted_lua.json` | код включён и в черновике, и в пакете | удалите язык из настроек черновика |
| `language code "…" is reserved for a built-in language` | код занят встроенным языком | выберите другой код |
| `provide a full local image ID or registry image pinned by digest` | тег вместо ID/digest или относительный `argv[0]` | укажите `sha256:<64 hex>` или `host/path@sha256:<64 hex>` |
| `Containerfile must start with FROM $BASE and supports only COPY and RUN instructions` | неверный первый `FROM`, `ADD`, `ENV`, второй `FROM` или пустой `RUN` | оставьте `FROM`, `COPY` и однострочные `RUN` |
| `missing or empty build/<code>/Containerfile` | указан несуществующий файл | проверьте путь относительно `build/<code>/` |
| `invalid or missing build/<code>/<file> (limit 1 MiB per file, 3 MiB total)` | нет файла `COPY` или превышен размер | добавьте файл, уменьшите размер |
| `runner.lua exceeds 256 KiB` | слишком большой сценарий | сократите `runner.lua` |
| `custom Lua images are not enabled on this deployment` | нет `JUDGING_ENABLE_LUA_IMAGES=true` | включите переменную на Backend |
| `language "…" has no Lua runtime` | код есть в языках, но нет записи в `lua_runtimes` | добавьте язык в `scripted_lua.json` |
| `revision is not a draft` | попытка изменить опубликованную ревизию | создайте новый черновик |

### `scripted_lua.json` и языки

- Файл объявляет собственные языки, но **удаляется** из bundle при публикации.
  В рантайме его нельзя прочитать через `workspace_read`.
- Код языка нельзя дублировать в настройках черновика и в пакете.
- Встроенные коды: `posix_sh`, `javascript`, `cpp23`, `python314`, `python3`,
  `cpp17`, `java17`.
- Для собственного языка `image` должен быть полным ID или registry-ref с
  digest. Тег `:latest` не принимается.

## 3. Публикация прошла, но посылка получает `testing_error`

`testing_error` — это `error` попытки, а не вердикт решения. Причины делятся на
две группы.

Если ошибка появляется сразу после отправки, у попытки нет артефактов, а в логе
Invoker есть `cannot resolve Lua image ...: LuaRegistryNotAllowed`, значит
registry-хост из `image` не входит в `PODTEST_LUA_REGISTRIES`. Валидация и
публикация при этом проходят: allowlist проверяется только во время исполнения.
Добавьте хост в переменную, например
`PODTEST_LUA_REGISTRIES=mirror.gcr.io,docker.io`, перезапустите Invoker и
нажмите **Rejudge** для попытки.

### 3.1. Ошибка в `runner.lua`

| Симптом в `runner.log` | Причина | Решение |
|---|---|---|
| `module is not allowlisted` | `require` не `judge.runtime` | используйте только `require('judge.runtime')` |
| `operation requires a scheduled coroutine` | вызов API из пользовательской корутины | вызывайте из основного скрипта или `judge.spawn` |
| `invalid container handle` | хэндл вне `1…8`, закрыт или не число | проверяйте `tonumber`, не закрывайте дважды |
| `invalid workspace path` | абсолютный путь, `..`, `\`, NUL, symlink, каталог | используйте относительный путь к регулярному файлу |
| `RPC request rejected` | ошибка на стороне Invoker: файл, образ, лимит, score | смотрите лог Invoker и причину ниже |
| `task limit` | больше 32 задач | сократите `spawn` |
| `task join deadlock` | задачи ждут друг друга | перестройте зависимости |
| `sleep must be 0..1000 ms` | `sleep` вне диапазона | используйте `0…1000` и цикл |
| `score must be nonnegative milli-points` | отрицательный балл | балл — целое `>= 0` |
| `runner: instruction limit` | больше 1 млн инструкций Lua | уберите тяжёлые циклы и посимвольную обработку |
| `runner: memory limit` | больше 8 МиБ heap | сократите таблицы и строки |
| `runner: output limit` | `print` больше 64 КиБ | печатайте меньше |
| `problem score supplied: false` в финальной строке | не вызван `judge.problem_score` | вызовите ровно один раз |
| `0 test verdicts` | не вызван `judge.test_verdict` | запишите хотя бы один тест |

`RPC request rejected` — общая ошибка транспорта. Реальную причину ищите в
логе Invoker:

| Причина в логе Invoker | Что значит |
|---|---|
| `invalid Lua container program` | для `posix_sh` файл пуст, больше 16 КиБ или содержит NUL; для собственного языка путь не `solution/source` |
| `LuaContainerLimit` | больше 8 запусков контейнеров |
| `InvalidLuaRuntime` / `LuaRuntimeNotFound` | неверный `argv` или нет языка в манифесте |
| `LuaRegistryNotAllowed` | хост не разрешён в `PODTEST_LUA_REGISTRIES` |
| `PodmanBuildFailed` | не собрался временный образ из Containerfile |
| `InvalidLuaResult` | неверный `id`, verdict или балл |
| `DuplicateLuaResult` | повтор `id` теста/подгруппы или второй `problem_score` |

### 3.2. Ошибка в результате

Прогон становится `infrastructure_error`, если:

- нет ни одного `test_verdict`;
- нет `problem_score`;
- `problem_score` вызван дважды;
- тестов или подгрупп больше 64;
- подгрупп больше, чем тестов;
- `id` повторяются;
- балл больше `Full score` контеста;
- `runner.lua` завершился с ненулевым кодом.

Проверьте финальную строку лога: `problem score supplied: false` или
`0 test verdicts` сразу указывают на причину.

> **Частая ошибка.** `problem_score` должен быть не больше `Full score`
> задачи. Если `Full score = 1`, а вы вызываете `problem_score(1000)`, всё
> верно. Если `Full score = 100`, а вы вызываете `problem_score(1000)`, это
> допустимо. Но `problem_score(100000)` при `Full score = 1` приведёт к отказу
> backend и `testing_error`, а не к обрезке балла.

## 4. Публикация прошла, но посылка получает `timeout`

`timeout` — истёк общий дедлайн запуска, а не тестовый вердикт. Типичные
причины:

- решение или `runner.lua` работает бесконечно;
- `runner.lua` ждёт `stdout_read`, а процесс не закрывает stdout;
- решение запускает фоновый процесс, который держит stdout открытым;
- launcher ждёт сеть, которой нет;
- `runner.lua` спит слишком долго.

Что проверить:

- нет ли `while true do end` без `judge.sleep` и без чтения;
- нет ли `sleep 3600` в shell-решении;
- не остаётся ли дочерний процесс после завершения основного;
- не ждёт ли Python/Node сетевой порт или внешний сервис.

Sandbox получает около 270 секунд при стандартном таймауте 300 секунд.
Если сработал sandbox-дедлайн, попытка обычно получает `testing_error`; если
успел сработать общий дедлайн — `timeout`. Не рассчитывайте на точное значение
в секундах.

## 5. Вердикт не тот, хотя решение кажется правильным

### Сравнение вывода

- `stdout_read` отдаёт **только stdout**. stderr отбрасывается и в
  `runner.log` не попадает, поэтому ошибку решения по нему не увидеть.
- Сравнение `==` побайтовое. Лишний пробел, `\r\n` вместо `\n`, отсутствующий
  или лишний перевод строки — уже `wrong_answer`.
- `echo` добавляет перевод строки; `printf` предсказуемее.
- Не предполагайте, что chunk из `stdout_read` равен строке. Это произвольная
  порция до 16 КиБ. Собирайте всё через `table.concat` и только потом
  сравнивайте.
- Если эталон читается из файла, проверьте его точные байты: BOM, финальный
  перевод строки, CRLF.

### Код возврата

Проверка `status == '0'` может дать `wrong_answer`, даже если stdout совпал.
Посмотрите `container_status` в `runner.log`. Частые коды:

| Код | Значение |
|---|---|
| `0` | успех |
| `1` | обычная ошибка shell/Python |
| `2` | ошибка использования или синтаксиса |
| `126` | файл нельзя выполнить |
| `127` | команда не найдена |
| `137` | SIGKILL: таймаут, OOM или лимит |
| `139` | segfault |

### Собственный язык

- Launcher должен печатать **только** протокол. Если решение печатает в
  stdout, протокол ломается. Перенаправляйте stdout решения, как в
  [примере](Lua-Examples).
- Если launcher ничего не напечатал, проверьте `argv`, наличие файлов,
  `COPY` и `status`. Часто причина — неверный путь к интерпретатору.
- Если решение импортируется, но функция не найдена, проверьте имя и
  `runpy.run_path`.
- Не создавайте файлы: root FS read-only. Для Python используйте `-B`, чтобы
  не появился `__pycache__`.
- Не открывайте сеть: её нет. HTTP-сервер, база данных и внешние API не
  заработают. Используйте in-process тесты (например, FastAPI `TestClient`).

### `posix_sh`

- В контейнер передаётся только текст скрипта через `/bin/sh -c`. Нет stdin,
  аргументов и файлов задачи.
- `$0` равен `podtest-solution`; других аргументов нет.
- Файл решения должен быть не больше 16 КиБ и без NUL, иначе
  `container_open` завершится ошибкой.
- `container_open('tests/expected.txt')` не читает файл, а **выполняет** его
  как shell-скрипт. Для чтения используйте `workspace_read`.
- Если нужно выполнить авторский сценарий, положите его в пакет и откройте по
  пути, например `harness/check.sh`.

## 6. Контейнер не стартует или падает сразу

| Симптом | Причина | Решение |
|---|---|---|
| `argv[0]` не найден | образ содержит другой путь, например `python3` вместо `python` | проверьте путь в образе |
| `image` не найден | ID в хранилище другого пользователя | соберите/загрузите образ от пользователя Invoker |
| registry 403/404 | хост не разрешён или digest неверен | добавьте хост в `PODTEST_LUA_REGISTRIES`, проверьте digest |
| сборка Containerfile падает | `FROM` не `$BASE`/не тот же image, `ADD`, `ENV`, файл вне `build/<code>/`, пустой `RUN` | оставьте `FROM`, `COPY` и однострочные `RUN` |
| `COPY` не находит файл | неверный путь или файл не в ZIP | проверьте структуру `build/<code>/` |
| зависимость отсутствует | `RUN` не установил её, а в базовом образе её нет | добавьте `RUN` с сетью, проверьте имя пакета и таймаут |
| `__pycache__`/`Permission denied` | root FS read-only | используйте `-B`, не пишите на диск |
| контейнер сразу выходит с `127` | неверная команда или путь | проверьте `argv` |
| контейнер сразу выходит с `1` | launcher/решение вернули ошибку | смотрите код и stdout |

Проверка образа вручную (от пользователя Invoker, в его rootless-хранилище):

```sh
podman run --rm --entrypoint /usr/local/bin/python <image-id> --version
podman run --rm --entrypoint /bin/sh <image-id> -c 'command -v python3; ls -l /usr/local/bin'
```

Проверка Containerfile локально. Авторский `FROM $BASE` — это псевдосинтаксис
Invoker'а, обычный `podman build` его не поймёт, поэтому подставьте реальный
ID:

```sh
IMAGE="$(podman image inspect --format '{{.Id}}' <image>)"
sed "s|^FROM .*|FROM $IMAGE|" build/<code>/Containerfile >/tmp/Containerfile
podman build -t local-test -f /tmp/Containerfile build/<code>
```

Но помните: в реальном прогоне сборка на Invoker идёт с сетью (`private` по
умолчанию) и только с файлами из `build/<code>/`; `COPY`-пути должны быть
относительными, а `RUN` не должен требовать интерактивного ввода или секретов.

## 7. Ошибки `workspace_read`

| Симптом | Причина |
|---|---|
| `RPC request rejected` при чтении | файла нет, это каталог, symlink или путь небезопасен |
| `nil` на первом вызове | файл пустой или offset уже равен размеру |
| прочиталась только часть | 16 КиБ за вызов; нужен цикл по offset |
| «кракозябры» | файл не UTF-8, а вы сравниваете как текст; читайте байты |
| смещение не совпадает | offset в байтах, а не в символах; для UTF-8 используйте `#chunk` |

Правильный цикл:

```lua
local parts, offset = {}, 0
while true do
  local chunk = judge.workspace_read('tests/expected.txt', offset)
  if chunk == nil then break end
  parts[#parts + 1] = chunk
  offset = offset + #chunk
end
local expected = table.concat(parts)
```

## 8. Ошибки стенда

| Симптом | Что проверить |
|---|---|
| все Lua-задачи падают | `JUDGING_ENABLE_LUA=true`; Invoker собран с `-Dlua-runner=true`; запущен `serve-standard` |
| `LuaWorkerNotBuilt` | бинарник собран без `-Dlua-runner=true` |
| `MissingLuaRunner` | не задан `PODTEST_LUA_RUNNER` |
| `MissingLuaLibraries` | не задан `PODTEST_LUA_LIBRARIES` |
| `StandardImagesNotConfigured` | не задан `PODTEST_STANDARD_SH_IMAGE_ID` |
| bwrap не запускается | `/usr/bin/bwrap`, user namespaces, `--disable-userns`, права пользователя |
| Podman недоступен | socket, rootless Podman, cgroups v2, квоты |
| образ не найден | хранилище пользователя Invoker, registry, digest |
| сборка образа не идёт | `PODTEST_LUA_BUILD_NETWORK=none`, нет DNS/egress, мал таймаут | разрешите `private`, проверьте сеть и `PODTEST_LUA_BUILD_TIMEOUT_SECONDS` |
| контейнеры остаются | worker убит; проверьте `podman ps -a` и журнал janitor |
| диск заполнен | состояние Invoker, кэш образов, `standard-runs` |

Не обходите sandbox привилегиями и не запускайте worker от root. Если
Bubblewrap не работает, чините окружение, а не отключайте проверку.

## 9. Быстрые локальные проверки

### ZIP

```sh
unzip -l task.zip
python3 -m json.tool scripted_lua.json >/dev/null
luac -p runner.lua
```

### Shell-решение

```sh
sh -c "$(cat solution.sh)" podtest-solution
printf 'exit=%s\n' "$?"
```

### Python-решение без контейнера

```sh
python3 -B solution.py
```

### Образ и Containerfile

```sh
podman image inspect --format '{{.Id}}' <image>
podman run --rm --entrypoint /usr/local/bin/python <image> --version
IMAGE="$(podman image inspect --format '{{.Id}}' <image>)"
sed "s|^FROM .*|FROM $IMAGE|" build/<code>/Containerfile >/tmp/Containerfile
podman build -t local-test -f /tmp/Containerfile build/<code>
```

### Стенд

```sh
bwrap --version
podman info --format '{{.Host.Security.Rootless}}'
systemctl --user list-units '*podtest*'
journalctl --user -n 100
```

## 10. Что приложить к обращению

Если проблема не решается, соберите:

- номер ревизии и язык;
- ZIP или его структуру (`unzip -l`);
- `runner.lua` и `scripted_lua.json`;
- вердикт, балл и статус попытки;
- `runner.log` (артефакт `runner_log`);
- лог Invoker вокруг запуска;
- вывод `podman info`, `bwrap --version`, `ldd podtest-lua-runner`;
- значения `PODTEST_LUA_*` без секретов;
- точное время попытки и `run_id`, если он есть в логе.

Не прикладывайте токены, ключи, пароли и содержимое чужих посылок.
