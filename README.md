<div align="center">

# Spotify-ipfinder

**English** | [Русский](./README.ru.md)

Windows utility with a system tray flyout and CLI that finds working proxy IPs for Spotify (including Liked Songs covers) and updates `hosts` safely.

[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-1DB954.svg)](./LICENSE)
[![CI](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Faboris1/Spotify-ipfinder?sort=semver&color=1DB954&label=Release)](https://github.com/Faboris1/Spotify-ipfinder/releases)
[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Windows](https://img.shields.io/badge/Windows-10%20%7C%2011-191414?logo=data:image/svg%2Bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCIgZmlsbD0iIzFEQjk1NCI+PHBhdGggZD0iTTAgMy40NDlMOS43NSAyLjF2OS40NTFIMG0xMC45NDktOS42MDJMMjQgMHYxMS40SDEwLjk0OU0wIDEyLjZoOS43NXY5LjQ1MUwwIDIwLjY5OU0xMC45NDkgMTIuNkgyNFYyNGwtMTIuOS0xLjgwMSIvPjwvc3ZnPg==)](https://github.com/Faboris1/Spotify-ipfinder/releases)

![Spotify-ipfinder Tray](./assets/preview-tray.png)

</div>

---

Spotify-ipfinder is a single-file native Go `.exe` for Windows (no Python, no `curl.exe`, no WebView2). It gathers IPv4 candidates from 7 public GitHub hosts lists, Smart DNS over HTTPS, DNS pools, your local `ips.txt`, and whatever IP is currently in `hosts`. It then tests Spotify domains over HTTPS and verifies response bodies against geo-blocks, including `misc.scdn.co` and `i.scdn.co` for covers, and resolves regional hosts from `apresolve.spotify.com`. If the fastest server fails on covers, it picks a separate cover fallback IP automatically. Ping is the median of 3 TCP connects (typically 80–150 ms). Before the first edit it saves `hosts.orig.backup`, keeps 20 timestamped copies in `backups/`, and only touches its own `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder` block so existing `0.0.0.0` adblock rules stay intact. New releases on GitHub install in place after a SHA-256 check.

## Quick start

1. Download `Spotify-ipfinder.exe` from [Releases](https://github.com/Faboris1/Spotify-ipfinder/releases).
2. Double-click it. On the first run, pick your language (`RU` or `EN`). You can change it later from the tray header or menu option `6`.
3. Press `3` in the terminal menu to launch the tray icon and open the flyout panel.
4. Click **Find Best IP**. Approve the Windows UAC prompt if asked so the app can write to `hosts`.
5. Restart Spotify (or click **Restart** in the flyout).

If you prefer Go, install with Go 1.27.5+:

```powershell
go install github.com/Faboris1/Spotify-ipfinder/cmd/Spotify-ipfinder@latest
```

<details>
<summary>Build from source</summary>

```powershell
go build -trimpath -ldflags="-s -w -X main.appVersion=2.3.11" -o Spotify-ipfinder.exe ./cmd/Spotify-ipfinder
go test ./...
```

</details>

## Using the tray app

Left-click the tray icon next to the clock to open or close the flyout panel (arrow keys, Tab, and Esc work too). Right-click it for a dark quick menu with the same core actions. Elevated `hosts` backups go into `%ProgramData%\Spotify-ipfinder\`, and restarting Spotify from an elevated instance drops back to your normal user session via Explorer.

### The three tabs

**Overview** shows the active IP, a live Bezier ping graph, domain count, cover status (with a `Covers · fallback` badge when a separate cover IP is used), and recent events. From here you can run **Find Best IP**, click **Quick Check** (the button animates while probing and prints the ping or failure right on the button and in Recent Activity), or click **Restart** to bounce Spotify. If a scan found a server while auto-apply was off or UAC was skipped, an amber card lets you apply it in one click. When a newer GitHub release is available, an update banner appears with an **Update tool** button that downloads the `.exe`, checks its SHA-256 hash, swaps the file, and restarts the tray.

**IPs** lists every working server from the last scan, sorted by domain pass count and ping, with cover status on each row. Click any server to switch to it immediately.

**Settings** has 6 switches saved to `config.json` (falling back to `%LOCALAPPDATA%\Spotify-ipfinder` if the `.exe` folder is read-only):

- **Background watchdog** checks `open.spotify.com`, `api.spotify.com`, `accounts.spotify.com`, and `misc.scdn.co` in the background, verifies your internet is actually up before blaming a proxy, and avoids surprise UAC popups.
- **Pause monitoring** holds automatic checks until you resume or scan manually.
- **Auto-restart Spotify** bounces Spotify after a proxy IP change.
- **Windows notifications** turns tray balloon notifications on or off.
- **Autostart (no UAC)** registers a Windows Task Scheduler job (`/RL HIGHEST`) by copying the `.exe` to `%ProgramFiles%\Spotify-ipfinder\` and launching it with `--tray --silent` at logon.
- **Auto-check updates** periodically checks GitHub Releases (with ETag caching) for newer versions.

Below the switches, **Remove hosts** clears only Spotify-ipfinder's entries, **Restore hosts** rolls back to `hosts.orig.backup`, and the bottom row opens the data folder, log file, manual update check, or quits the app.

### Tray icon colors

| Color | State |
|---|---|
| Green | Connected and working |
| Pulsing bright green | Scanning for working IPs |
| Amber | Checking connection, pending UAC approval, or offline |
| Red | Error applying IP or reading/writing `hosts` |
| Gray | Paused or starting up |

## Troubleshooting

**Covers or Liked Songs not loading?**
The scanner checks `misc.scdn.co` and `i.scdn.co` and sets a separate cover fallback IP when the fastest API proxy doesn't serve artwork. If playlists still miss images, run a scan with `--extra-cdn` to include 4 more `scdn.co` image hosts.

**Spotify activity missing in Discord?**
Enable Spotify in Discord under **Settings -> Connections**. Let a scan finish so regional hosts from `apresolve.spotify.com` are updated in `hosts`, then restart both Spotify and Discord.

**Nothing works even after applying an IP?**
Run menu option `4` or `.\Spotify-ipfinder.exe --doctor`. It checks for IPv6 (`AAAA`) records overriding IPv4 `hosts` entries, conflicting rules from other tools, update status, and runs a quick write test that cleans up after itself.

**How to undo everything?**
Open **Settings** in the tray and click **Restore hosts**, or run menu option `5` / `.\Spotify-ipfinder.exe --restore`. That restores `hosts.orig.backup` (or removes only the managed block if no backup exists). To remove the managed Spotify entries while keeping the rest of `hosts` and `0.0.0.0` adblock rules intact, use **Remove hosts** or `.\Spotify-ipfinder.exe --remove`.

<details>
<summary>Terminal UI preview</summary>

<p align="center">
  <img src="./assets/preview.png" alt="Spotify-ipfinder CLI">
</p>

</details>

## CLI usage

Double-clicking opens the arrow-key menu. You can also run `--watch` for a live terminal dashboard with a ping sparkline, countdown, and hotkeys (`r` full scan, `l` quick 4-domain check, `p` pause/resume, `s` restart Spotify, `q` quit).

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

| Flag | Default | Description |
|---|---|---|
| `--apply` | `false` | Probe IPs, pick one from the table, and update `hosts` (skips the menu) |
| `--check` | `false` | Probe IPs only, without admin rights or disk writes (exits `1` if none work) |
| `--status` | `false` | Show `hosts`, cover, backup, `ips.txt`, and Spotify status (no admin rights) |
| `--auto` | `false` | Pick the top-ranked working IP without prompting |
| `--restart-spotify` | `false` | Restart Spotify after updating or restoring `hosts` |
| `--extra-cdn` | `false` | Include 4 extra image CDN domains (`seeded-session-images`, `lineup-images`, `thisis-images`, `charts-images.scdn.co`) |
| `--prune` | `false` | Remove dead IPs from `ips.txt` when at least one working IP is found |
| `--restore` | `false` | Restore `hosts.orig.backup`, or remove the managed block if no backup exists |
| `--tray` | `false` | Run the system tray icon with the background watchdog |
| `--silent` | `false` | Start the tray hidden without opening the flyout window (requires `--tray`) |
| `--watch` | `false` | Open the live terminal watchdog dashboard |
| `--doctor` | `false` | Run system, `hosts`, IPv6, and update diagnostics (cleans up its write-check probe) |
| `--pick` | `""` | Test and apply a specific public IPv4 address (rejects IPs below `--min-pass`) |
| `--remove` | `false` | Remove the managed block and loose non-sinkhole entries for managed Spotify domains |
| `--dry-run` | `false` | Do not write anything to disk or edit `hosts` (exits `1` if no working IPs are found) |
| `--data-dir` | `""` | Custom directory for `config.json`, `ips.txt`, `backups/`, and logs |
| `--hosts-path` | `""` | Custom path to the `hosts` file |
| `--autostart` | `""` | Manage Task Scheduler autostart: `install` or `uninstall` |
| `--concurrency` | `32` | Parallel probes (`1..128`) |
| `--timeout` | `4s` | Per-request timeout (`> 0`) |
| `--min-pass` | `9` | Minimum passed domains to count an IP as working (`>= 1`) |
| `--no-color` | `false` | Disable ANSI colors and spinner animations (also respects `NO_COLOR`) |
| `--lang` | `""` | UI language: `ru` or `en` (defaults to saved `config.json` or `ru`) |
| `--version` | `false` | Print version and exit |

## Privacy

The public IPs come from third-party SNI proxies. Traffic stays TLS-encrypted, so proxies cannot read it, though their operators can still see your IP address, requested domains, and connection time.

## Attribution

The general concept of checking public SNI proxy IPs against Spotify domains and updating Windows `hosts` was inspired by the batch script [mreclick/zapret-spotify-ipfinder](https://github.com/mreclick/zapret-spotify-ipfinder).

Spotify-ipfinder is an independent implementation written from scratch in Go by Doni Moore ([@Faboris1](https://github.com/Faboris1)). No source code, scripts, assets, or files from that repository were copied or reused. This codebase is an original work rather than a fork or derivative work, and is licensed under GNU AGPL-3.0-or-later.

## License

[GNU AGPL-3.0-or-later](./LICENSE) — Doni Moore ([@Faboris1](https://github.com/Faboris1))
