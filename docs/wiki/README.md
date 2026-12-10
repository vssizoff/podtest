# Исходники GitHub wiki

Каталог содержит страницы для GitHub wiki проекта Podtest. Это не обычная
документация репозитория: файлы можно скопировать в отдельный wiki-репозиторий.

## Публикация

```sh
git clone git@github.com:vssizoff/podtest.wiki.git
cp docs/wiki/Home.md docs/wiki/Lua-*.md docs/wiki/_Sidebar.md docs/wiki/_Footer.md \
  ../podtest.wiki/
cd ../podtest.wiki
git add .
git commit -m "Document Scripted Lua task format"
git push
```

`README.md` — служебная инструкция, её копировать не нужно. Файлы `_Sidebar.md`
и `_Footer.md` GitHub wiki использует как общие боковую панель и подвал.
Первой страницей должна быть `Home.md`.

Ссылки между страницами записаны без расширения `.md`, например
`[Формат пакета](Lua-Package)`: GitHub wiki сам преобразует имя страницы в URL.

## Состав

| Файл | Назначение |
|---|---|
| `Home.md` | точка входа, навигация и быстрый старт |
| `Lua-Tasks.md` | что такое Scripted Lua, модель выполнения, ограничения |
| `Lua-Package.md` | формат ZIP, `runner.lua`, `scripted_lua.json`, Containerfile |
| `Lua-API.md` | справочник `judge.runtime` |
| `Lua-Examples.md` | готовые примеры от минимального до собственного языка |
| `Lua-Publishing.md` | публикация, привязка к контесту, требования к стенду |
| `Lua-Troubleshooting.md` | диагностика вердиктов и типовых ошибок |
