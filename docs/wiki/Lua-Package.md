# Формат пакета

Пакет задачи — ZIP до 16 МиБ. В корне обязателен `runner.lua`; для
собственных языков — `scripted_lua.json` и файлы `build/<code>/`. Условие
задачи хранится в черновике отдельно и в ZIP не входит.

## Минимальный пакет

```text
task.zip
└── runner.lua
```

Этого достаточно для `posix_sh`, если проверка умеет работать с одним
запуском посылки.

## Пакет с тестовыми файлами

```text
task.zip
├── runner.lua
└── tests/
    ├── expected.txt
    └── config.lua
```

Файлы `tests/…` читает `runner.lua` через `workspace_read`. Контейнер решения
их не видит.

## Пакет с собственным языком

```text
task.zip
├── runner.lua
├── scripted_lua.json
└── build/
    └── pycase/
        ├── Containerfile
        ├── launcher.py
        └── cases.tsv
```

`scripted_lua.json` — дескриптор языков. `build/<code>/Containerfile` —
рецепт временного образа. Остальные файлы в `build/<code>/` доступны только
инструкциям `COPY` этого Containerfile.

## Ограничения ZIP

| Ограничение | Значение |
|---|---|
| Размер ZIP | 16 МиБ |
| Количество файлов | до 2048 |
| Размер одного файла | до 32 МиБ |
| Суммарный размер распакованных файлов | до 68 МиБ |
| Путь | относительный, UTF-8, до 256 байт, до 32 компонентов |
| Тип | только регулярные файлы; symlink запрещены |
| Конфликты | файл и каталог с одним именем запрещены |

Дополнительно bundle отклоняет пути, которые нельзя представить в USTAR.
Зарезервированы:

- `manifest.json` — генерируется Backend;
- `solution/` — исходник посылки, не часть пакета;
- `podtest-manifest.json` — генерируется Backend.

`podtest-manifest.json` в авторском ZIP приводит к ошибке публикации.

## `runner.lua`

- Обязателен, лежит в корне ZIP.
- Не пустой, не больше 256 КиБ.
- Текст в UTF-8; исполняется как Lua 5.5 с именем `@runner.lua`.
- Пишется против **runner API v1**.
- Один и тот же файл используется для всех языков задачи.

Минимальный скелет:

```lua
local judge = require('judge.runtime')

local handle = assert(tonumber(judge.container_open('solution/source')))

local parts = {}
while true do
  local chunk = judge.stdout_read(handle)
  if chunk == nil then break end
  parts[#parts + 1] = chunk
end

local status
repeat
  status = judge.container_status(handle)
  if not status then judge.sleep(20) end
until status

judge.container_close(handle)

local ok = status == '0' and table.concat(parts) == 'hello\n'
judge.test_verdict('output', ok and 'accepted' or 'wrong_answer', ok and 1000 or 0)
judge.problem_score(ok and 1000 or 0)
```

Полный справочник — в [API runner.lua](Lua-API).

## `scripted_lua.json`

Необязательный файл в корне ZIP. Объявляет собственные языки. JSON должен быть
объектом без неизвестных полей; повторяющиеся коды языков отклоняются. UTF-8,
не больше 64 КиБ, `version: 1`, от 1 до 16 языков.

```json
{
  "version": 1,
  "languages": [
    {
      "code": "pycase",
      "title": "Python 3.12 (case runner)",
      "image": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "argv": ["/usr/local/bin/python", "-B", "/opt/launcher.py", "/podtest-source"],
      "containerfile": "Containerfile"
    },
    {
      "code": "nodecase",
      "title": "Node.js (case runner)",
      "image": "registry.example.org/team/node@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "argv": ["/usr/local/bin/node", "/opt/launcher.js", "/podtest-source"],
      "containerfile": "Containerfile"
    }
  ]
}
```

### Поля языка

| Поле | Обязательно | Правила |
|---|---|---|
| `code` | да | `[a-z][a-z0-9_-]{0,31}`, уникален в пакете и не совпадает со встроенными кодами |
| `title` | да | 1–100 символов после обрезки пробелов; показывается участнику |
| `image` | да | локальный ID `sha256:<64 hex>` / `<64 hex>` или registry-ref с `@sha256:<64 hex>` |
| `argv` | да | 1–16 строк, до 1024 байт каждая; первый элемент — абсолютный путь |
| `containerfile` | нет | путь относительно `build/<code>/`, до 100 символов; файл должен существовать |

Встроенные коды, которые нельзя использовать: `posix_sh`, `javascript`,
`cpp23`, `python314`, а также `python3`, `cpp17`, `java17`.

`image` не может быть тегом (`:latest`, `:1.2` и т.п.). Для локального образа
используйте полный ID из rootless-хранилища пользователя Invoker:

```sh
podman image inspect --format '{{.Id}}' localhost/my-runtime:example
```

Для registry-ref нужен полный адрес с хостом, путём и digest. Invoker скачает
образ только если хост разрешён в `PODTEST_LUA_REGISTRIES`.

### Что происходит при публикации

- Backend читает `scripted_lua.json`, проверяет языки и **удаляет файл из
  bundle**: в исполнение он не попадает.
- Коды языков добавляются в ревизию; после публикации они появляются в списке
  языков задачи.
- Записи `build/<code>/…` остаются в bundle и используются для сборки
  временного образа.
- Если язык с таким кодом уже включён в черновике, публикация завершится
  ошибкой. Уберите его из настроек черновика, чтобы объявить в пакете.

## `Containerfile` и `build/<code>/`

`containerfile` задаёт путь внутри `build/<code>/`. Если поле не указано,
используется сам `image` без сборки.

Пример:

```dockerfile
FROM $BASE
COPY requirements.txt /tmp/requirements.txt
RUN pip install --no-cache-dir -r /tmp/requirements.txt
COPY launcher.py /opt/launcher.py
COPY cases.tsv /opt/cases.tsv
```

Правила:

- `FROM $BASE` или `FROM <тот же image>`; ровно один `FROM`.
- От 1 до 32 инструкций `COPY <file> /<destination>`.
- Однострочные `RUN <command>` выполняются после `FROM` в указанном порядке.
- Другие инструкции (`ADD`, `ENV`, второй `FROM`) запрещены.
- `COPY` берёт файлы из `build/<code>/`; `..` и выход за каталог запрещены.
- Размер одного исходника — до 1 МиБ, суммарно — до 3 МиБ.
- Containerfile — UTF-8, до 16 КиБ, без NUL.
- Сборка идёт с сетью, поэтому `RUN` может скачивать конкретные зависимости;
  режим задаётся `PODTEST_LUA_BUILD_NETWORK` (`private` по умолчанию, `host`
  или `none`), таймаут — `PODTEST_LUA_BUILD_TIMEOUT_SECONDS`.
- Временный образ удаляется после прогона; базовый образ остаётся в кэше.

Зависимости можно устанавливать в `RUN` или заранее собрать готовый образ и
указать его ID в `image`. `Containerfile` задачи удобно использовать для
небольших файлов и установки зафиксированных версий пакетов поверх готового
образа.

### Важно про запуск

`argv` делится на entrypoint и аргументы:

```text
argv = ["/usr/local/bin/python", "-B", "/opt/launcher.py", "/podtest-source"]
        └── entrypoint ────────┘  └────────── аргументы ──────────────────┘
```

Исходник посылки **не добавляется автоматически**. Если launcher'у нужен
`/podtest-source`, передайте путь в `argv` или жёстко зашейте его в launcher.

Для собственного языка `container_open` принимает только `solution/source`.
Любой другой путь — ошибка. Для `posix_sh`, наоборот, можно открыть любой
регулярный файл пакета.

## Тестовые данные

`runner.lua` может читать любые файлы пакета через `workspace_read`. Это
удобно для эталонных ответов, конфигураций и таблиц тестов:

```text
tests/expected.txt
tests/cases.tsv
```

Но эти файлы **не попадают в контейнер решения**. Если launcher должен
прочитать тестовые данные, положите их в `build/<code>/` и скопируйте в образ:

```dockerfile
FROM $BASE
COPY launcher.py /opt/launcher.py
COPY cases.tsv /opt/cases.tsv
```

После этого launcher читает `/opt/cases.tsv` из образа. Чтобы изменить тесты,
отредактируйте `build/<code>/cases.tsv`, загрузите новый ZIP и опубликуйте
новую ревизию.

## Условие и Grader

- Условие (`statement.md`, Markdown/LaTeX) сохраняется в черновике, а не в ZIP.
- `grader.py` — отдельный необязательный файл в корне ZIP. Он сохраняется
  Backend отдельно от Lua-пакета и используется только при включённом
  **Grader trigger**. `grader.py` не участвует в исполнении `runner.lua`.
- `grader.py` должен быть непустым UTF-8-текстом до 256 КиБ и требует
  включённого режима Grader.

## Упаковка

Проверьте структуру и размеры:

```sh
unzip -l task.zip
du -h task.zip
```

Для пакета с собственным языком удобно подставлять ID образа скриптом:

```python
#!/usr/bin/env python3
import json
import sys
import zipfile
from pathlib import Path

image = sys.argv[1]
output = Path(sys.argv[2])
config = json.loads(Path("scripted_lua.json").read_text(encoding="utf-8"))
config["languages"][0]["image"] = image

with zipfile.ZipFile(output, "w", zipfile.ZIP_DEFLATED) as archive:
    archive.writestr(
        "scripted_lua.json",
        json.dumps(config, ensure_ascii=False, indent=2),
    )
    archive.write("runner.lua", "runner.lua")
    for path in Path("build").rglob("*"):
        if path.is_file():
            archive.write(path, path.as_posix())
```

```sh
IMAGE_ID="$(podman image inspect --format '{{.Id}}' localhost/my-runtime:example)"
python3 package.py "$IMAGE_ID" task.zip
```

Не добавляйте в ZIP symlink'и, служебные каталоги `.git`, `__pycache__` и
`podtest-manifest.json`.
