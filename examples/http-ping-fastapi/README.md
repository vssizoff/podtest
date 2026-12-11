# HTTP Ping на FastAPI

Пример задачи `scripted_lua` объявляет язык `python_fastapi` в `scripted_lua.json`. Containerfile из пакета добавляет `check_ping.py` к базовому образу с FastAPI. Проверка загружает посылку как Python-файл, делает HTTP-запросы к ASGI-приложению через FastAPI `TestClient` и передаёт результат в `runner.lua` через stdout.

Готовый `http-ping-fastapi.zip` ссылается на образ `tiangolo/uvicorn-gunicorn-fastapi` для `linux/amd64`, закреплённый по digest. В образе уже есть Python 3.11, FastAPI и HTTPX. Для автоматической загрузки `docker.io` должен быть разрешён в `PODTEST_LUA_REGISTRIES` на Lua Invoker. Пересобрать пакет можно из этого каталога:

```sh
python3 package.py http-ping-fastapi.zip
```

Если подходящий образ уже установлен на всех Lua Invoker, передайте его локальный ID первым аргументом перед именем ZIP. Для локальной сборки собственного образа есть `runtime.Containerfile`.

На стенде с включёнными Lua и собственными образами создайте черновик **Scripted Lua**, сохраните `statement.md` как условие, загрузите `http-ping-fastapi.zip` и нажмите **Validate and publish**. Закрепите ревизию в контесте и отправьте `solution.py` на языке **Python 3.11 (FastAPI)**. Ожидается `accepted` и 1 балл при максимуме задачи 1. Если изменить `pong` на `nope`, ожидается `wrong_answer` и 0 баллов. [Формат пакета](../../docs/scripted-lua.md)
