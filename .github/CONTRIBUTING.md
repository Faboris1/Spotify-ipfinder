# Contributing to Spotify-ipfinder

Thanks for helping improve `Spotify-ipfinder`. Pull requests, bug reports, and small fixes are welcome.

## Development setup

- Go `1.27.5` or newer (matching `go.mod`)
- `CGO_ENABLED=0` for builds (no C toolchain required)
- Keep external dependencies minimal: `go.mod` stays limited to the existing Charm v1.x packages (`bubbletea`, `lipgloss`, `termenv`). Do not add new third-party dependencies or `replace` directives.

Build locally:

```powershell
$env:CGO_ENABLED = "0"
go build -o Spotify-ipfinder.exe ./cmd/Spotify-ipfinder
```

## Checks before opening a pull request

CI runs on both Linux (`-race`) and Windows. Run these locally before pushing:

```powershell
gofmt -w .
go vet ./...
go test -count=1 -timeout=60s -cover ./...
```

Requirements enforced by CI and review:

- Every package must keep at least 80% statement coverage.
- Keep production functions at 50 lines or fewer and non-test source files under 800 lines.
- All user-facing strings must exist in both `internal/i18n/messages_ru.go` and `internal/i18n/messages_en.go` with matching `fmt` format verbs.
- Use LF (`\n`) line endings in source and markdown files.
- Never commit generated executables, local logs, or personal network data.

## Commit messages and PR titles

CI checks commit messages and pull request titles for Conventional Commits format:

```text
<type>(<optional scope>): <short summary>
```

Allowed types: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`.

Examples:

- `fix(hosts): preserve custom entries on restore`
- `docs: clarify --doctor IPv6 output`
- `test(i18n): verify format verbs for update keys`

## Licensing

By submitting a pull request, you agree that your contribution is licensed under the repository's license: **GNU AGPL-3.0-or-later** (see [LICENSE](../LICENSE)).
