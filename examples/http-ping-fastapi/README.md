# HTTP Ping на FastAPI

Пример задачи `scripted_lua` объявляет язык `python_fastapi` в `scripted_lua.json`. Containerfile из пакета добавляет `check_ping.py` к базовому образу с FastAPI. Проверка загружает посылку как Python-файл, делает HTTP-запросы к ASGI-приложению через FastAPI `TestClient` и передаёт результат в `runner.lua` через stdout.

Из этого каталога соберите базовый образ и ZIP. Выполняйте сборку в rootless-хранилище пользователя Lua Invoker или доставьте тот же образ на узлы Lua Invoker.

```sh
podman build -f runtime.Containerfile -t localhost/podtest-fastapi:example .
python3 package.py "$(podman image inspect --format '{{.Id}}' localhost/podtest-fastapi:example)" http-ping-fastapi.zip
```

На стенде с включёнными Lua и собственными образами создайте черновик **Scripted Lua**, сохраните `statement.md` как условие, загрузите `http-ping-fastapi.zip` и нажмите **Validate and publish**. Закрепите ревизию в контесте и отправьте `solution.py` на языке **Python 3.12 (FastAPI)**. Ожидается `accepted` и 1 балл при максимуме задачи 1. Если изменить `pong` на `nope`, ожидается `wrong_answer` и 0 баллов. [Формат пакета](../../docs/scripted-lua.md)
