# zapret-spotify-ipfinder-go

Быстрая автономная CLI-утилита на чистом Go для Windows без внешних зависимостей. Находит рабочие IP-адреса прокси для Spotify (включая `misc.scdn.co` для обложек «Любимых треков»), проверяет их на геоблокировку, измеряет медианную задержку (пинг) и атомарно обновляет системный файл `hosts` с безопасным резервным копированием.

---

## ⚠️ IMPORTANT NOTICE / ВАЖНОЕ УВЕДОМЛЕНИЕ

**English:**
This project (**zapret-spotify-ipfinder-go**) is developed by **Doni Moore (Faboris1)** and distributed under the Apache License 2.0 (<https://github.com/Faboris1/zapret-spotify-ipfinder-go>). Per the author's explicit terms:
- **NO COMMERCIAL SELLING**: You are strictly prohibited from selling this software, its code, or any services based on it.
- **ATTRIBUTION IS REQUIRED**: Appropriate credit must be given to the author (**Doni Moore (Faboris1)**) and the repository (<https://github.com/Faboris1/zapret-spotify-ipfinder-go>).
- **NO COPYING AS YOUR OWN**: Do not claim this code as your own without proper attribution or forking.
- You are allowed to modify the code for personal use.

**Русский:**
Проект **zapret-spotify-ipfinder-go** создан автором **Doni Moore (Faboris1)** и распространяется под лицензией Apache 2.0 (<https://github.com/Faboris1/zapret-spotify-ipfinder-go>). Согласно условиям автора:
- **ЗАПРЕТ НА ПРОДАЖУ**: Строго запрещено продавать данное программное обеспечение, его код или любые услуги на его основе.
- **ОБЯЗАТЕЛЬНОЕ УКАЗАНИЕ АВТОРА**: Обязательно указывайте автора (**Doni Moore (Faboris1)**) и ссылку на репозиторий (<https://github.com/Faboris1/zapret-spotify-ipfinder-go>).
- **НЕЛЬЗЯ ВЫДАВАТЬ ЗА СВОЁ**: Не выдавайте этот код за собственный без указания авторства или форка.
- Разрешено изменять код для личного использования.

---

## Возможности

- **Параллельная проверка (~5–15 сек)**: загрузка онлайн-списков, первичная проверка (`open.spotify.com`) и полная проверка всех доменов выполняются через ограниченный пул горутин с корректной обработкой `Ctrl+C`.
- **Поддержка `misc.scdn.co` и `--extra-cdn`**: проверяется доступность обложки «Любимых треков» (Liked Songs); при необходимости флаг `--extra-cdn` добавляет дополнительные CDN-домены Spotify (`seeded-session-images`, `lineup-images`, `thisis-images`, `charts-images`).
- **Проверка геоблокировки**: GET-проверки `open.spotify.com` и `accounts.spotify.com` отклоняют ответы и редиректы с признаками региональной блокировки (`not available in your country`, `/unavailable`, `/geoblock`).
- **Медианный пинг и корректная обработка сбоев**: задержка определяется как медиана нескольких замеров; если все попытки завершились ошибкой, IP помечается как «ошибка» и сортируется после адресов с успешно измеренным пингом.
- **Обход системного прокси и строгий TLS**: HTTP-транспорт явно задаёт `Proxy: nil` и прямое `tcp4`-подключение к тестируемому IP с полной проверкой сертификатов TLS 1.2+ по `ServerName`.
- **Строгая RFC-валидация публичных IPv4**: отсеиваются IPv6, IPv4-in-IPv6 mapped-адреса, а также приватные, loopback, link-local, CGNAT, документационные, multicast и зарезервированные диапазоны.
- **Атомарный `hosts` с маркерами и бэкапами**: записи Spotify изолированы между `# BEGIN zapret-spotify-ipfinder` и `# END zapret-spotify-ipfinder`. Исходный файл сохраняется один раз в `hosts.orig.backup`, а перед каждым обновлением создаётся `hosts.backup`; пользовательские записи, комментарии и adblock/sinkhole-правила не затрагиваются.
- **Безопасная работа с `ips.txt`**: дедупликация с сохранением порядка и защита от очистки файла при использовании `--prune`, если рабочих IP не найдено.
- **Безопасное повышение прав (UAC)**: запрос прав администратора выполняется напрямую через WinAPI `ShellExecuteW` (`"runas"`) без вызова внешних оболочек.
- **Ноль внешних зависимостей**: используется только стандартная библиотека Go — никаких `cmd.exe`, PowerShell или `curl.exe` для сетевых запросов и парсинга.

---

## Требования

- **Windows 10 / 11** (64-бит).
- **Go 1.22+** — требуется только при сборке из исходного кода.

---

## Установка

### 1. Готовый бинарный файл (Releases)

Скачайте `spotify-ipfinder.exe` со страницы [Releases](https://github.com/Faboris1/zapret-spotify-ipfinder-go/releases).

### 2. Через `go install`

```powershell
go install github.com/Faboris1/zapret-spotify-ipfinder-go/cmd/spotify-ipfinder@latest
```

### 3. Локальная сборка из исходников

```powershell
go build -trimpath -ldflags="-s -w" -o spotify-ipfinder.exe ./cmd/spotify-ipfinder
```

Запуск проверок и тестов:

```powershell
go vet ./...
go test -v -cover ./...
```

---

## Использование

Обычный запуск (запросит права администратора, проверит IP, покажет таблицу и меню выбора, обновит `hosts` и сбросит DNS-кэш):

```powershell
.\spotify-ipfinder.exe
```

Проверка без изменения `hosts` и `ips.txt` (права администратора не требуются):

```powershell
.\spotify-ipfinder.exe --check
```

Автоматический выбор лучшего IP с очисткой нерабочих адресов из `ips.txt`:

```powershell
.\spotify-ipfinder.exe --auto --prune
```

Восстановление `hosts` из `hosts.orig.backup` (или удаление управляемого блока `zapret-spotify-ipfinder`) со сбросом DNS-кэша:

```powershell
.\spotify-ipfinder.exe --restore
```

---

## Флаги командной строки

| Флаг | По умолчанию | Описание |
|------|--------------|----------|
| `--check` | `false` | Только проверка IP: без UAC, не изменяет `hosts` и `ips.txt` |
| `--auto` | `false` | Автоматически выбрать лучший рабочий IP без интерактивного меню |
| `--extra-cdn` | `false` | Добавить дополнительные CDN-домены Spotify (`seeded-session-images`, `lineup-images`, `thisis-images`, `charts-images`) |
| `--prune` | `false` | Заменить `ips.txt` только рабочими IP (не очищает файл, если рабочих IP нет) |
| `--restore` | `false` | Восстановить `hosts` из `hosts.orig.backup` или удалить блок `zapret-spotify-ipfinder`, затем сбросить DNS-кэш |
| `--concurrency` | `32` | Число параллельных проверок (`>= 1`) |
| `--timeout` | `4s` | Таймаут одного HTTP/TLS-запроса (`> 0`) |
| `--min-pass` | `9` | Минимум прошедших доменов, чтобы считать IP рабочим (`>= 1`) |
| `--version` | `false` | Показать версию и выйти |

---

## Файлы рядом с `.exe`

| Файл | Назначение |
|------|-----------|
| `ips.txt` | Локальный список IP-кандидатов (читается при запуске и дополняется найденными рабочими IP) |
| `results.txt` | Подробный отчёт с датой, оценкой доменов, пингом и статусом каждого IP |
| `hosts.orig.backup` | Неизменяемая копия оригинального `hosts`, создаётся один раз |
| `hosts.backup` | Копия `hosts` непосредственно перед последним обновлением |

---

## Приватность и безопасность

Публичные IP из онлайн-списков — это сторонние SNI-прокси (reverse proxy), поддерживаемые сообществом. Соединение с доменами Spotify остаётся защищённым TLS 1.2+ с полной проверкой сертификатов (содержимое трафика зашифровано), однако оператор прокси видит ваш исходный IP, целевые SNI-домены и время подключений. Используйте только те списки, которым доверяете; при необходимости верните исходный `hosts` командой `--restore`.

---

*Copyright 2026 Doni Moore (Faboris1) — <https://github.com/Faboris1/zapret-spotify-ipfinder-go>*
