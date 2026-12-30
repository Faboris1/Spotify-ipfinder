<div align="center">

# Spotify-ipfinder

**English** | [Русский](./README.ru.md)

Windows CLI that finds working proxy IPs for Spotify (including Liked Songs covers) and updates hosts safely.

[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-1DB954.svg)](./LICENSE)
[![CI](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Faboris1/Spotify-ipfinder/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Faboris1/Spotify-ipfinder?sort=semver&color=1DB954&label=Release)](https://github.com/Faboris1/Spotify-ipfinder/releases)
[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Windows](https://img.shields.io/badge/Windows-10%20%7C%2011-191414?logo=data:image/svg%2Bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCIgZmlsbD0iIzFEQjk1NCI+PHBhdGggZD0iTTAgMy40NDlMOS43NSAyLjF2OS40NTFIMG0xMC45NDktOS42MDJMMjQgMHYxMS40SDEwLjk0OU0wIDEyLjZoOS43NXY5LjQ1MUwwIDIwLjY5OU0xMC45NDkgMTIuNkgyNFYyNGwtMTIuOS0xLjgwMSIvPjwvc3ZnPg==)](https://github.com/Faboris1/Spotify-ipfinder/releases)

![Spotify-ipfinder](./assets/preview.png)

</div>

---

Spotify-ipfinder pulls candidate IPv4 addresses from 7 public GitHub hosts lists plus your local `ips.txt`, then tests Spotify's domains over HTTPS with geo-block checks. That includes `misc.scdn.co`, which serves the Liked Songs cover. Ping is the median of 3 TCP connections to the proxy server itself (usually around 80–150 ms, without HTML download time). Once you pick an address, it backs up your original `hosts` to `hosts.orig.backup` and writes only a `# BEGIN Spotify-ipfinder` / `# END Spotify-ipfinder` block.

## Install

Download `Spotify-ipfinder.exe` from [Releases](https://github.com/Faboris1/Spotify-ipfinder/releases) and double-click it. It opens a simple menu with arrow-key navigation, asks for administrator rights only when applying or restoring `hosts`, and offers to restart Spotify afterward.

Or install with Go (requires Go 1.27.5+):

```powershell
go install github.com/Faboris1/Spotify-ipfinder/cmd/Spotify-ipfinder@latest
```

<details>
<summary>Build from source</summary>

```powershell
go build -trimpath -ldflags="-s -w -X main.appVersion=1.1.0" -o Spotify-ipfinder.exe ./cmd/Spotify-ipfinder
go test ./...
```

</details>

## Usage

```powershell
.\Spotify-ipfinder.exe --check
.\Spotify-ipfinder.exe --status
.\Spotify-ipfinder.exe --auto --prune --restart-spotify
.\Spotify-ipfinder.exe --restore
```

| Flag | Default | Description |
|---|---|---|
| `--apply` | `false` | Probe IPs, pick one from the table, and update `hosts` (skips the menu) |
| `--check` | `false` | Probe IPs only, without admin rights or edits to `hosts` and `ips.txt` |
| `--status` | `false` | Show `hosts`, cover, backup, `ips.txt`, and Spotify status (no admin rights) |
| `--auto` | `false` | Pick the top-ranked working IP without prompting |
| `--restart-spotify` | `false` | Restart Spotify after applying or restoring `hosts` |
| `--extra-cdn` | `false` | Include 4 extra image CDN domains (`seeded-session-images`, `lineup-images`, `thisis-images`, `charts-images.scdn.co`) |
| `--prune` | `false` | Remove dead IPs from `ips.txt` when at least one working IP is found |
| `--restore` | `false` | Restore `hosts.orig.backup`, or remove the managed block if no backup exists |
| `--concurrency` | `32` | Parallel probes (`>= 1`) |
| `--timeout` | `4s` | Per-request timeout (`> 0`) |
| `--min-pass` | `9` | Minimum passed domains to count an IP as working (`>= 1`) |
| `--no-color` | `false` | Disable ANSI colors and spinner animations (also respects `NO_COLOR`) |
| `--version` | `false` | Print version and exit |

## Restore hosts

Run `.\Spotify-ipfinder.exe --restore` or pick option `4` in the menu. It restores `hosts.orig.backup` if present, or removes only the managed block while leaving other entries and `0.0.0.0` adblock lines untouched.

## Privacy

The public IPs come from third-party SNI proxies. Traffic stays TLS-encrypted, so proxies cannot read it, though their operators can still see your IP address, requested domains, and connection time.

## License

[Apache-2.0](./LICENSE) — Doni Moore ([@Faboris1](https://github.com/Faboris1))
