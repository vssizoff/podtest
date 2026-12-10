# Примеры

Ниже — готовые пакеты для типовых сценариев. Каждый пример можно скопировать
целиком: структура ZIP, `runner.lua`, условие и решение. Во всех примерах
используется **runner API v1** и Lua 5.5.

## Как проверять примеры

1. Создайте черновик **Scripted Lua** в Workspace → Problems.
2. Сохраните условие.
3. Для `posix_sh` нажмите **Enable language** и выберите `posix_sh`.
4. Загрузите ZIP или соберите его через **Edit package files**.
5. Нажмите **Validate and publish**.
6. Прикрепите опубликованную ревизию к контесту, задайте **Full score = 1**.
7. Отправьте правильное и неправильное решение, проверьте вердикт, балл и
   `runner.log`.

Для примеров с `Full score = 1` полный балл — `1000` тысячных.

---

## 1. Минимальный `posix_sh`: точный вывод

Самый маленький полезный пакет: один `runner.lua`, решение — shell-скрипт.

### Структура ZIP

```text
hello.zip
└── runner.lua
```

### `runner.lua`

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
  if status == nil then judge.sleep(20) end
until status ~= nil

judge.container_close(handle)

local output = table.concat(parts)
local ok = status == '0' and output == 'hello\n'

judge.test_verdict('hello', ok and 'accepted' or 'wrong_answer', ok and 1000 or 0)
judge.problem_score(ok and 1000 or 0)
print('status', status, 'bytes', #output)
```

### Условие

```markdown
Напечатайте ровно `hello` и перевод строки. Больше ничего не выводите.
```

### Решение

```sh
printf 'hello\n'
```

### Ожидаемый результат

| Решение | Вердикт | Балл |
|---|---|---|
| `printf 'hello\n'` | `accepted` | 1.000 |
| `printf 'hello'` | `wrong_answer` | 0.000 |
| `printf 'hello\n\n'` | `wrong_answer` | 0.000 |

`runner.lua` сравнивает байты точно, включая перевод строки. `status == '0'`
дополнительно требует успешного кода возврата.

---

## 2. Чтение эталона через `workspace_read`

Эталон лежит в пакете и недоступен решению. `runner.lua` читает его по частям
и сравнивает с выводом.

### Структура ZIP

```text
primes.zip
├── runner.lua
└── tests/
    └── expected.txt
```

### `tests/expected.txt`

```text
2
3
5
7
11
13
17
19
```

### `runner.lua`

```lua
local judge = require('judge.runtime')

local function read_all(path)
  local parts, offset = {}, 0
  while true do
    local chunk = judge.workspace_read(path, offset)
    if chunk == nil then break end
    parts[#parts + 1] = chunk
    offset = offset + #chunk
  end
  return table.concat(parts)
end

local function drain(handle)
  local parts = {}
  while true do
    local chunk = judge.stdout_read(handle)
    if chunk == nil then break end
    parts[#parts + 1] = chunk
  end
  return table.concat(parts)
end

local function wait_status(handle)
  while true do
    local status = judge.container_status(handle)
    if status ~= nil then return status end
    judge.sleep(20)
  end
end

local function first_difference(expected, actual)
  local limit = math.min(#expected, #actual)
  for i = 1, limit do
    if expected:sub(i, i) ~= actual:sub(i, i) then return i end
  end
  if #expected ~= #actual then return limit + 1 end
  return nil
end

local expected = read_all('tests/expected.txt')

local handle = assert(tonumber(judge.container_open('solution/source')))
local output = drain(handle)
local status = wait_status(handle)
judge.container_close(handle)

local ok = status == '0' and output == expected
local diff = first_difference(expected, output)
if diff then
  print('first difference at byte', diff)
  print('expected', #expected, 'bytes, got', #output, 'bytes')
end

judge.test_verdict('primes', ok and 'accepted' or 'wrong_answer', ok and 1000 or 0)
judge.problem_score(ok and 1000 or 0)
```

### Условие

```markdown
Напечатайте первые восемь простых чисел, каждое на отдельной строке,
в возрастающем порядке. Лишних строк и пробелов быть не должно.
```

### Решение

```sh
printf '2\n3\n5\n7\n11\n13\n17\n19\n'
```

### Что важно

- `read_all` корректно обрабатывает файл любого размера: `workspace_read`
  отдаёт не больше 16 КиБ за вызов.
- `nil` означает EOF, а не пустую строку. Пустой файл сразу даёт `nil`.
- Эталон читается до запуска контейнера: если файла нет, прогон упадёт с
  понятной ошибкой, не запуская решение.

---

## 3. Несколько тестов, подгруппы и вердикты

Решение печатает три строки. Проверка отдельно оценивает форму ответа и каждое
значение, записывает три теста и две подгруппы.

### Структура ZIP

```text
three-lines.zip
└── runner.lua
```

### `runner.lua`

```lua
local judge = require('judge.runtime')

local function drain(handle)
  local parts = {}
  while true do
    local chunk = judge.stdout_read(handle)
    if chunk == nil then break end
    parts[#parts + 1] = chunk
  end
  return table.concat(parts)
end

local function wait_status(handle)
  while true do
    local status = judge.container_status(handle)
    if status ~= nil then return status end
    judge.sleep(20)
  end
end

local function run_source()
  local handle = assert(tonumber(judge.container_open('solution/source')))
  local ok, output, status = pcall(function()
    local text = drain(handle)
    local code = wait_status(handle)
    return text, code
  end)
  judge.container_close(handle)
  if not ok then error(output) end
  return output, status
end

local output, status = run_source()

local lines = {}
if output ~= '' then
  if output:sub(-1) ~= '\n' then output = output .. '\n' end
  for line in output:gmatch('([^\n]*)\n') do
    lines[#lines + 1] = line
  end
end

local shape_ok = status == '0' and #lines == 3
judge.test_verdict('shape', shape_ok and 'accepted' or 'presentation_error', 0)

local sum_ok = lines[1] == 'sum=55'
local product_ok = lines[2] == 'product=3628800'
local reverse_ok = lines[3] == 'reverse=dlrow'

judge.test_verdict('sum', sum_ok and 'accepted' or 'wrong_answer', sum_ok and 300 or 0)
judge.test_verdict('product', product_ok and 'accepted' or 'wrong_answer', product_ok and 300 or 0)
judge.test_verdict('reverse', reverse_ok and 'accepted' or 'wrong_answer', reverse_ok and 400 or 0)

local arithmetic = (sum_ok and 300 or 0) + (product_ok and 300 or 0)
local strings = reverse_ok and 400 or 0

judge.subgroup_score('arithmetic', arithmetic)
judge.subgroup_score('strings', strings)

local total = arithmetic + strings
judge.problem_score(total)
print('lines', #lines, 'status', status, 'score', total)
```

### Условие

```markdown
Напечатайте ровно три строки:

    sum=55
    product=3628800
    reverse=dlrow

Порядок строк важен. Ничего кроме этих трёх строк не выводите.
```

### Решение

```sh
printf 'sum=55\nproduct=3628800\nreverse=dlrow\n'
```

### Ожидаемый результат

| Ситуация | Итоговый вердикт | Балл |
|---|---|---|
| всё верно | `accepted` | 1.000 |
| неверна только `reverse` | `wrong_answer` | 0.600 |
| только две строки | `presentation_error` | 0.000–0.600 |

Вердикт `shape` записывается первым. Если форма нарушена, итоговый вердикт
будет `presentation_error`, даже если отдельные значения совпали. Балл всегда
определяется `problem_score`, а не суммой вердиктов.

---

## 4. Собственный язык: Python-модуль и launcher

Задача просит реализовать функцию `normalize(items)`. Launcher внутри образа
загружает `/podtest-source`, запускает несколько случаев и печатает протокол
`CASE <id> ok|fail`. `runner.lua` разбирает протокол и выставляет баллы.

### Структура ZIP

```text
python-normalize.zip
├── runner.lua
├── scripted_lua.json
└── build/
    └── python_norm/
        ├── Containerfile
        └── launcher.py
```

### `scripted_lua.json`

```json
{
  "version": 1,
  "languages": [
    {
      "code": "python_norm",
      "title": "Python 3.12 (normalize)",
      "image": "sha256:REPLACE_WITH_LOCAL_IMAGE_ID",
      "argv": ["/usr/local/bin/python", "-B", "/opt/launcher.py", "/podtest-source"],
      "containerfile": "Containerfile"
    }
  ]
}
```

`image` замените на ID базового образа из rootless-хранилища пользователя Lua
Invoker. Подойдёт `docker.io/library/python:3.12-slim`. Команды ниже выполняйте
**на узле Invoker от имени пользователя Invoker**, иначе ID будет указывать на
образ в чужом хранилище:

```sh
podman pull docker.io/library/python:3.12-slim
podman image inspect --format '{{.Id}}' docker.io/library/python:3.12-slim
```

### `build/python_norm/Containerfile`

```dockerfile
FROM $BASE
COPY launcher.py /opt/launcher.py
```

### `build/python_norm/launcher.py`

```python
import contextlib
import io
import runpy
import sys

CASES = [
    ("empty", [], []),
    ("dupes", [3, 1, 3, 2, 1], [1, 2, 3]),
    ("negatives", [0, -1, 0, -1, 2], [-1, 0, 2]),
    ("already", [1, 2, 3], [1, 2, 3]),
]


def load_solution(path):
    try:
        with contextlib.redirect_stdout(io.StringIO()):
            namespace = runpy.run_path(path)
        return namespace.get("normalize")
    except Exception:
        return None


def run_case(normalize, values, expected):
    with contextlib.redirect_stdout(io.StringIO()):
        actual = normalize(list(values))
    return actual == expected


def main():
    normalize = load_solution(sys.argv[1])
    if not callable(normalize):
        print("CASE api fail")
        print("SUMMARY 1 0")
        return

    print("CASE api ok")
    total = 1
    passed = 1
    for name, values, expected in CASES:
        total += 1
        try:
            ok = run_case(normalize, values, expected)
        except Exception:
            ok = False
        if ok:
            passed += 1
        print(f"CASE {name} {'ok' if ok else 'fail'}")
    print(f"SUMMARY {total} {passed}")


if __name__ == "__main__":
    main()
```

Launcher перенаправляет stdout решения в никуда, чтобы посторонний `print` не
ломал протокол. Исключения в решении превращаются в `fail`, а не в падение
всего контейнера. `-B` в `argv` отключает `__pycache__`: корневая файловая
система контейнера доступна только для чтения.

### `runner.lua`

```lua
local judge = require('judge.runtime')

local CASES = { 'api', 'empty', 'dupes', 'negatives', 'already' }
local POINTS = 200

local function drain(handle)
  local parts = {}
  while true do
    local chunk = judge.stdout_read(handle)
    if chunk == nil then break end
    parts[#parts + 1] = chunk
  end
  return table.concat(parts)
end

local function wait_status(handle)
  while true do
    local status = judge.container_status(handle)
    if status ~= nil then return status end
    judge.sleep(20)
  end
end

local handle = assert(tonumber(judge.container_open('solution/source')))
local ok, output, status = pcall(function()
  local text = drain(handle)
  local code = wait_status(handle)
  return text, code
end)
judge.container_close(handle)
if not ok then error(output) end

if status ~= '0' then
  judge.test_verdict('launcher', 'testing_error', 0)
  judge.problem_score(0)
  print('launcher exited with', status)
  return
end

local seen = {}
for line in output:gmatch('([^\n]*)\n') do
  local name, result = line:match('^CASE%s+(%S+)%s+(%S+)$')
  if name then seen[name] = result end
end

local passed = 0
for _, name in ipairs(CASES) do
  local case_ok = seen[name] == 'ok'
  judge.test_verdict(name, case_ok and 'accepted' or 'wrong_answer', case_ok and POINTS or 0)
  if case_ok then passed = passed + 1 end
end

local score = passed * POINTS
judge.subgroup_score('api', seen.api == 'ok' and POINTS or 0)
judge.subgroup_score('cases', score - (seen.api == 'ok' and POINTS or 0))
judge.problem_score(score)
print('passed', passed, 'of', #CASES, 'score', score)
```

### Условие

```markdown
Отправьте Python-файл с функцией `normalize(items)`.

Функция получает список целых чисел и возвращает новый список:
уникальные значения в возрастающем порядке. Исходный список не изменяется.

Не печатайте в stdout и не создавайте файлы: контейнер работает без записи
на диск. Проверка импортирует файл и вызывает функцию несколько раз.
```

### Решение

```python
def normalize(items):
    return sorted(set(items))
```

### Сборка ZIP

Положите `package.py` рядом с `runner.lua`:

```python
#!/usr/bin/env python3
import json
import sys
import zipfile
from pathlib import Path

image, output = sys.argv[1], Path(sys.argv[2])
root = Path(__file__).resolve().parent

config = json.loads((root / "scripted_lua.json").read_text(encoding="utf-8"))
config["languages"][0]["image"] = image

with zipfile.ZipFile(output, "w", zipfile.ZIP_DEFLATED) as archive:
    archive.writestr(
        "scripted_lua.json",
        json.dumps(config, ensure_ascii=False, indent=2),
    )
    archive.write(root / "runner.lua", "runner.lua")
    for name in ("Containerfile", "launcher.py"):
        archive.write(
            root / "build" / "python_norm" / name,
            f"build/python_norm/{name}",
        )
```

```sh
IMAGE_ID="$(podman image inspect --format '{{.Id}}' docker.io/library/python:3.12-slim)"
python3 package.py "$IMAGE_ID" python-normalize.zip
```

### Ожидаемый результат

При `Full score = 1`:

| Решение | Вердикт | Балл |
|---|---|---|
| `sorted(set(items))` | `accepted` | 1.000 |
| `return []` | `wrong_answer` | 0.400 |
| файл без `normalize` | `wrong_answer` | 0.000 |
| синтаксическая ошибка | `wrong_answer` | 0.000 |

Launcher ловит `SyntaxError` и другие исключения при `runpy.run_path` и
печатает `CASE api fail`, поэтому ошибка в файле участника остаётся обычным
`wrong_answer`. `testing_error` появится, только если упал сам launcher или
контейнер: например, не найден `/opt/launcher.py`.

---

## 5. Параллельный запуск и детерминизм

Пример запускает решение дважды одновременно и проверяет, что оба запуска
дали эталонный вывод. Так можно ловить зависимость от времени, случайности или
внешнего состояния.

### Структура ZIP

```text
stable.zip
├── runner.lua
└── tests/
    └── expected.txt
```

`tests/expected.txt` — то же содержимое, что в примере 2.

### `runner.lua`

```lua
local judge = require('judge.runtime')

local function read_all(path)
  local parts, offset = {}, 0
  while true do
    local chunk = judge.workspace_read(path, offset)
    if chunk == nil then break end
    parts[#parts + 1] = chunk
    offset = offset + #chunk
  end
  return table.concat(parts)
end

local results = {}

local function collect(slot)
  local handle = assert(tonumber(judge.container_open('solution/source')))
  local ok, output, status = pcall(function()
    local parts = {}
    while true do
      local chunk = judge.stdout_read(handle)
      if chunk == nil then break end
      parts[#parts + 1] = chunk
    end
    local code
    repeat
      code = judge.container_status(handle)
      if code == nil then judge.sleep(10) end
    until code ~= nil
    return table.concat(parts), code
  end)
  judge.container_close(handle)
  if not ok then error(output) end
  results[slot] = { output = output, status = status }
end

local expected = read_all('tests/expected.txt')

local first = judge.spawn(function() collect(1) end)
local second = judge.spawn(function() collect(2) end)
judge.join(first)
judge.join(second)

local a, b = results[1], results[2]
local run1_ok = a ~= nil and a.status == '0' and a.output == expected
local run2_ok = b ~= nil and b.status == '0' and b.output == expected
local stable_ok = a ~= nil and b ~= nil and a.output == b.output

judge.test_verdict('run1', run1_ok and 'accepted' or 'wrong_answer', run1_ok and 300 or 0)
judge.test_verdict('run2', run2_ok and 'accepted' or 'wrong_answer', run2_ok and 300 or 0)
judge.test_verdict('stable', stable_ok and 'accepted' or 'wrong_answer', stable_ok and 400 or 0)

local total = (run1_ok and 300 or 0) + (run2_ok and 300 or 0) + (stable_ok and 400 or 0)
judge.subgroup_score('runs', (run1_ok and 300 or 0) + (run2_ok and 300 or 0))
judge.subgroup_score('stability', stable_ok and 400 or 0)
judge.problem_score(total)

print('run1', a and a.status or '?', 'run2', b and b.status or '?', 'score', total)
```

### Условие

```markdown
Напечатайте первые восемь простых чисел, каждое на отдельной строке.
Программа должна быть детерминированной: два независимых запуска обязаны
дать одинаковый вывод.
```

### Решение

```sh
printf '2\n3\n5\n7\n11\n13\n17\n19\n'
```

### Что важно

- `judge.spawn` запускает функцию как отдельную задачу. Возвращаемые значения
  не передаются родителю, поэтому результат складывается в таблицу `results`.
- `judge.join` ждёт завершения задачи. Ошибка внутри задачи прерывает весь
  прогон, поэтому рискованные операции обёрнуты в `pcall`.
- Оба контейнера читаются конкурентно: пока один ждёт stdout, второй тоже
  продвигается. Это уменьшает общее время проверки.
- Всего контейнеров не больше восьми. Этот пример расходует два.

---

## Общий шаблон

Если нужен один универсальный каркас, начните с этого файла и добавьте свою
проверку:

```lua
local judge = require('judge.runtime')

local function read_all(path)
  local parts, offset = {}, 0
  while true do
    local chunk = judge.workspace_read(path, offset)
    if chunk == nil then break end
    parts[#parts + 1] = chunk
    offset = offset + #chunk
  end
  return table.concat(parts)
end

local function drain(handle)
  local parts = {}
  while true do
    local chunk = judge.stdout_read(handle)
    if chunk == nil then break end
    parts[#parts + 1] = chunk
  end
  return table.concat(parts)
end

local function wait_status(handle)
  while true do
    local status = judge.container_status(handle)
    if status ~= nil then return status end
    judge.sleep(20)
  end
end

local function run_source()
  local handle = assert(tonumber(judge.container_open('solution/source')))
  local ok, output, status = pcall(function()
    local text = drain(handle)
    local code = wait_status(handle)
    return text, code
  end)
  judge.container_close(handle)
  if not ok then error(output) end
  return output, status
end

local output, status = run_source()
local ok = status == '0' and output == 'hello\n'

judge.test_verdict('output', ok and 'accepted' or 'wrong_answer', ok and 1000 or 0)
judge.problem_score(ok and 1000 or 0)
print('status', status, 'bytes', #output)
```

Дальше замените сравнение `output == 'hello\n'` на свою логику и добавьте
столько `test_verdict`, сколько нужно. Полный справочник функций —
в [API runner.lua](Lua-API). Ошибки и диагностика — в
[диагностике](Lua-Troubleshooting).
