<div align="center">

# Spotify-ipfinder

**English** | [Русский](./README.ru.md)

Windows utility with a system tray flyout and CLI that finds working proxy IPs for Spotify (including Liked Songs covers) and updates hosts safely.

[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-1DB954.svg)](./LICENSE)
[![CI](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Faboris1/Spotify-ipfinder?sort=semver&color=1DB954&label=Release)](https://github.com/Faboris1/Spotify-ipfinder/releases)
[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Windows](https://img.shields.io/badge/Windows-10%20%7C%2011-191414?logo=data:image/svg%2Bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCIgZmlsbD0iIzFEQjk1NCI+PHBhdGggZD0iTTAgMy40NDlMOS43NSAyLjF2OS40NTFIMG0xMC45NDktOS42MDJMMjQgMHYxMS40SDEwLjk0OU0wIDEyLjZoOS43NXY5LjQ1MUwwIDIwLjY5OU0xMC45NDkgMTIuNkgyNFYyNGwtMTIuOS0xLjgwMSIvPjwvc3ZnPg==)](https://github.com/Faboris1/Spotify-ipfinder/releases)

![Spotify-ipfinder Tray](./assets/preview-tray.png)

</div>

---

Spotify-ipfinder is a single-file native Go `.exe` for Windows (no Python, no `curl.exe`). It collects IPv4 candidates from 7 public GitHub hosts lists, your local `ips.txt`, and the active IP already in `hosts`, then checks Spotify's domains over HTTPS with geo-block response body verification, including `misc.scdn.co` for the Liked Songs cover. Ping is the median of 3 TCP connections to the proxy (typically 80–150 ms). Before changing anything, it saves an immutable `hosts.orig.backup` plus rotating timestamped copies in `backups/` (20 kept by default) and edits only a `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder` block so existing `0.0.0.0` adblock rules stay intact.

## What's inside

- Native Win32 + GDI+ tray flyout with three tabs: Overview (live Bezier ping graph and recent events), IPs (one-click server list), and Settings (switches for watchdog, pause, auto-restart, notifications, and autostart). It ships without WebView2 or CGO as a single ~9.4 MB `.exe` with 0% idle CPU, handles Per-Monitor DPI scaling (100–200%), respects the Windows reduced-motion setting, and supports full keyboard navigation.
- Left-clicking the tray icon toggles the flyout, and right-clicking opens a dark Windows context menu. The background 4-domain watchdog (`open.spotify.com`, `api.spotify.com`, `accounts.spotify.com`, `misc.scdn.co`) checks for geo-blocks and dropped internet before switching IPs and skips surprise UAC popups.
- Arrow-key Bubble Tea terminal menu and live `--watch` dashboard showing a ping sparkline, next-check countdown, recent event log, and hotkeys (`r` full scan, `l` quick 4-domain test, `p` pause/resume, `s` restart Spotify, `q` quit).
- `--doctor` diagnostics with IPv6 (`AAAA`) leak detection, `hosts` conflict scan, a passive GitHub Releases update check (`auto_update_check` in `config.json`), and a transient write-check probe that cleans up immediately.
- Optional zero-UAC autostart via Windows Task Scheduler (`/RL HIGHEST`). `--autostart install` copies the binary to `%ProgramFiles%\Spotify-ipfinder\` and runs it with `--tray --silent` at logon so startup stays hidden in the tray.
- Elevated `hosts` backups live in `%ProgramData%\Spotify-ipfinder\`, and elevated Spotify restarts de-elevate back to the regular user token via Explorer.
- Persistent settings in `config.json` (including `auto_update_check`, on by default) with automatic fallback to `%LOCALAPPDATA%\Spotify-ipfinder` when the exe folder is read-only. Read-only modes never write to disk.

<details>
<summary>Terminal UI preview</summary>

<p align="center">
  <img src="./assets/preview.png" alt="Spotify-ipfinder CLI">
</p>

</details>

## Install

Download `Spotify-ipfinder.exe` from [Releases](https://github.com/Faboris1/Spotify-ipfinder/releases) and double-click it. On first launch it asks for a language (RU/EN) and opens the arrow-key menu; you can switch later via menu option `6` or the tray. It asks for administrator rights only when modifying `hosts` or Task Scheduler, and option `3` launches the tray icon and opens the flyout.

Or install with Go (requires Go 1.27.5+):

```powershell
go install github.com/Faboris1/Spotify-ipfinder/cmd/Spotify-ipfinder@latest
```

<details>
<summary>Build from source</summary>

```powershell
go build -trimpath -ldflags="-s -w -X main.appVersion=2.2.1" -o Spotify-ipfinder.exe ./cmd/Spotify-ipfinder
go test ./...
```

</details>

## Usage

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

| Flag | Default | Description |
|---|---|---|
| `--apply` | `false` | Probe IPs, pick one from the table, and update `hosts` (skips the menu) |
| `--check` | `false` | Probe IPs only, without admin rights or disk writes (exits with code `1` if none work) |
| `--status` | `false` | Show `hosts`, cover, backup, `ips.txt`, and Spotify status (no admin rights) |
| `--auto` | `false` | Pick the top-ranked working IP without prompting |
| `--restart-spotify` | `false` | Restart Spotify after updating or restoring `hosts` |
| `--extra-cdn` | `false` | Include 4 extra image CDN domains (`seeded-session-images`, `lineup-images`, `thisis-images`, `charts-images.scdn.co`) |
| `--prune` | `false` | Remove dead IPs from `ips.txt` when at least one working IP is found |
| `--restore` | `false` | Restore `hosts.orig.backup`, or remove the managed block if no backup exists |
| `--tray` | `false` | Run the system tray icon with the background watchdog |
| `--silent` | `false` | Start the tray hidden without opening the flyout window (requires `--tray`) |
| `--watch` | `false` | Open the live terminal watchdog dashboard |
| `--doctor` | `false` | Run system, `hosts`, IPv6, and update diagnostics (runs a transient write-check probe that cleans up immediately) |
| `--pick` | `""` | Test and apply a specific public IPv4 address (rejects IPs below `--min-pass`) |
| `--remove` | `false` | Remove the managed block and any loose non-sinkhole entries for managed Spotify domains from `hosts` |
| `--dry-run` | `false` | Do not write anything to disk or edit `hosts` (exits with code `1` if no working IPs are found) |
| `--data-dir` | `""` | Custom directory for `config.json`, `ips.txt`, `backups/`, and logs |
| `--hosts-path` | `""` | Custom path to the `hosts` file |
| `--autostart` | `""` | Manage Task Scheduler autostart: `install` or `uninstall` |
| `--concurrency` | `32` | Parallel probes (`>= 1`) |
| `--timeout` | `4s` | Per-request timeout (`> 0`) |
| `--min-pass` | `9` | Minimum passed domains to count an IP as working (`>= 1`) |
| `--no-color` | `false` | Disable ANSI colors and spinner animations (also respects `NO_COLOR`) |
| `--lang` | `""` | UI language: `ru` or `en` (defaults to saved `config.json` or `ru`) |
| `--version` | `false` | Print version and exit |

## Restore hosts

Run `.\Spotify-ipfinder.exe --remove` to drop the managed `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder` block and any loose non-sinkhole entries for managed Spotify domains, while keeping other entries and `0.0.0.0` adblock rules.

To roll back completely, run `.\Spotify-ipfinder.exe --restore` or pick option `5` in the menu. It restores `hosts.orig.backup` if present, or removes only the managed block if no backup exists.

## Privacy

The public IPs come from third-party SNI proxies. Traffic stays TLS-encrypted, so proxies cannot read it, though their operators can still see your IP address, requested domains, and connection time.

## Attribution

The general concept of checking public SNI proxy IPs against Spotify domains and updating Windows `hosts` was inspired by the batch script [mreclick/zapret-spotify-ipfinder](https://github.com/mreclick/zapret-spotify-ipfinder).

Spotify-ipfinder is an independent implementation written from scratch in Go by Doni Moore ([@Faboris1](https://github.com/Faboris1)). No source code, scripts, assets, or files from that repository were copied or reused. This codebase is an original work rather than a fork or derivative work, and is licensed under GNU AGPL-3.0-or-later.

## License

[GNU AGPL-3.0-or-later](./LICENSE) — Doni Moore ([@Faboris1](https://github.com/Faboris1))
