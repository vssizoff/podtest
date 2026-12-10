# API `judge.runtime`

`runner.lua` получает API через единственный разрешённый модуль:

```lua
local judge = require('judge.runtime')
assert(judge.api_version == 1)
```

Версия API — **1**. Другие модули через `require` недоступны: попытка
загрузить что-либо ещё завершается ошибкой `module is not allowlisted`.

## Среда исполнения

| Доступно | Недоступно |
|---|---|
| `base`, `string`, `table`, `math`, `utf8`, `coroutine` | `io`, `os`, `package`, `debug` |
| `print`, `pcall`, `xpcall`, `error`, `assert` | `dofile`, `loadfile`, `load`, `warn` |
| `judge.runtime` | `string.dump`, загрузка байткода |

`runner.lua` — текстовый Lua 5.5-скрипт с именем `@runner.lua`. Он не может
читать файлы напрямую, запускать процессы, открывать сокеты или обращаться к
Podman. Всё внешнее взаимодействие идёт через функции ниже.

`judge.*`, которые блокируются или ждут (`stdout_read`, `container_status`,
`workspace_read`, `sleep`, `join`), можно вызывать только из запланированной
задачи: из основного скрипта или из функции, запущенной через `judge.spawn`.
Пользовательские корутины (`coroutine.create`) для этого не подходят — они
получат ошибку `operation requires a scheduled coroutine`.

---

## Контейнеры

### `judge.container_open(path)`

Запускает контейнер и возвращает хэндл.

```lua
local handle = assert(tonumber(judge.container_open('solution/source')))
```

- `path` — строка от 1 до 256 байт.
- Возвращает номер хэндла (`1…8`) в виде строки. Приводите его через
  `tonumber`; дальше передавайте число.
- При ошибке вызывает Lua-ошибку. Успешный вызов расходует один из **восьми**
  запусков прогона; вызов, который дошёл до создания контейнера, расходует
  запуск даже при ошибке создания. Повторно использовать номер закрытого
  контейнера нельзя.
- Контейнер стартует сразу, stdout подключается к хэндлу.

Поведение зависит от языка:

| Режим | Что можно открыть | Что запускается |
|---|---|---|
| `posix_sh` | любой регулярный файл пакета | `/bin/sh -c <содержимое файла> podtest-solution` |
| Собственный язык | только `solution/source` | `argv[0]` с аргументами `argv[1…]` |

Для `posix_sh` файл должен быть непустым, не больше 16 КиБ и не содержать
NUL. Обычно открывают `solution/source` — исходник участника. Можно открыть и
авторский сценарий, например `harness/check.sh`: тогда в контейнере выполнится
именно он.

Для собственного языка `container_open('solution/source')` запускает команду
из `scripted_lua.json`. Исходник посылки монтируется в контейнер как
`/podtest-source` только для чтения. Другой путь открыть нельзя.

> **Важно.** Для `posix_sh` контейнер не получает `/podtest-source`: текст
> скрипта передаётся аргументом `-c`. Для собственного языка, наоборот,
> `solution/source` всегда доступен как `/podtest-source`, но путь к нему
> нужно передать в `argv` или зашить в launcher.

### `judge.stdout_read(handle)`

Читает очередную порцию **stdout** контейнера.

```lua
local chunk = judge.stdout_read(handle)
if chunk == nil then
  -- stdout закрыт (EOF)
end
```

- Возвращает строку до 16 КиБ или `nil` при EOF.
- Если данных пока нет, вызов кооперативно уступает планировщику и ждёт,
  пока данные появятся или stdout закроется.
- Читается только stdout. stderr решения отбрасывается и в `runner.lua` не
  попадает.
- Суммарный лимит — **1 МиБ на контейнер**. При превышении чтение завершается
  ошибкой, а не обрезкой.

Читайте stdout до `nil` **до** ожидания статуса. Иначе процесс, который много
печатает, может заполнить pipe и никогда не завершиться.

### `judge.container_status(handle)`

Проверяет, завершился ли контейнер.

```lua
local status = judge.container_status(handle)
if status == nil then
  -- ещё работает
end
```

- Пока процесс работает, возвращает `nil`; вызов ждёт до 100 мс.
- После завершения возвращает код возврата строкой: `'0'`, `'1'`, `'137'`.
- `'137'` обычно означает принудительное завершение (SIGKILL), например по
  таймауту или лимиту памяти.

Каноническое ожидание:

```lua
local status
repeat
  status = judge.container_status(handle)
  if status == nil then judge.sleep(20) end
until status ~= nil
```

### `judge.container_close(handle)`

Останавливает и удаляет контейнер.

```lua
judge.container_close(handle)
```

- Убивает процесс и удаляет контейнер; хэндл становится недействительным.
- Возвращаемого значения нет.
- Повторное закрытие — ошибка `invalid container handle`.
- Незакрытые контейнеры Invoker всё равно уберёт после прогона, но полагаться
  на это не нужно: закрывайте каждый открытый хэндл, в том числе при ошибке.

---

## Чтение файлов пакета

### `judge.workspace_read(path [, offset])`

Читает файл пакета. Доступно только `runner.lua`; решение файлов задачи не
видит.

```lua
local chunk = judge.workspace_read('tests/expected.txt', 0)
```

- `path` — относительный путь от 1 до 256 байт. Запрещены `\`, NUL, пустые
  компоненты, `.` и `..`, абсолютные пути и выход за пределы workspace.
- Файл должен быть регулярным; symlink и каталог отклоняются.
- `offset` — смещение в байтах, по умолчанию `0`, допустимо от `0` до
  `2^32 − 1`.
- Возвращает до **16 КиБ** за вызов или `nil` при EOF.
- Пустой файл сразу даёт `nil`.

Чтение целиком:

```lua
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
```

`scripted_lua.json` при публикации удаляется из bundle, поэтому в рантайме его
прочитать нельзя. Сгенерированный `podtest-manifest.json` доступен, но обычно
не нужен.

---

## Результаты проверки

Все три функции принимают баллы в **тысячных долях балла**: `1000` — это
`1.000`, `1500` — `1.500`, `100` — `0.100`.

### `judge.test_verdict(id, verdict, score_milli)`

Записывает результат одной проверки.

```lua
judge.test_verdict('case_1', ok and 'accepted' or 'wrong_answer', ok and 250 or 0)
```

- `id` — строка от 1 до 64 символов: латинские буквы, цифры, `_`, `-`.
  Идентификаторы должны быть уникальны.
- `verdict` — одно из значений:

| Вердикт | Когда использовать |
|---|---|
| `accepted` | проверка пройдена |
| `wrong_answer` | неверный ответ |
| `presentation_error` | ответ верный по смыслу, но нарушен формат |
| `partial` | частично верный результат |
| `compilation_error` | решение не собралось или не загрузилось |
| `testing_error` | ошибка самой проверки |
| `wall_timeout` | превышено время |
| `output_limit` | превышен объём вывода |
| `memory_limit` | превышена память |
| `runtime_error` | решение упало во время работы |

- `score_milli` — целое неотрицательное число. В runner допускается до
  `2^32 − 1`, но backend принимает балл только если он не больше **Full
  score** задачи в контесте.
- Можно записать не больше **64** результатов; повтор `id` — ошибка.
- Порядок вызовов не важен. Каждый результат попадёт в `test_results`.

### `judge.subgroup_score(id, score_milli)`

Записывает балл подгруппы.

```lua
judge.subgroup_score('main', 1000)
```

- `id` подчиняется тем же правилам, что и `id` теста.
- Можно записать не больше **64** подгрупп; повтор `id` — ошибка.
- Подгрупп не может быть больше, чем тестов.
- Вердикта у подгруппы нет: только балл. Значение попадает в
  `subgroup_results`.

Подгруппы нужны, когда в интерфейсе нужно показать промежуточные баллы,
например «базовые тесты» и «стресс-тесты». Они не влияют на итоговый вердикт.

### `judge.problem_score(score_milli)`

Задаёт итоговый балл попытки.

```lua
judge.problem_score(total_milli)
```

- Вызывается **ровно один раз**. Повтор — ошибка.
- Именно это значение backend записывает в `base_score`; баллы отдельных
  тестов его не суммируют.
- Если `problem_score` не вызван, прогон считается инфраструктурной ошибкой,
  даже если тесты записаны.

### Обязательные условия успешного результата

Прогон считается корректным, только если:

1. `runner.lua` завершился с кодом `0`;
2. записан хотя бы один `test_verdict`;
3. записан ровно один `problem_score`;
4. подгрупп не больше, чем тестов;
5. все `id` уникальны;
6. каждый балл не превышает `max_score` контеста.

Иначе Invoker публикует `infrastructure_error`, а попытка получает
`testing_error` (или `timeout`, если сработал общий дедлайн запуска).

### Итоговый вердикт

Итоговый вердикт вычисляется по тестам:

- если все тесты `accepted` — `accepted`;
- иначе берётся первый не-`accepted` вердикт в порядке записи.

Например, если записаны `accepted`, `partial`, `accepted`, итоговый вердикт —
`partial`. Балл при этом равен `problem_score`, а не сумме тестов.

Типичные схемы:

```lua
-- Полный балл только за полное совпадение.
local score = ok and 1000 or 0
judge.test_verdict('output', ok and 'accepted' or 'wrong_answer', score)
judge.problem_score(score)
```

```lua
-- Частичные баллы: 3 проверки по 300, 300 и 400 тысячных.
local total = 0
local function check(id, passed, points)
  judge.test_verdict(id, passed and 'accepted' or 'wrong_answer', passed and points or 0)
  if passed then total = total + points end
end

check('sum', sum_ok, 300)
check('product', product_ok, 300)
check('reverse', reverse_ok, 400)
judge.subgroup_score('arithmetic', (sum_ok and 300 or 0) + (product_ok and 300 or 0))
judge.subgroup_score('strings', reverse_ok and 400 or 0)
judge.problem_score(total)
```

Если нужен именно вердикт `partial`, вызовите
`judge.test_verdict('output', 'partial', score)`.

---

## Планировщик

### `judge.spawn(fn)`

Запускает функцию как отдельную задачу.

```lua
local id = judge.spawn(function()
  -- работа
end)
```

- `fn` должна быть функцией; возвращается целочисленный идентификатор задачи.
- Функция выполняется в отдельном Lua-потоке, но видит те же глобальные
  таблицы. Возвращаемые значения **не передаются** родителю — складывайте
  результат в общую таблицу.
- Ошибка внутри задачи не изолирована: она прерывает весь прогон. Оборачивайте
  рискованные операции в `pcall`.
- Всего задач, включая основной скрипт, не больше **32**, то есть до 31
  `spawn`.

### `judge.join(id)`

Ждёт завершения задачи.

```lua
judge.join(id)
```

- Приостанавливает текущую задачу, пока указанная не завершится.
- Возвращаемого значения нет; результаты забирайте из общей таблицы.
- Нельзя ждать самого себя; нельзя передавать несуществующий id.
- Если задача уже завершена, вызов возвращается сразу.
- Взаимная блокировка задач обнаруживается и завершает прогон ошибкой
  `task join deadlock`.

### `judge.sleep(ms)`

Кооперативная пауза.

```lua
judge.sleep(20)
```

- `ms` — целое от `0` до `1000`.
- Уступает управление другим задачам; во время паузы продолжают работать
  контейнеры и RPC.
- Для длинных пауз вызывайте в цикле.

### Пример параллельного запуска

```lua
local judge = require('judge.runtime')

local results = {}

local function run_file(name, path)
  local handle = assert(tonumber(judge.container_open(path)))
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
  results[name] = { output = output, status = status }
end

local a = judge.spawn(function() run_file('a', 'harness/a.sh') end)
local b = judge.spawn(function() run_file('b', 'harness/b.sh') end)
judge.join(a)
judge.join(b)

-- results.a и results.b доступны после join
```

---

## Лог

### `print(...)`

Пишет строку в `runner.log`.

```lua
print('case', name, ok and 'ok' or 'fail')
```

- Аргументы разделяются табуляцией, в конце добавляется перевод строки.
- Суммарный лимит — **64 КиБ** на прогон. При превышении runner завершается
  ошибкой `output limit`, и попытка становится `testing_error`.
- Это лог проверки, а не stdout решения. `print` не влияет на вердикт.
- После прогона Invoker добавляет в тот же файл строку с кодом возврата Lua,
  числом вердиктов и фактом наличия `problem_score`.

Не печатайте большие дампы вывода: для отладки сохраняйте только длину,
первые байты или хэш.

---

## Ошибки и лимиты

| Ситуация | Что произойдёт |
|---|---|
| Необработанная ошибка Lua | прогон прерывается, `testing_error` |
| `error(...)` в `spawn` | прерывается весь прогон |
| превышен heap 8 МиБ | `memory limit`, `testing_error` |
| превышен 1 млн инструкций | `instruction limit`, `testing_error` |
| превышен лог 64 КиБ | `output limit`, `testing_error` |
| больше 8 контейнеров | ошибка `container limit` |
| больше 32 задач | ошибка `task limit` |
| stdout контейнера больше 1 МиБ | ошибка чтения, `testing_error` |
| истёк дедлайн песочницы | прогон прерывается; обычно `testing_error` |
| истёк общий таймаут запуска | попытка получает `timeout` |

Точные сообщения могут отличаться, но префикс `runner:` и текст ошибки
попадают в лог Invoker и в `runner.log`. Не рассчитывайте на стабильность
текста — ориентируйтесь на класс ошибки.

---

## Готовый набор помощников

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
```

Дальше проверка сводится к чтению ожидаемых данных и вызову
`judge.test_verdict` / `judge.problem_score`. Полные примеры —
на странице [Примеры](Lua-Examples).
