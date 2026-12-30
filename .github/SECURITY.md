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

- **Self-updates**: downloads come from pinned GitHub release URLs and are verified with SHA-256 before replacing the binary.
- **Network requests**: outbound HTTP requests use an SSRF-safe dialer that blocks private and loopback IP ranges.
- **Elevated backups**: backups stored under `%ProgramData%` apply explicit DACLs so unprivileged accounts cannot tamper with them.
- **UAC IPC**: temporary directories used to pass commands to elevated helper processes are restricted with user-SID DACLs.
- **Spotify restarts**: when running elevated, Spotify is restarted through Explorer at medium integrity so the desktop client does not inherit administrator privileges.
- **hosts file safety**: the first run saves an immutable `hosts.orig.backup`, and managed entries live inside a `# BEGIN Spotify-ipfinder` block so unrelated entries stay untouched.

If you find a way around any of these controls, please report it privately through Security Advisories.
