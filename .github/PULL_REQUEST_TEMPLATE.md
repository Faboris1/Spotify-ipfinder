## Summary

Briefly explain what changed and why.

## Checklist

- [ ] `gofmt -l .` produces no output
- [ ] `go vet ./...` passes
- [ ] `go test -count=1 -cover ./...` passes with >= 80% coverage per package
- [ ] New or changed UI strings are updated in both `messages_ru.go` and `messages_en.go` with matching `fmt` verbs (or N/A)
- [ ] No new external dependencies or `replace` directives in `go.mod`
- [ ] PR title and commit messages follow Conventional Commits
