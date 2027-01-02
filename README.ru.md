<div align="center">

# Spotify-ipfinder

[English](./README.md) | **Русский**

Утилита для Windows с панелью в системном трее и CLI, которая находит рабочие прокси-IP для Spotify (включая обложки «Любимых треков») и безопасно обновляет `hosts`.

[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-1DB954.svg)](./LICENSE)
[![CI](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Faboris1/Spotify-ipfinder?sort=semver&color=1DB954&label=Release)](https://github.com/Faboris1/Spotify-ipfinder/releases)
[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Windows](https://img.shields.io/badge/Windows-10%20%7C%2011-191414?logo=data:image/svg%2Bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCIgZmlsbD0iIzFEQjk1NCI+PHBhdGggZD0iTTAgMy40NDlMOS43NSAyLjF2OS40NTFIMG0xMC45NDktOS42MDJMMjQgMHYxMS40SDEwLjk0OU0wIDEyLjZoOS43NXY5LjQ1MUwwIDIwLjY5OU0xMC45NDkgMTIuNkgyNFYyNGwtMTIuOS0xLjgwMSIvPjwvc3ZnPg==)](https://github.com/Faboris1/Spotify-ipfinder/releases)

![Spotify-ipfinder Tray](./assets/preview-tray-ru.png)

</div>

---

Spotify-ipfinder — однофайловый нативный `.exe` на Go для Windows (без Python, `curl.exe` и WebView2). Он собирает кандидатов IPv4 из 7 публичных списков hosts на GitHub, Smart DNS по DoH, DNS-пулов, локального `ips.txt` и текущего адреса в `hosts`. Затем проверяет домены Spotify по HTTPS с контролем тела ответа на геоблокировку (включая `misc.scdn.co` и `i.scdn.co` для обложек) и подтягивает региональные хосты через `apresolve.spotify.com`. Если самый быстрый сервер не отдаёт обложки, для них автоматически назначается отдельный резервный IP. Пинг считается как медиана 3 TCP-подключений (обычно 80–150 мс). Перед первой правкой создаётся неизменяемый `hosts.orig.backup`, в `backups/` хранятся последние 20 копий, а правки идут только внутри блока `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder`, чтобы правила блокировки рекламы с `0.0.0.0` не пострадали. Обновления с GitHub ставятся прямо из программы с проверкой SHA-256.

## Быстрый старт

1. Скачайте `Spotify-ipfinder.exe` со страницы [Releases](https://github.com/Faboris1/Spotify-ipfinder/releases).
2. Запустите файл двойным кликом. При первом старте выберите язык (`RU` или `EN`); позже его можно переключить в шапке трея или пунктом `6` в меню.
3. Нажмите `3`, чтобы запустить значок в трее и открыть панель.
4. Нажмите **Найти лучший IP**. Подтвердите запрос UAC, если Windows его покажет, чтобы программа смогла записать адрес в `hosts`.
5. Перезапустите Spotify (можно прямо кнопкой **Перезапуск** в панели).

Установка через Go (требуется Go 1.27.5+):

```powershell
go install github.com/Faboris1/Spotify-ipfinder/cmd/Spotify-ipfinder@latest
```

<details>
<summary>Сборка из исходников</summary>

```powershell
go build -trimpath -ldflags="-s -w -X main.appVersion=2.3.10" -o Spotify-ipfinder.exe ./cmd/Spotify-ipfinder
go test ./...
```

</details>

## Как пользоваться треем

Левый клик по значку рядом с часами открывает и скрывает панель (работают стрелки, Tab и Esc). Правый клик открывает тёмное контекстное меню с теми же основными действиями. При запуске от администратора резервные копии `hosts` складываются в `%ProgramData%\Spotify-ipfinder\`, а перезапуск Spotify возвращается к обычному токену пользователя через Проводник.

### Три вкладки

**Обзор** показывает активный IP, живой график пинга Безье, число доменов, статус обложек (с пометкой `Обложки · резерв`, если для них выбран отдельный адрес) и ленту событий. Здесь есть кнопки **Найти лучший IP**, **Быстрый тест** (кнопка анимируется во время проверки и показывает пинг или ошибку прямо на себе и в журнале активности) и **Перезапуск** для Spotify. Если автоприменение выключено или запрос UAC был отклонён, появляется янтарная карточка с кнопкой применения найденного IP. Когда на GitHub выходит новая версия, сверху появляется баннер с кнопкой **Обновить программу**: она скачивает `.exe`, сверяет SHA-256, заменяет файл и перезапускает трей.

**Серверы** выводит список всех рабочих IP из последнего сканирования с числом доменов, пингом и статусом обложек. Клик по строке сразу переключает Spotify на этот сервер.

**Настройки** содержат 6 переключателей, которые сохраняются в `config.json` (если папка с `.exe` защищена от записи, используется `%LOCALAPPDATA%\Spotify-ipfinder`):

- **Автосторож (фон)** проверяет `open.spotify.com`, `api.spotify.com`, `accounts.spotify.com` и `misc.scdn.co`, сначала убеждается, что интернет вообще есть, и не дёргает неожиданными запросами UAC.
- **Пауза мониторинга** останавливает фоновые проверки до ручного запуска.
- **Автоперезапуск Spotify** сам перезапускает клиент при смене рабочего IP.
- **Уведомления Windows** включает или отключает всплывающие уведомления в трее.
- **Автозапуск (без UAC)** создаёт задачу в Планировщике заданий (`/RL HIGHEST`): копирует `.exe` в `%ProgramFiles%\Spotify-ipfinder\` и запускает его с `--tray --silent` при входе в систему.
- **Автопроверка обновлений** периодически проверяет новые релизы на GitHub (с кэшированием ETag).

Ниже находятся кнопки **Очистить hosts** и **Восстановить**, а в самом низу — переход к папке данных, журналу, ручной проверке обновлений и выходу.

### Цвета значка в трее

| Цвет | Что означает |
|---|---|
| Зелёный | Всё работает |
| Пульсирующий ярко-зелёный | Идёт поиск рабочих IP |
| Янтарный | Проверка связи, ожидание UAC или нет сети |
| Красный | Ошибка применения IP или работы с `hosts` |
| Серый | Пауза или запуск |

## Частые вопросы

**Не грузятся обложки или «Любимые треки»?**
Сканер проверяет `misc.scdn.co` и `i.scdn.co` и при необходимости ставит отдельный резервный IP только для обложек. Если часть картинок всё равно не открывается, запустите проверку с флагом `--extra-cdn`, чтобы добавить ещё 4 домена `scdn.co`.

**В Discord не отображается активность Spotify?**
Включите интеграцию в **Настройках Discord -> Интеграции**. Дождитесь полного сканирования, чтобы в `hosts` обновились региональные адреса из `apresolve.spotify.com`, затем перезапустите оба приложения.

**IP применился, но Spotify всё равно не работает?**
Запустите пункт `4` в меню или команду `.\Spotify-ipfinder.exe --doctor`. Диагностика найдёт утечки IPv6 (`AAAA`), которые перебивают записи IPv4 в `hosts`, конфликты от других программ, статус обновлений и выполнит пробную запись файла с мгновенной очисткой.

**Как всё вернуть назад?**
Откройте вкладку **Настройки** и нажмите **Восстановить** (либо выберите пункт `5` в меню / выполните `.\Spotify-ipfinder.exe --restore`). Программа вернёт `hosts.orig.backup`, а если копии нет — удалит только свой блок. Чтобы убрать только записи Spotify и оставить правила `0.0.0.0`, нажмите **Очистить hosts** или запустите `.\Spotify-ipfinder.exe --remove`.

<details>
<summary>Превью консольного интерфейса</summary>

<p align="center">
  <img src="./assets/preview.png" alt="Spotify-ipfinder CLI">
</p>

</details>

## Использование из командной строки

Обычный запуск открывает меню со стрелками. Флаг `--watch` включает живую панель мониторинга в терминале со спарклайном пинга, обратным отсчётом и горячими клавишами (`r` полное сканирование, `l` быстрый тест 4 доменов, `p` пауза/продолжить, `s` перезапуск Spotify, `q` выход).

```powershell
.\Spotify-ipfinder.exe --check
.\Spotify-ipfinder.exe --status
.\Spotify-ipfinder.exe --auto --prune --restart-spotify
.\Spotify-ipfinder.exe --watch
.\Spotify-ipfinder.exe --doctor
.\Spotify-ipfinder.exe --tray
.\Spotify-ipfinder.exe --tray --silent
.\Spotify-ipfinder.exe --pick 203.0.113.10
.\Spotify-ipfinder.exe --remove
.\Spotify-ipfinder.exe --autostart install
.\Spotify-ipfinder.exe --restore
```

| Флаг | По умолчанию | Описание |
|---|---|---|
| `--apply` | `false` | Проверить IP, выбрать адрес из таблицы и обновить `hosts` (без меню) |
| `--check` | `false` | Только проверить IP, без прав администратора и записи на диск (код `1`, если рабочих нет) |
| `--status` | `false` | Показать статус `hosts`, обложек, бэкапа, `ips.txt` и Spotify (без прав администратора) |
| `--auto` | `false` | Выбрать лучший рабочий IP без ручного выбора |
| `--restart-spotify` | `false` | Перезапустить Spotify после обновления или отката `hosts` |
| `--extra-cdn` | `false` | Добавить 4 CDN-домена обложек (`seeded-session-images`, `lineup-images`, `thisis-images`, `charts-images.scdn.co`) |
| `--prune` | `false` | Удалить нерабочие IP из `ips.txt`, если найден хотя бы один рабочий |
| `--restore` | `false` | Восстановить `hosts.orig.backup` или удалить только свой блок, если копии нет |
| `--tray` | `false` | Запустить значок в системном трее с фоновым сторожем |
| `--silent` | `false` | Запустить трей скрытно, не открывая панель (работает только с `--tray`) |
| `--watch` | `false` | Открыть живую панель мониторинга сторожа в терминале |
| `--doctor` | `false` | Диагностика системы, `hosts`, IPv6 и обновлений (пробный файл сразу удаляется) |
| `--pick` | `""` | Проверить и применить конкретный публичный IPv4-адрес (отклоняет IP ниже `--min-pass`) |
| `--remove` | `false` | Удалить из `hosts` управляемый блок и отдельные не-sinkhole записи для доменов Spotify |
| `--dry-run` | `false` | Ничего не записывать на диск и не изменять `hosts` (код `1`, если рабочих IP нет) |
| `--data-dir` | `""` | Свой каталог для `config.json`, `ips.txt`, `backups/` и логов |
| `--hosts-path` | `""` | Явный путь к файлу `hosts` |
| `--autostart` | `""` | Управление автозапуском в Планировщике заданий: `install` или `uninstall` |
| `--concurrency` | `32` | Число параллельных проверок (`1..128`) |
| `--timeout` | `4s` | Таймаут одного запроса (`> 0`) |
| `--min-pass` | `9` | Минимум прошедших доменов для статуса рабочего IP (`>= 1`) |
| `--no-color` | `false` | Отключить ANSI-цвета и спиннер (также учитывает `NO_COLOR`) |
| `--lang` | `""` | Язык интерфейса: `ru` или `en` (по умолчанию из `config.json` или `ru`) |
| `--version` | `false` | Показать версию и выйти |

## Приватность

Публичные адреса относятся к сторонним SNI-прокси. Трафик остаётся зашифрованным по TLS, поэтому прокси не может его прочитать, но оператор видит ваш IP-адрес, запрашиваемые домены и время подключений.

## Происхождение и авторство

Общая концепция проверки публичных SNI-прокси на доступность доменов Spotify и записи рабочего адреса в файл `hosts` Windows вдохновлена batch-скриптом [mreclick/zapret-spotify-ipfinder](https://github.com/mreclick/zapret-spotify-ipfinder).

Spotify-ipfinder — независимая реализация, полностью написанная с нуля на Go автором Doni Moore ([@Faboris1](https://github.com/Faboris1)). Исходный код, скрипты, файлы и ресурсы указанного репозитория не копировались и не заимствовались. Проект является самостоятельным произведением (не форком и не производным произведением) и распространяется под лицензией GNU AGPL-3.0-or-later.

## Лицензия

[GNU AGPL-3.0-or-later](./LICENSE) — Doni Moore ([@Faboris1](https://github.com/Faboris1))
