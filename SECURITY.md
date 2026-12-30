# Security Policy

The share server keeps sealed sessions for Piru's public links and serves the page that opens
them. It holds ciphertext and the metadata README.md lists under "What the server sees", for
the times given there. Reports on anything that breaks those statements are welcome.

## Reporting a vulnerability

Please report privately, never as a public issue:

- GitHub's [private vulnerability reporting](https://github.com/kageroumado/piru-shares/security/advisories/new), or
- [@kageroumado on X](https://x.com/kageroumado).

Include what you found, the commit you tested, and steps to reproduce. Expect an answer within a
few days. Once a fix is deployed you are credited, or kept anonymous if you prefer.

## In scope

- **Changing or deleting someone else's share:** a request that replaces or removes a share
  without its manage token, creates over a live id, or creates at an id without the manage
  token that id derives from, which would let a reader put a session of their own behind a
  link that has ended.
- **Telling whether a link ever worked:** any difference, in bytes or in a header, between
  the answers for an id that never existed, one that ended, one that was deleted and one that
  was taken down.
- **The server keeping more than it says:** metadata stored longer or more precisely than
  README.md states (a time of a view, a count of views, the minute a share was made or
  replaced), or an identifier (a share's id, a
  manage token or its hash, an address) reaching a log, an error answer or the stats.
- **One caller exhausting the host or locking others out:** disk, memory or another
  address's budget taken past the documented bounds, or a create accepted without its proof
  of work.
- **The page:** script or markup from a share's contents running in the viewer, the viewer
  loading from or sending to another origin, the key or the opened session leaving the
  browser, or anything the page stores there.
- **The sealed format:** a blob that opens under another id or key, or a wire blob whose
  length says more than which of three sizes it is.

What a share contains, and what Piru leaves out of one, are the app's side: report those to
[Piru](https://github.com/kageroumado/piru/security/advisories/new).

## Known and accepted

- **The link is the key.** Whoever has the whole link reads the share, and the link sits in
  the browser's history and in whatever it was sent through.
- **The host serves the page that reads the key.** Whoever controls a share server, or the
  proxy or CDN in front of it, can serve a page that sends keys away. README.md says so, and
  says what avoids it: your own server, or the offline link.
- **A proxy or CDN in front of the server sees each request's address, time and path.**

Test against a server you run yourself (`go run ./cmd/piru-shares -data /tmp/piru-shares-dev`),
never against one that carries other people's links.
