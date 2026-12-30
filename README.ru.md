<div align="center">

# Spotify-ipfinder

[English](./README.md) | **Русский**

Консольная утилита для Windows, которая находит рабочие прокси-IP для Spotify (включая обложки «Любимых треков») и безопасно обновляет hosts.

[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-1DB954.svg)](./LICENSE)
[![CI](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Faboris1/Spotify-ipfinder?sort=semver&color=1DB954&label=Release)](https://github.com/Faboris1/Spotify-ipfinder/releases)
[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Windows](https://img.shields.io/badge/Windows-10%20%7C%2011-191414?logo=data:image/svg%2Bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCIgZmlsbD0iIzFEQjk1NCI+PHBhdGggZD0iTTAgMy40NDlMOS43NSAyLjF2OS40NTFIMG0xMC45NDktOS42MDJMMjQgMHYxMS40SDEwLjk0OU0wIDEyLjZoOS43NXY5LjQ1MUwwIDIwLjY5OU0xMC45NDkgMTIuNkgyNFYyNGwtMTIuOS0xLjgwMSIvPjwvc3ZnPg==)](https://github.com/Faboris1/Spotify-ipfinder/releases)

![Spotify-ipfinder](./assets/preview.png)

</div>

---

Spotify-ipfinder берёт кандидатов IPv4 из 7 публичных списков hosts на GitHub и локального `ips.txt`, а затем проверяет домены Spotify по HTTPS с отсевом геоблокировок. В проверку входит и `misc.scdn.co`, чтобы работала обложка «Любимых треков». Пинг считается как медиана 3 TCP-подключений к самому прокси (обычно около 80–150 мс, без времени загрузки HTML по HTTPS). Перед первой записью исходный `hosts` сохраняется в `hosts.orig.backup`, а правки попадают только внутрь блока `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder`.

## Установка

Скачайте `Spotify-ipfinder.exe` со страницы [Releases](https://github.com/Faboris1/Spotify-ipfinder/releases) и запустите двойным кликом. Откроется простое меню с управлением стрелками. Права администратора запрашиваются только при записи или откате `hosts`, после чего программа предлагает перезапустить Spotify.

Или установите через Go (нужен Go 1.27.5+):

```powershell
go install github.com/Faboris1/Spotify-ipfinder/cmd/Spotify-ipfinder@latest
```

<details>
<summary>Сборка из исходников</summary>

```powershell
go build -trimpath -ldflags="-s -w -X main.appVersion=1.1.0" -o Spotify-ipfinder.exe ./cmd/Spotify-ipfinder
go test ./...
```

</details>

## Использование

```powershell
.\Spotify-ipfinder.exe --check
.\Spotify-ipfinder.exe --status
.\Spotify-ipfinder.exe --auto --prune --restart-spotify
.\Spotify-ipfinder.exe --restore
```

| Флаг | По умолчанию | Описание |
|---|---|---|
| `--apply` | `false` | Проверить IP, выбрать адрес из таблицы и обновить `hosts` (без меню) |
| `--check` | `false` | Только проверить IP, без прав администратора и правок `hosts` и `ips.txt` |
| `--status` | `false` | Показать статус `hosts`, обложек, бэкапа, `ips.txt` и Spotify (без прав администратора) |
| `--auto` | `false` | Выбрать лучший рабочий IP без ручного выбора |
| `--restart-spotify` | `false` | Перезапустить Spotify после обновления или отката `hosts` |
| `--extra-cdn` | `false` | Добавить 4 CDN-домена обложек (`seeded-session-images`, `lineup-images`, `thisis-images`, `charts-images.scdn.co`) |
| `--prune` | `false` | Удалить нерабочие IP из `ips.txt`, если найден хотя бы один рабочий |
| `--restore` | `false` | Восстановить `hosts.orig.backup` или удалить только свой блок, если копии нет |
| `--concurrency` | `32` | Число параллельных проверок (`>= 1`) |
| `--timeout` | `4s` | Таймаут одного запроса (`> 0`) |
| `--min-pass` | `9` | Минимум прошедших доменов для статуса рабочего IP (`>= 1`) |
| `--no-color` | `false` | Отключить ANSI-цвета и спиннер (также учитывает `NO_COLOR`) |
| `--version` | `false` | Показать версию и выйти |

## Восстановление hosts

Запустите `.\Spotify-ipfinder.exe --restore` или выберите пункт `4` в меню. Утилита вернёт `hosts.orig.backup`, если файл есть, либо удалит только свой блок, не трогая остальные записи и строки блокировки рекламы с `0.0.0.0`.

## Приватность

Публичные адреса относятся к сторонним SNI-прокси. Трафик остаётся зашифрованным по TLS, поэтому прокси не может его прочитать, но оператор видит ваш IP-адрес, запрашиваемые домены и время подключений.

## Лицензия

[Apache-2.0](./LICENSE) — Doni Moore ([@Faboris1](https://github.com/Faboris1))
