# Agents

Rules for an agent changing this repo. [CONTRIBUTING.md](CONTRIBUTING.md) applies too.

## Never change the protocol without changing its version

The protocol is everything a client or a viewer sends or reads: the link, the id and key
rules, the frame, the padding buckets, the associated data and the sealed blob in `wire/`,
the endpoints and methods, request and answer headers, status codes and what each one means,
the proof of work, the session JSON inside a blob, and any limit a client is built around.
People run their own share servers, links made by every Piru build in the wild are out there
for up to a year, and nothing on the server's side says so when one of them stops opening.

Every change to the protocol updates, in the same commit:

| What changed | Update |
|---|---|
| Something an existing Piru build or an existing link would fail on: a header, endpoint or field removed or renamed, a new required header, a changed meaning or status code, a change to the sealed blob | Raise `ProtocolVersion` in `wire/version.go`. A new blob format also takes a new version byte and a new associated-data prefix, and the server and the viewer keep accepting the old one for as long as a link can live |
| An addition existing builds ignore: a new optional header in an answer, a new field in health, a new optional key in the session JSON | Keep `ProtocolVersion` and raise MINOR in `Release` |
| A fix that changes nothing a client sees | Raise PATCH in `Release` |

`Release` is in `internal/shares/version.go`. With any of these, also update README.md (the
Versions table and the Interface section), `docs/protocol/README.md`, the vectors in
`docs/protocol/vectors/` with their copy in `wire/testdata/` when the sealed format changes
(`node docs/protocol/vectors/generate.mjs` writes the file; never edit it by hand or change
its shape, since Piru's tests and the viewer's read it), and the health test that pins the
answer.

When you cannot tell whether a change breaks an existing client, treat it as breaking and ask.

## Piru and the viewer read these numbers

`GET /api/s/health` is how a client knows a share server and what it allows: `version`,
`powBits`, `maxBytes` and the lifetime fields are there for [Piru](https://github.com/kageroumado/piru)
to read before it uploads. The viewer in `web/static` reads the blob, the `ETag` and the
`X-Share-*` headers. A client that checks `version` is cut off by a server that raises it, so
raising `ProtocolVersion` takes two steps, in this order: first ship a Piru that accepts both
versions, then release the server.

## What must stay true

- **No identifier anywhere.** A share id, manage token, hash or address never reaches a log
  line, an error body or a stats count. The takedown logs that it happened.
- **One 404.** Absent, expired, idle, revoked and taken down answer the same bytes.
- **One write per day.** A read writes at most once per UTC day, and only for a share
  without an end date.
- **No time finer than the hour.** Of a write the server stores the day made and the hour
  replaced, a share's end is a whole hour, and nothing a later visitor can read (a header,
  the entity tag, the moment a share stops answering, the stats, a log line) says more.
  `TestWritesAreKnownToTheHour` checks every integer column of the table, so a new one is
  accounted for there.
- **`web/static` and `web/test` are the viewer's.** The server serves those files as they
  are; it never rewrites, templates or inlines them.
- **No host names of any real deployment** in this repo: `shares.example.org` in every
  example. Where a server runs is its operator's business.

## Releasing

After the change is on `main`, tag the commit `v` + `Release` (`v1.0.0`) and create a GitHub
release with that title. Its notes say what changed for someone running a share server, and
the protocol version the release speaks.
