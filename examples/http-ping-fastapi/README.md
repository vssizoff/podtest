# HTTP Ping на FastAPI

Пример задачи `scripted_lua` использует обычный образ Python 3.12 (`python:3.12-slim`) и устанавливает зависимости во время сборки временного образа. `scripted_lua.json` объявляет язык `python_fastapi`, а Containerfile из пакета:

1. копирует `requirements.txt`;
2. выполняет `RUN python -m pip install -r requirements.txt`;
3. копирует `check_ping.py`.

Проверка загружает посылку как Python-файл, делает HTTP-запросы к ASGI-приложению через FastAPI `TestClient` и передаёт результат в `runner.lua` через stdout. Отдельный образ с заранее установленным FastAPI не нужен: Invoker собирает его на основе закреплённого по digest образа `python:3.12-slim`.

Готовый `http-ping-fastapi.zip` ссылается на `docker.io/library/python@sha256:…` — registry-ref без тега, закреплённый по digest. Для автоматической загрузки `docker.io` должен быть разрешён в `PODTEST_LUA_REGISTRIES` на Lua Invoker, а сборка должна иметь сеть (`PODTEST_LUA_BUILD_NETWORK=private` по умолчанию):

```dotenv
PODTEST_LUA_REGISTRIES=mirror.gcr.io,docker.io
```

Если `docker.io` недоступен или не разрешён, пересоберите пакет с зеркалом, например `mirror.gcr.io/library/python@sha256:…`. Пересобрать пакет можно из этого каталога:

```sh
python3 package.py http-ping-fastapi.zip
```

Если подходящий образ уже установлен на всех Lua Invoker, передайте его локальный ID первым аргументом перед именем ZIP:

```sh
python3 package.py "$(podman image inspect --format '{{.Id}}' mirror.gcr.io/library/python:3.12-slim)" http-ping-fastapi.zip
```

`runtime.Containerfile` позволяет заранее собрать локальный базовый образ с теми же зависимостями, если нужно избежать установки пакетов при каждой сборке:

```sh
podman build -f runtime.Containerfile -t localhost/python-fastapi-base .
```

Затем укажите ID полученного образа при сборке ZIP.

На стенде с включёнными Lua и собственными образами создайте черновик **Scripted Lua**, сохраните `statement.md` как условие, загрузите `http-ping-fastapi.zip` и нажмите **Validate and publish**. Закрепите ревизию в контесте и отправьте `solution.py` на языке **Python 3.12 (FastAPI)**. Ожидается `accepted` и 1 балл при максимуме задачи 1. Если изменить `pong` на `nope`, ожидается `wrong_answer` и 0 баллов. [Формат пакета](../../docs/scripted-lua.md)
