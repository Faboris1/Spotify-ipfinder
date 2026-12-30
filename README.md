<div align="center">

# Spotify-ipfinder

**English** | [Русский](./README.ru.md)

Fast, zero-dependency Go CLI for Windows that finds working Spotify SNI-proxy IPv4 addresses and updates `hosts` safely.

[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-1DB954.svg)](./LICENSE)
[![CI](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml/badge.svg)](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Faboris1/Spotify-ipfinder?color=1DB954&label=Release)](https://github.com/Faboris1/Spotify-ipfinder/releases)
[![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Windows](https://img.shields.io/badge/Windows-10%20%7C%2011-191414?logo=windows&logoColor=1DB954)](#)

![Spotify-ipfinder](./assets/preview.png)

</div>

---

A fast, zero-dependency Go CLI for Windows that finds reachable IPv4 addresses for Spotify API, web player, auth, and cover-art endpoints—including `misc.scdn.co` for the Liked Songs cover—and writes the selected IP into your Windows `hosts` file atomically with backups and instant rollback.

## Features

- **Fast concurrent probing (~10s):** two-stage pipeline filters candidates against `open.spotify.com` first, then checks all 18 default Spotify domains in parallel.
- **Liked Songs cover & CDN coverage:** probes `i.scdn.co` and `misc.scdn.co` by default, with `--extra-cdn` to include 4 additional image CDN hosts.
- **Geo-block detection:** inspects `open.spotify.com` and `accounts.spotify.com` responses and redirects to skip country-restricted endpoints.
- **Median latency ranking:** measures 3 pings per alive IP, sorts by passed domain count then median latency, and places failed pings last.
- **Direct TLS-verified checks:** forces `Proxy: nil` (bypasses `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY`) and verifies TLS 1.2+ certificates against each real Spotify hostname.
- **Strict public IPv4 validation:** rejects non-IPv4, private, loopback, and reserved addresses before touching `hosts`.
- **Atomic `hosts` updates:** manages only a `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder` block, saves `hosts.orig.backup` once before first edit, preserves existing user and sinkhole entries, and verifies preservation before replacing the file.
- **Safe `ips.txt` retention:** keeps existing local candidates unless `--prune` is passed and at least one working IP is found.
- **Automatic UAC elevation:** requests administrator rights via `ShellExecuteW` only when writing or restoring `hosts` (`--check` runs unprivileged).
- **Zero external dependencies:** built solely on the Go standard library.

## Install

### Download binary

Download `Spotify-ipfinder.exe` from the [Releases](https://github.com/Faboris1/Spotify-ipfinder/releases) page and place it in its own folder (backups, `ips.txt`, and `results.txt` are stored next to the executable).

### Go install

```powershell
go install github.com/Faboris1/Spotify-ipfinder/cmd/Spotify-ipfinder@latest
```

<details>
<summary>Build from source</summary>

```powershell
git clone https://github.com/Faboris1/Spotify-ipfinder.git
cd Spotify-ipfinder
go vet ./...
go test -count=1 -cover ./...
go build -trimpath -ldflags="-s -w" -o Spotify-ipfinder.exe ./cmd/Spotify-ipfinder
```

</details>

## Usage

```powershell
# Interactive mode: probe IPs, pick one from the table, update hosts and flush DNS
.\Spotify-ipfinder.exe

# Check only (no admin prompt, does not modify hosts or ips.txt)
.\Spotify-ipfinder.exe --check

# Non-interactive best-IP selection and prune dead entries from ips.txt
.\Spotify-ipfinder.exe --auto --prune

# Restore original hosts file (or remove the managed block) and flush DNS
.\Spotify-ipfinder.exe --restore
```

### Flags

| Flag | Default | Description |
|---|---|---|
| `--check` | `false` | Probe IPs only without admin elevation or editing `hosts`/`ips.txt` |
| `--auto` | `false` | Automatically select the top-ranked working IP without prompting |
| `--extra-cdn` | `false` | Include 4 extra Spotify cover CDN domains (`seeded-session-images`, `lineup-images`, `thisis-images`, `charts-images.scdn.co`) |
| `--prune` | `false` | Remove dead IPs from `ips.txt` (only when at least one working IP is found) |
| `--restore` | `false` | Restore `hosts` from `hosts.orig.backup`, or remove the `# BEGIN Spotify-ipfinder` block if missing |
| `--concurrency` | `32` | Number of concurrent probes (`>= 1`) |
| `--timeout` | `4s` | Timeout per request (`> 0`) |
| `--min-pass` | `9` | Minimum passed domains required to mark an IP as working (`>= 1`) |
| `--version` | `false` | Print version and exit |

## Files

All files are created in the same directory as `Spotify-ipfinder.exe`:

| File | Purpose |
|---|---|
| `ips.txt` | Local candidate IPv4 list merged with online lists; working IPs are appended (dead ones dropped only with `--prune`) |
| `results.txt` | Full report of the latest run with per-IP status, passed/failed domains, and median latency |
| `hosts.orig.backup` | One-time snapshot of your Windows `hosts` file taken before the very first edit |
| `hosts.backup` | Snapshot of `hosts` taken immediately before each update |

## Restore hosts

To undo all changes and flush the Windows DNS cache:

```powershell
.\Spotify-ipfinder.exe --restore
```

If `hosts.orig.backup` exists, it is restored atomically. Otherwise, only the `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder` block and managed Spotify entries are stripped. Restart Spotify afterwards.

## Privacy & Security

Spotify-ipfinder routes Spotify domains through **third-party SNI proxy IP addresses**. All probes verify TLS 1.2+ certificates against Spotify's real hostnames, so a proxy cannot forge Spotify's certificate or decrypt HTTPS traffic—however, the proxy operator can still observe your source IP address, TLS SNI hostname, connection timing, and traffic volume. Use at your own discretion.

## License

[Apache-2.0](./LICENSE) — Doni Moore ([@Faboris1](https://github.com/Faboris1)). Please retain attribution to Doni Moore (Faboris1) in forks and redistributions; do not sell this tool commercially.
