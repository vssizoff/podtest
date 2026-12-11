# Пакет задачи `scripted_lua`

Загрузите ZIP до 16 МиБ с `runner.lua` в корне. Сохраните условие в черновике отдельно от ZIP. Корневой `scripted_lua.json` позволяет описать собственные языки в файлах задачи. Если нужен встроенный `posix_sh`, включите его в настройках черновика.

## Языки в `scripted_lua.json`

```json
{
  "version": 1,
  "languages": [
    {
      "code": "python_custom",
      "title": "Python custom",
      "image": "registry.example.org/team/python@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "argv": ["/usr/local/bin/python", "-B", "/opt/launcher.py", "/podtest-source"],
      "containerfile": "Containerfile"
    },
    {
      "code": "python_alt",
      "title": "Python (alternate launcher)",
      "image": "registry.example.org/team/python@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "argv": ["/usr/local/bin/python", "-B", "/srv/launcher.py", "/podtest-source"],
      "containerfile": "Containerfile"
    }
  ]
}
```

- Дескриптор в UTF-8 занимает до 64 КиБ и содержит от 1 до 16 языков. `code` соответствует `[a-z][a-z0-9_-]{0,31}`. Коды уникальны и отличаются от кодов встроенных языков. `title` содержит до 100 символов после удаления пробелов по краям.
- `image` задаёт полный локальный ID образа, с префиксом `sha256:` или без него, либо ссылку на registry с `@sha256:`. Локальный образ должен быть доступен в хранилище пользователя Lua Invoker. Для загрузки по digest на Invoker задаётся `PODTEST_LUA_REGISTRIES`.
- `argv` содержит от 1 до 16 строк, до 1024 байт каждая. Первый элемент задаёт абсолютный путь к исполняемому файлу, остальные передаются как аргументы. `judge.container_open('solution/source')` запускает эту команду с исходником посылки по пути `/podtest-source`, доступному только для чтения.
- `containerfile` задаёт путь относительно `build/<code>/`. Опустите поле для запуска непосредственно из `image`. В этом примере Backend читает `build/python_custom/Containerfile`.

```text
runner.lua
scripted_lua.json
build/python_custom/Containerfile
build/python_custom/launcher.py
build/python_alt/Containerfile
build/python_alt/launcher.py
```

```Dockerfile
FROM $BASE
COPY launcher.py /opt/launcher.py
```

Для `python_alt` второй Containerfile копирует свой `launcher.py` в `/srv/launcher.py`. Зависимости можно установить во время сборки, например:

```Dockerfile
FROM $BASE
COPY requirements.txt /tmp/requirements.txt
RUN pip install --no-cache-dir -r /tmp/requirements.txt
COPY launcher.py /opt/launcher.py
```

`RUN` выполняется в контейнере сборки от root и с сетевым доступом; не передавайте в него секреты и не используйте непроверенные URL.

Containerfile в UTF-8 занимает до 16 КиБ. После `FROM $BASE` (или `FROM` с тем же `image`) допускаются инструкции `COPY <file> /<destination>` и однострочные `RUN <command>`; многостадийная сборка, `ADD`, `ENV` и другие инструкции не поддерживаются. Исходники `COPY` берутся из `build/<code>/`. Лимиты контекста составляют 1 МиБ на файл и 3 МиБ суммарно по инструкциям `COPY`. Invoker собирает временный образ с включённой сетью, поэтому `RUN` может скачивать конкретные зависимости из доверенных registry и пакетных репозиториев. Сетевой режим сборки задаётся на Invoker переменной `PODTEST_LUA_BUILD_NETWORK` (`private` по умолчанию, `host` или `none` для запрета сети), а таймаут — `PODTEST_LUA_BUILD_TIMEOUT_SECONDS` (по умолчанию 300). Для повторяемости фиксируйте версии пакетов и используйте доверенные источники.

## Валидация и публикация

Загрузите ZIP или сохраните файлы через **Edit package files**. Нажмите **Validate and publish**. `sh deploy/up.sh --dev` включает `JUDGING_ENABLE_LUA` и `JUDGING_ENABLE_LUA_IMAGES` по умолчанию. Для исполнения посылок нужен [Lua Invoker с поддержкой сборки образов](../deploy/DEPLOYMENT.md#23-invoker-и-grader).

Публикация добавляет объявленные в пакете языки в ревизию и делает их доступными для отправки решений после закрепления ревизии в контесте. При клонировании опубликованной ревизии языки из пакета берутся из файлов нового черновика. Для переноса языка из настроек черновика в пакет удалите его запись из настроек черновика, чтобы код не был объявлен дважды.

Готовый пример использует FastAPI `TestClient` и проверяет `GET /ping` и `GET /missing` внутри контейнера решения. [HTTP Ping на FastAPI](../examples/http-ping-fastapi/README.md)
