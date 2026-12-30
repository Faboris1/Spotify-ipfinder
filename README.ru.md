<div align="center">

# Spotify-ipfinder

[English](./README.md) | **Русский**

Утилита для Windows с панелью в системном трее и консольным интерфейсом, которая находит рабочие прокси-IP для Spotify (включая обложки «Любимых треков») и безопасно обновляет hosts.

[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-1DB954.svg)](./LICENSE)
[![CI](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Faboris1/Spotify-ipfinder?sort=semver&color=1DB954&label=Release)](https://github.com/Faboris1/Spotify-ipfinder/releases)
[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Windows](https://img.shields.io/badge/Windows-10%20%7C%2011-191414?logo=data:image/svg%2Bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCIgZmlsbD0iIzFEQjk1NCI+PHBhdGggZD0iTTAgMy40NDlMOS43NSAyLjF2OS40NTFIMG0xMC45NDktOS42MDJMMjQgMHYxMS40SDEwLjk0OU0wIDEyLjZoOS43NXY5LjQ1MUwwIDIwLjY5OU0xMC45NDkgMTIuNkgyNFYyNGwtMTIuOS0xLjgwMSIvPjwvc3ZnPg==)](https://github.com/Faboris1/Spotify-ipfinder/releases)

![Spotify-ipfinder Tray](./assets/preview-tray.png)

</div>

---

Spotify-ipfinder — нативный однофайловый `.exe` на Go для Windows (без Python и без `curl.exe`). Он собирает кандидатов IPv4 из 7 публичных списков hosts на GitHub, локального `ips.txt` и текущего адреса из `hosts`, а затем проверяет домены Spotify по HTTPS с проверкой тела ответа на геоблокировку, включая `misc.scdn.co` для обложки «Любимых треков». Пинг считается как медиана 3 TCP-подключений к прокси (обычно 80–150 мс). Перед первой правкой исходный `hosts` сохраняется в неизменяемый `hosts.orig.backup`, дополнительно ведётся ротация копий с меткой времени в `backups/` (по умолчанию 20 штук), а изменения вносятся только внутри блока `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder`, сохраняя правила блокировки рекламы с `0.0.0.0`.

## Возможности

- Нативная панель (флайаут) Win32 + GDI+ в системном трее с тремя вкладками: «Обзор» (живой график пинга Безье и журнал событий), «Серверы» (выбор сервера в один клик) и «Настройки» (переключатели сторожа, паузы, автоперезапуска, уведомлений и автозапуска). Без WebView2 и CGO: один `.exe` размером около 9,4 МБ с нулевой нагрузкой на CPU в простое, масштабированием Per-Monitor DPI (100–200%), поддержкой системной настройки уменьшения анимаций и полной навигацией с клавиатуры.
- Левый клик по значку в трее открывает или скрывает панель, правый клик вызывает тёмное контекстное меню Windows. Фоновый сторож на 4 домена (`open.spotify.com`, `api.spotify.com`, `accounts.spotify.com`, `misc.scdn.co`) проверяет геоблокировку и наличие интернета перед сменой IP и не показывает неожиданные запросы UAC.
- Интерактивное меню Bubble Tea со стрелками и живая панель `--watch` со спарклайном пинга, обратным отсчётом до проверки, журналом событий и горячими клавишами (`r` полное сканирование, `l` быстрый тест 4 доменов, `p` пауза/продолжить, `s` перезапуск Spotify, `q` выход).
- Диагностика `--doctor` с поиском утечек IPv6 (`AAAA`), проверкой конфликтов в `hosts`, пассивной проверкой обновлений на GitHub Releases (`auto_update_check` в `config.json`) и временной проверкой записи, которая сразу удаляет свой файл.
- Необязательный автозапуск без UAC через Планировщик заданий Windows (`/RL HIGHEST`). Команда `--autostart install` копирует бинарник в `%ProgramFiles%\Spotify-ipfinder\` и прописывает запуск с `--tray --silent`, чтобы при входе в Windows программа оставалась скрытой в трее.
- При запуске с правами администратора резервные копии `hosts` сохраняются в `%ProgramData%\Spotify-ipfinder\`, а перезапуск Spotify возвращается к обычному токену пользователя через Проводник.
- Настройки в `config.json` (включая `auto_update_check`, по умолчанию `true`) с автоматическим переходом на `%LOCALAPPDATA%\Spotify-ipfinder`, если папка с `.exe` недоступна для записи. Режимы только для чтения ничего не пишут на диск.

<details>
<summary>Превью консольного интерфейса</summary>

<p align="center">
  <img src="./assets/preview.png" alt="Spotify-ipfinder CLI">
</p>

</details>

## Установка

Скачайте `Spotify-ipfinder.exe` со страницы [Releases](https://github.com/Faboris1/Spotify-ipfinder/releases) и запустите двойным кликом. При первом запуске откроется выбор языка (RU/EN), затем меню со стрелками; позже язык меняется пунктом `6` или из трея. Права администратора запрашиваются только при изменении `hosts` или Планировщика заданий, а пункт `3` запускает значок в трее и сразу открывает панель.

Или установите через Go (нужен Go 1.27.5+):

```powershell
go install github.com/Faboris1/Spotify-ipfinder/cmd/Spotify-ipfinder@latest
```

<details>
<summary>Сборка из исходников</summary>

```powershell
go build -trimpath -ldflags="-s -w -X main.appVersion=2.2.0" -o Spotify-ipfinder.exe ./cmd/Spotify-ipfinder
go test ./...
```

</details>

## Использование

```powershell
.\Spotify-ipfinder.exe --check
.\Spotify-ipfinder.exe --status
.\Spotify-ipfinder.exe --auto --prune --restart-spotify
.\Spotify-ipfinder.exe --watch
.\Spotify-ipfinder.exe --doctor
.\Spotify-ipfinder.exe --tray
.\Spotify-ipfinder.exe --pick 203.0.113.10
.\Spotify-ipfinder.exe --remove
.\Spotify-ipfinder.exe --autostart install
.\Spotify-ipfinder.exe --restore
```

| Флаг | По умолчанию | Описание |
|---|---|---|
| `--apply` | `false` | Проверить IP, выбрать адрес из таблицы и обновить `hosts` (без меню) |
| `--check` | `false` | Только проверить IP, без прав администратора и записи на диск (код выхода `1`, если рабочих IP нет) |
| `--status` | `false` | Показать статус `hosts`, обложек, бэкапа, `ips.txt` и Spotify (без прав администратора) |
| `--auto` | `false` | Выбрать лучший рабочий IP без ручного выбора |
| `--restart-spotify` | `false` | Перезапустить Spotify после обновления или отката `hosts` |
| `--extra-cdn` | `false` | Добавить 4 CDN-домена обложек (`seeded-session-images`, `lineup-images`, `thisis-images`, `charts-images.scdn.co`) |
| `--prune` | `false` | Удалить нерабочие IP из `ips.txt`, если найден хотя бы один рабочий |
| `--restore` | `false` | Восстановить `hosts.orig.backup` или удалить только свой блок, если копии нет |
| `--tray` | `false` | Запустить значок в системном трее с фоновым сторожем |
| `--silent` | `false` | Запустить трей скрытно, не открывая панель (работает только с `--tray`) |
| `--watch` | `false` | Открыть живую панель мониторинга сторожа в терминале |
| `--doctor` | `false` | Диагностика системы, `hosts`, IPv6 и обновлений (делает временную проверку записи и сразу удаляет файл) |
| `--pick` | `""` | Проверить и применить конкретный публичный IPv4-адрес (отклоняет IP ниже `--min-pass`) |
| `--remove` | `false` | Удалить из `hosts` управляемый блок и отдельные не-sinkhole записи для доменов Spotify |
| `--dry-run` | `false` | Ничего не записывать на диск и не изменять `hosts` (код выхода `1`, если рабочих IP нет) |
| `--data-dir` | `""` | Свой каталог для `config.json`, `ips.txt`, `backups/` и логов |
| `--hosts-path` | `""` | Явный путь к файлу `hosts` |
| `--autostart` | `""` | Управление автозапуском в Планировщике заданий: `install` или `uninstall` |
| `--concurrency` | `32` | Число параллельных проверок (`>= 1`) |
| `--timeout` | `4s` | Таймаут одного запроса (`> 0`) |
| `--min-pass` | `9` | Минимум прошедших доменов для статуса рабочего IP (`>= 1`) |
| `--no-color` | `false` | Отключить ANSI-цвета и спиннер (также учитывает `NO_COLOR`) |
| `--lang` | `""` | Язык интерфейса: `ru` или `en` (по умолчанию из `config.json` или `ru`) |
| `--version` | `false` | Показать версию и выйти |

## Восстановление hosts

Запустите `.\Spotify-ipfinder.exe --remove`, чтобы убрать управляемый блок `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder` и отдельные не-sinkhole записи для доменов Spotify, не трогая остальные строки и правила блокировки рекламы с `0.0.0.0`.

Для полного отката выполните `.\Spotify-ipfinder.exe --restore` или выберите пункт `5` в меню. Утилита вернёт `hosts.orig.backup`, если файл есть, либо удалит только свой блок.

## Приватность

Публичные адреса относятся к сторонним SNI-прокси. Трафик остаётся зашифрованным по TLS, поэтому прокси не может его прочитать, но оператор видит ваш IP-адрес, запрашиваемые домены и время подключений.

## Происхождение и авторство

Общая концепция проверки публичных SNI-прокси на доступность доменов Spotify и записи рабочего адреса в файл `hosts` Windows вдохновлена batch-скриптом [mreclick/zapret-spotify-ipfinder](https://github.com/mreclick/zapret-spotify-ipfinder).

Spotify-ipfinder — независимая реализация, полностью написанная с нуля на Go автором Doni Moore ([@Faboris1](https://github.com/Faboris1)). Исходный код, скрипты, файлы и ресурсы указанного репозитория не копировались и не заимствовались. Проект является самостоятельным произведением (не форком и не производным произведением) и распространяется под лицензией GNU AGPL-3.0-or-later.

## Лицензия

[GNU AGPL-3.0-or-later](./LICENSE) — Doni Moore ([@Faboris1](https://github.com/Faboris1))
