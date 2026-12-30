<div align="center">

# Spotify-ipfinder

[English](./README.md) | **Русский**

Быстрая Go-утилита для Windows без внешних зависимостей: подбирает рабочие SNI-прокси IPv4 для Spotify и безопасно обновляет `hosts`.

[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-1DB954.svg)](./LICENSE)
[![CI](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml/badge.svg)](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Faboris1/Spotify-ipfinder?color=1DB954&label=Release)](https://github.com/Faboris1/Spotify-ipfinder/releases)
[![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Windows](https://img.shields.io/badge/Windows-10%20%7C%2011-191414?logo=windows&logoColor=1DB954)](#)

![Spotify-ipfinder](./assets/preview.png)

</div>

---

Быстрая консольная утилита на Go без внешних зависимостей для Windows. Она проверяет доступность API, веб-плеера, авторизации и обложек Spotify — включая `misc.scdn.co` для обложки «Любимых треков» — и атомарно записывает выбранный IP в системный файл `hosts` с резервными копиями и откатом в одну команду.

## Возможности

- **Параллельная проверка (~10 сек):** двухэтапный пайплайн сначала отсеивает кандидатов по `open.spotify.com`, затем параллельно проверяет все 18 основных доменов Spotify.
- **Обложки «Любимых треков» и CDN:** по умолчанию проверяются `i.scdn.co` и `misc.scdn.co`, а флаг `--extra-cdn` добавляет ещё 4 домена с обложками.
- **Детект геоблокировок:** анализирует ответы и редиректы `open.spotify.com` и `accounts.spotify.com`, отбрасывая адреса с ограничением по региону.
- **Сортировка по медианному пингу:** делает 3 замера на каждый живой IP, сортирует по числу прошедших доменов и медиане задержки, а неудачные пинги опускает в конец.
- **Прямые TLS-проверки:** задаёт `Proxy: nil` (в обход `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY`) и проверяет сертификаты TLS 1.2+ по настоящему имени хоста Spotify.
- **Строгая проверка публичных IPv4:** отсеивает не-IPv4, локальные, loopback и зарезервированные адреса до записи в `hosts`.
- **Атомарное обновление `hosts`:** управляет только блоком `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder`, один раз создаёт `hosts.orig.backup`, сохраняет пользовательские и adblock/sinkhole-строки и сверяет их перед заменой файла.
- **Бережное хранение `ips.txt`:** нерабочие адреса не удаляются, пока не указан `--prune` и не найден хотя бы один рабочий IP.
- **Автозапрос UAC:** поднимает права администратора через `ShellExecuteW` только при изменении или восстановлении `hosts` (флаг `--check` работает без прав администратора).
- **Ноль внешних зависимостей:** используется только стандартная библиотека Go.

## Установка

### Готовый бинарник

Скачайте `Spotify-ipfinder.exe` со страницы [Releases](https://github.com/Faboris1/Spotify-ipfinder/releases) и положите в отдельную папку — рядом будут храниться бэкапы, `ips.txt` и `results.txt`.

### Через Go

```powershell
go install github.com/Faboris1/Spotify-ipfinder/cmd/Spotify-ipfinder@latest
```

<details>
<summary>Сборка из исходников</summary>

```powershell
git clone https://github.com/Faboris1/Spotify-ipfinder.git
cd Spotify-ipfinder
go vet ./...
go test -count=1 -cover ./...
go build -trimpath -ldflags="-s -w" -o Spotify-ipfinder.exe ./cmd/Spotify-ipfinder
```

</details>

## Использование

```powershell
# Интерактивный режим: проверить IP, выбрать вариант из таблицы, обновить hosts и сбросить DNS
.\Spotify-ipfinder.exe

# Только проверка (без UAC и без изменения hosts и ips.txt)
.\Spotify-ipfinder.exe --check

# Автовыбор лучшего рабочего IP и очистка нерабочих записей из ips.txt
.\Spotify-ipfinder.exe --auto --prune

# Восстановление hosts из резервной копии (или удаление блока утилиты) и сброс DNS
.\Spotify-ipfinder.exe --restore
```

### Флаги

| Флаг | По умолчанию | Описание |
|---|---|---|
| `--check` | `false` | Только проверка IP без прав администратора и без изменения `hosts`/`ips.txt` |
| `--auto` | `false` | Автоматически выбрать лучший рабочий IP без интерактивного меню |
| `--extra-cdn` | `false` | Добавить 4 дополнительных CDN-домена обложек (`seeded-session-images`, `lineup-images`, `thisis-images`, `charts-images.scdn.co`) |
| `--prune` | `false` | Удалить нерабочие IP из `ips.txt` (только если найден хотя бы один рабочий) |
| `--restore` | `false` | Восстановить `hosts` из `hosts.orig.backup` или удалить блок `# BEGIN Spotify-ipfinder` |
| `--concurrency` | `32` | Количество параллельных проверок (`>= 1`) |
| `--timeout` | `4s` | Таймаут одного запроса (`> 0`) |
| `--min-pass` | `9` | Минимум прошедших доменов для статуса рабочего IP (`>= 1`) |
| `--version` | `false` | Показать версию и выйти |

## Файлы

Все файлы создаются в той же папке, где лежит `Spotify-ipfinder.exe`:

| Файл | Назначение |
|---|---|
| `ips.txt` | Локальный список IPv4-кандидатов, объединяемый с онлайн-списками; рабочие адреса дописываются (нерабочие удаляются только с `--prune`) |
| `results.txt` | Подробный отчёт последнего запуска: статус, прошедшие/упавшие домены и медианный пинг |
| `hosts.orig.backup` | Исходный снимок системного файла `hosts`, создаётся один раз до первой правки |
| `hosts.backup` | Снимок `hosts`, создаваемый непосредственно перед каждым обновлением |

## Восстановление hosts

Чтобы откатить изменения и сбросить DNS-кэш Windows:

```powershell
.\Spotify-ipfinder.exe --restore
```

Если файл `hosts.orig.backup` существует, он восстанавливается атомарно. Иначе удаляются только блок `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder` и управляемые записи Spotify. После этого перезапустите Spotify.

## Приватность и безопасность

Spotify-ipfinder направляет домены Spotify через **сторонние SNI-прокси (IPv4)**. Все проверки валидируют сертификаты TLS 1.2+ по настоящим именам хостов Spotify, поэтому прокси не может подменить сертификат или расшифровать HTTPS-трафик. При этом оператор прокси видит ваш исходный IP-адрес, SNI-домен, время и объём соединений — используйте на своё усмотрение.

## Лицензия

[Apache-2.0](./LICENSE) — Doni Moore ([@Faboris1](https://github.com/Faboris1)). При распространении и форках сохраняйте указание авторства Doni Moore (Faboris1); не продавайте инструмент в коммерческих целях.
