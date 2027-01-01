# Contributing

Issues and pull requests are welcome.

- Go code lives in `src/` (standard library only — please keep it that way).
- Run `cd src && go vet ./... && go test ./...` before submitting.
- Never commit secrets, vault data, or personal addresses; config examples use placeholders.
- Security-sensitive changes (auth, path handling, secret scanning) need a test case.
