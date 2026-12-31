# Security Policy

## Supported versions

| Version | Supported |
| ------- | --------- |
| `2.3.x` | Yes       |
| `< 2.3` | No        |

## Reporting a vulnerability

Do not open a public GitHub issue for security bugs. Report them privately through [GitHub Security Advisories](https://github.com/Faboris1/Spotify-ipfinder/security/advisories/new) on `Faboris1/Spotify-ipfinder`.

Include the affected version, Windows build, steps to reproduce, and any sanitized logs or proof of concept. `@Faboris1` will review the report and coordinate a fix before public disclosure.

## Security model

`Spotify-ipfinder` runs locally on Windows and touches the system `hosts` file only when you ask it to apply, remove, or restore entries. Key safeguards in the current design:

- **Self-updates**: downloads come from pinned GitHub release URLs and are verified with SHA-256 before replacing the binary. When elevation is required, the elevated helper independently fetches release metadata, downloads, and verifies the SHA-256 into an Administrator-owned staging directory rather than trusting unprivileged staged files.
- **Network requests**: outbound HTTP requests use a shared SSRF-safe dialer that blocks private, loopback, and special IPv6 address ranges, pins redirect hosts, and strips sensitive headers across redirects.
- **Known folders & DLL loading**: privileged paths (`Program Files`, `ProgramData`) are resolved via `SHGetKnownFolderPath` rather than environment variables, Windows DLL search is locked to `System32` via `SetDefaultDllDirectories` and `NewLazySystemDLL`, and reparse points / symlink ancestors are rejected.
- **Admin-owned backups & UAC IPC**: elevated backups and helper IPC channels live under Administrator-owned `ProgramData\Spotify-ipfinder` directories with protected DACLs (`SYSTEM` and `Administrators` full control; unprivileged accounts cannot own or mutate targets).
- **De-elevated launches**: when running elevated, Spotify restarts and tray file/URL opens are launched through Explorer at medium integrity so child applications do not inherit administrator privileges.
- **hosts file safety**: the first run saves an immutable `hosts.orig.backup`, atomic `hosts` writes preserve existing Windows DACLs, and managed entries live inside a `# BEGIN Spotify-ipfinder` block so unrelated entries stay untouched.

If you find a way around any of these controls, please report it privately through Security Advisories.
