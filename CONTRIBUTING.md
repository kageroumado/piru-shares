# Contributing

Bug reports and fixes are welcome. The server is frozen in scope: it stores sealed blobs, hands
them out by id, deletes them when they end and serves one page. A change that makes it parse,
index or keep more is declined.

## Before a pull request

```bash
gofmt -l .                 # prints nothing
go vet ./...
go test -race ./...
deploy/install_test.sh
node --test web/test/*.test.mjs
```

## Rules

- **The protocol is versioned.** A change to what a client sends or reads moves
  `wire.ProtocolVersion` or `shares.Release` in the same commit, as [AGENTS.md](AGENTS.md)
  says. README.md's Versions section lists them.
- **The wire is shared with the app and the viewer.** A change to the link, the sealed blob,
  an endpoint, a header or an answer changes Piru's Swift and Kotlin code and `web/static`
  too. Change `wire/`, the vectors in `docs/protocol/vectors/` (and the copy in
  `wire/testdata/`), `docs/protocol/README.md` and the Interface section of README.md in the
  same pull request, and say which app change goes with it.
- **Every bound has a test.** A new limit, expiry or refusal comes with a test that reaches
  it over HTTP, using the injectable clock in `internal/shares/shares_test.go`.
- **README.md stays true.** What the server stores and for how long is a promise to users. A
  change to a column, a header or a retention time updates "What the server sees" in the
  same commit.
- **Logs carry no identifiers.** No share id, manage token or hash, address or blob in a log
  line, an error answer or a stats count. `TestNothingIdentifyingIsLoggedOrAnswered` reads
  everything the server writes; a new log line or error joins its scenario.
- **A gone id is a gone id.** Every way a share can be absent answers through
  `Server.notFound`, with no body, so the answers stay identical.
- **The viewer has no dependencies and no build step,** loads nothing from another origin and
  writes a share's text with `textContent` only. The server's Content-Security-Policy is the
  second line behind that, not the first.
- **Comments say what the code does.** The history is in the commit message.

Security reports go through [SECURITY.md](SECURITY.md), never a public issue.

By contributing you agree that your work is licensed under GPL-3.0-only.
