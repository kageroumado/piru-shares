# piru-shares

The share server for [Piru](https://github.com/kageroumado/piru), a dose journal that keeps its
data on the device. Piru can turn one session into a public link that opens in any browser,
with no account on either side. The session is encrypted on the device, and the key travels
in the part of the link after `#`, which a browser never sends. This server keeps the
encrypted copy and serves the page that opens it.

- **Piru uses it only when you make a link.** Until then the app sends nothing here.
- **The server cannot read a share.** It holds ciphertext and never receives the key, so
  neither it nor whoever runs it can open what it stores. It cannot tell a long session from a
  short one either: every share is padded to one of three sizes.
- **Whoever has the whole link can read the session.** The link is the key. Send it only where
  you mean it to be read.
- **A share ends when you say:** after the time you chose (an hour to a year, 30 days if you
  choose nothing), the moment you delete the link in Piru, or, for a link without an end
  date, once nobody has opened or updated it for 30 days. A link opened at least once a month
  never ends on its own: delete it in Piru.
- **What the server can see is this:** how many shares it holds, which of the three sizes each
  one is, the day each was made, the hour it was last replaced, the hour it ends, and for a
  link without an end date the day it was last opened. No count of views, no time of a view,
  and no time of anything finer than the hour.
- **The server writes no IP address to disk or to a log,** and no log line names a share.
- **The page that opens a link comes from the same host as the link.** A host that served a
  different page could read the key from the address bar. That is true of every link of this
  kind; if it matters to you, [run your own](#run-your-own) server, or use Piru's offline link,
  which holds the whole session and asks no server for it.

[What the server sees](#what-the-server-sees) has the full table. The formats, for anyone
writing another client or viewer, are in [docs/protocol](docs/protocol/README.md).

```mermaid
sequenceDiagram
    participant A as Piru
    participant S as Share server
    participant B as Browser
    A->>A: draw a manage token (its hash names the id) and a key, seal the session, pad it
    A->>S: GET /api/s/challenge
    A->>A: solve the proof of work for this id
    A->>S: PUT /api/s/{id} (the sealed blob, the manage token)
    A-->>B: the link https://host/s/{id}#key, sent by the person
    B->>S: GET /s/{id} (the page; the part after # stays in the browser)
    B->>S: GET /api/s/{id}
    S->>B: the sealed blob
    B->>B: open it with the key from the link, draw the session
    A->>S: DELETE /api/s/{id} with the manage token
```

One static binary with the page inside it, one SQLite file, no accounts. Go 1.27.1 or later
builds it:

```bash
go run ./cmd/piru-shares -data /tmp/piru-shares-dev
curl -s http://127.0.0.1:8789/api/s/health
# {"version":1,"release":"1.1.1","maxBytes":65565,"powBits":16,"defaultTTLSeconds":2592000,"maxTTLSeconds":31536000,"allowsIndefinite":true,"inactivityExpirySeconds":2592000}
```

## Versions

A share server has two version numbers. `GET /api/s/health` reports both, and so does the
binary:

```bash
curl -s https://shares.example.org/api/s/health   # {"version":1,"release":"1.1.1",…}
piru-shares -version                              # piru-shares 1.1.1 (protocol 1)
```

| Field | What it numbers | When it changes |
|---|---|---|
| `version` | The protocol: the link, the sealed blob, the endpoints and headers in [Interface](#interface) | Only when a Piru build or a viewer made for the current protocol would fail against the new one |
| `release` | This program, as MAJOR.MINOR.PATCH, tagged `vX.Y.Z` on the [releases page](https://github.com/kageroumado/piru-shares/releases) | With every release: PATCH for a fix, MINOR for an addition existing clients ignore, MAJOR when the protocol version moves |

The page that opens a link is part of the release: it is built into the binary, so a server
always serves the viewer that goes with its protocol.

## Run your own

A share server needs a Linux host with a public name, systemd 247 or later, `curl`, an ssh user
with passwordless `sudo`, and a reverse proxy for TLS. It is small: the unit caps it at 128 MB
of memory and the database at 512 MiB, and lets it reach no address but loopback. `deploy/` holds a systemd unit, a Caddy site and a
deploy script. Copy the unit and the site to the server and edit them there: the deploy script
refuses a checkout with uncommitted changes.

1. Install Caddy and put `deploy/Caddyfile` in `/etc/caddy/Caddyfile` with your host name in
   place of `shares.example.org`. To serve shares from a site you already run, add the two
   `handle` blocks and `handle_errors` to its block instead, and make sure that site keeps no
   access log for `/s/*` and `/api/s/*`: a share's id is in the path.
2. Install `deploy/piru-shares.service` as `/etc/systemd/system/piru-shares.service` and run
   `sudo systemctl daemon-reload && sudo systemctl enable piru-shares`. Set
   `PIRU_SHARES_STORE_BUDGET` and `PIRU_SHARES_MIN_FREE` in it to fit your disk.
3. From a checkout on a machine with Go and a C compiler (the tests run under the race
   detector): `SHARES_SSH=user@host deploy/deploy.sh`. It runs the tests, builds for
   `linux/amd64` (`SHARES_GOARCH=arm64` for ARM), installs the binary, restarts the service,
   checks `/api/s/health` and restores the previous binary if the check fails.
4. Check it from outside: `curl -s https://shares.example.org/api/s/health`, and open
   `https://shares.example.org/s/` in a browser. It says the link is incomplete, which is the
   page working.
5. Check that the proxy logs nothing about a failed request:

   ```bash
   sudo systemctl stop piru-shares
   curl -s -o /dev/null -w '%{http_code}\n' https://shares.example.org/api/s/AAAAAAAAAAAAAAAA   # 502
   sudo journalctl -u caddy --since '-2 min' | grep -e '/api/s/' -e '/s/'                      # prints nothing
   sudo systemctl start piru-shares
   ```

A restart ends every proof-of-work challenge handed out before it (the key that signs them
lives in memory), so a create that was in flight asks for a new challenge. It also starts the
per-address counters again. Stored shares are untouched.

### Flags

Each flag is also read from its environment variable; the flag wins.

| Flag | Env | Default |
|---|---|---|
| `-data` | `PIRU_SHARES_DATA` | required; the directory that holds `shares.db` |
| `-listen` | `PIRU_SHARES_LISTEN` | `127.0.0.1:8789` |
| `-admin-listen` | `PIRU_SHARES_ADMIN_LISTEN` | none: no admin listener |
| `-client-ip-header` | `PIRU_SHARES_CLIENT_IP_HEADER` | none: the socket peer is the caller |
| `-pow-bits` | `PIRU_SHARES_POW_BITS` | `16` |
| `-store-budget` | `PIRU_SHARES_STORE_BUDGET` | `512MiB` |
| `-min-free` | `PIRU_SHARES_MIN_FREE` | `4GiB` |
| `-stats-interval` | `PIRU_SHARES_STATS_INTERVAL` | `15m` |
| `-version` | | prints the release and the protocol version |

- **`-client-ip-header`** names the header your reverse proxy sets to the caller's address
  (`X-Forwarded-For` from Caddy, `CF-Connecting-IP` behind Cloudflare). The server rate-limits
  by the last address in it and accepts the flag only with a loopback `-listen`. Whoever can
  reach the listener can write the header, so only the proxy may reach it. With a CDN in front
  of the proxy, name the CDN's header and let only the CDN reach the proxy. A request without
  a readable header is counted as `client_ip_header_unread` in the stats line and shares the
  proxy's own budgets with every other such request, so a count above zero means the proxy
  sets another header. The proxy has to run on the server's host or in its network namespace.
- **`-pow-bits`** is the work a create must show: a hash with that many leading zero bits,
  0 to 32. 16 is about 65,000 hashes, well under a second on a phone, and each bit more
  doubles it. 0 asks for none: use it only where nobody but you can reach the server.
- **`-store-budget`** is the largest the database may grow, and **`-min-free`** the free space
  a create must leave on the data directory's file system. Past either, a create or an update
  that grows a share gets 503; reading, replacing and deleting go on. A free-space reading
  that fails refuses too. Free space is read on Linux, macOS and FreeBSD; elsewhere the budget
  alone applies. 512 MiB holds about 8,000 shares of the largest size or 115,000 of the
  smallest.
- **`-admin-listen`** turns on the [admin listener](#admin). It must be a loopback address.

### Admin

With `-admin-listen 127.0.0.1:8790` the operator gets two requests, on that listener only:

```bash
curl -s http://127.0.0.1:8790/admin/stats                        # aggregate counts, as JSON
curl -s -X DELETE http://127.0.0.1:8790/admin/s/AAAAAAAAAAAAAAAA  # take a share down: 204, or 404
```

- **Stats** are counts: shares held and their bytes, how many of each size, the day of the
  oldest and the newest, requests by outcome and refusals by reason. No id and no address.
- **A takedown** removes a share by the id in a reported link, without its manage token. The
  operator cannot read the share and does not need to: the report carries the link. The log
  says that a takedown was asked for and whether it removed anything, and never which id.
- **There is no password.** Everyone with a shell on the host can use the listener, which is
  why the flag takes a loopback address and nothing else, and why the reverse proxy must not
  forward `/admin/`. It answers only when the request's `Host` is a loopback address or
  `localhost`, so a web page open on the host cannot reach it through a name of its own.

### Memory and flood protection

The server bounds what it holds:

| Holder | Bound |
|---|---|
| Arriving bodies | 4 MiB in all (reserved by `Content-Length`), 2 at once per address |
| Blobs being read and written out | 128 at once (8 MiB), 16 per address |
| The viewer's files | held once, in memory |
| A proof-of-work challenge | nothing: it is its own proof |
| Limiter maps | two small entries per address that made a request in the last minute, created or replaced a share in the last hour, or stored something today |

Under a load test with the upload pool full, 48 creates and 128 reads at a time and 34,000
rate-limit entries, the process stayed near 60 MB. The unit sets `GOMEMLIMIT=96MiB` and
`MemoryMax=128M`. Connection floods, TLS floods and request floods from many addresses are the
reverse proxy's or CDN's to absorb. The server's own limits cap what one address or one
network can cost it.

Every 429 and 503, and every refused proof of work, is counted by reason in the stats line
(`journalctl -u piru-shares`, every `-stats-interval`) and in `/admin/stats`, so a limit that
real users meet shows as a rising `refused_*` count. Many users behind one shared address
share that address's budgets.

**Keep no backup of the data directory.** A backup extends how long a share exists past the
end its owner chose, and brings a revoked one back. After a lost data directory every link
answers 404, and Piru makes a new link when asked.

## What the server sees

**A share's contents stay sealed.** The session is compressed, padded and encrypted with
AES-256-GCM on the device, under a key drawn for that one link. The key is in the link's
fragment, which browsers keep to themselves: it is in no request, so neither this server nor a
proxy in front of it receives it. The manage token, which is not the key, comes with each
write, and the server keeps only its hash.

**What it stores,** one row per share, until the share ends:

| Data | Why |
|---|---|
| The share's id: 16 characters derived from the manage token the app draws | It is the address of the share |
| The sealed blob: exactly 4,125, 16,413 or 65,565 bytes | The share itself. The three sizes are all the server learns of its length |
| The SHA-256 of the manage token | To let the holder of the token replace or delete the share |
| The UTC day the share was made | For the operator's counts: the day of the oldest share and of the newest |
| The UTC hour its blob was last written | Answered to readers as `X-Share-Updated`, so an open page can say how fresh it is. The session inside a share says when it was published to the hour, and the server keeps no more than that |
| The hour it ends, for a share with an end date | To stop answering then. The end is rounded up to a whole hour, so it does not give away the minute the share was made |
| The UTC day it was last opened or replaced, for a share without an end date | To end it after 30 days unopened. The day only: no time of a view, no count, and a share with an end date gets no such writes at all |

**When a share ends its row is deleted:** at its end date, 30 days after the last day it was
opened or updated, when its owner deletes the link, or when the operator takes it down. From that moment
its id answers exactly what an id that never existed answers, byte for byte, so nobody can
tell from the server whether a link once worked. A janitor removes ended rows every minute;
until it has, they are already unreadable. Freed database pages are zeroed (`secure_delete`),
so a deleted blob leaves `shares.db`, and the janitor truncates the write-ahead log beside it on
every pass, even one whose deletes failed, so a blob deleted for any reason is gone from both
files within a minute.

**No time finer than the hour.** The minute a share was made or replaced is in no column, no
header, no stats count and no log line. An entity tag is a hash of the blob and nothing else,
no answer carries `Last-Modified`, and a share stops answering on a whole hour (or, without
an end date, at a midnight), so watching for its end tells no more.

**In memory only:** rate-limit counters by address and network, the day's creates and stored
bytes by address, and the key that signs proof-of-work challenges. The server reads the
caller's address to rate-limit it and never writes it down. All of it is gone at a restart.

**Logs:** startup, errors without identifiers, and aggregate counts. A share's id, a manage
token or its hash, an address or a blob never appears in one, nor in an error answer or in
the admin stats. `deploy/Caddyfile` keeps no access log and routes proxy errors away from
Caddy's log.

**What others in the path see.** A reverse proxy or CDN in front of the server sees what any
web server sees: each request's address, time and path, and the path of a share holds its id.
It does not see the key. Whether it writes any of that down is its configuration, which is
why the Caddy site here has no access log.

**What the page could do.** The page that opens a link is served by the same host as the
link, and it reads the key from the address bar to decrypt the share in the browser. This
server serves one fixed page, built into the binary, with a Content-Security-Policy that
lets it load nothing from anywhere else and send nothing anywhere else. But a host is trusted
to serve that page and not another: whoever controls the host, or the CDN in front of it,
could serve a page that sends the key away. Nothing a server-side design does removes that.
What does: running the server yourself, or the [offline link](docs/protocol/README.md#the-offline-link),
whose data never leaves the fragment.

**What a reader's browser reveals.** Opening a link tells the server, and its proxy, that
some address asked for that id at that time. The server keeps the day, for links without an
end date, and nothing else. The page sets no cookie, stores nothing in the browser and sends
no `Referer` when a link in it is followed.

## Interface

Protocol version 1 (see [Versions](#versions)). The link, the sealed blob and the session
inside it are in [docs/protocol](docs/protocol/README.md); `wire/` holds what both sides
compute byte for byte, and `docs/protocol/vectors/` the worked examples the app's tests and
the viewer's tests read too.

### Endpoints

| Method and path | Headers | Body | Answer |
|---|---|---|---|
| `GET /api/s/health` | | | `{"version":1,"release":"1.1.1","maxBytes":65565,"powBits":16,"defaultTTLSeconds":2592000,"maxTTLSeconds":31536000,"allowsIndefinite":true,"inactivityExpirySeconds":2592000}` |
| `GET /api/s/challenge` | | | `{"challenge":"…","bits":16,"expires":1766700000}` |
| `PUT /api/s/{id}` to create | `If-None-Match: *`, `Authorization: Bearer <token>`, `X-PoW-Challenge`, `X-PoW-Solution`, optional `X-TTL-Seconds` | the blob | 201 · 400 · 401 · 403 · 409 · 413 · 429 · 503 |
| `PUT /api/s/{id}` to replace | `Authorization: Bearer <token>`, optional `X-TTL-Seconds` | the blob | 200 · 400 · 401 · 404 · 413 · 429 · 503 |
| `GET /api/s/{id}` | optional `If-None-Match` | | 200 with the blob · 304 · 404 · 503 |
| `DELETE /api/s/{id}` | `Authorization: Bearer <token>` | | 204 · 401 · 404 |
| `GET /s/`, `GET /s/{id}` | | | the viewer's page |
| `GET /s/assets/{file}` | | | one of the viewer's files |

- **An id** is exactly 16 characters of `A–Z a–z 0–9 - _`: the first 12 bytes of
  `SHA-256("piru-public-share/1|id|" ‖ token)` in base64url, where `token` is the share's
  32-byte manage token ([why](docs/protocol/README.md#the-manage-token)). The path is read as
  sent; a percent-encoded id is another path.
- **A blob** is the raw sealed bytes, exactly 4,125, 16,413 or 65,565 of them, starting with
  the byte `0x01`. Any other length is 400 (413 past the largest), refused by its
  `Content-Length` before the body is read. A body sent without a length is read up to the
  largest size and held to the same rule.
- **A `PUT` is a create or a replace.** With `If-None-Match: *` it creates, without it it
  replaces. Both carry the manage token as base64url in `Authorization: Bearer`.
- **Create.** A missing or malformed token is 401, and a token that does not create the id in
  the path is 403; the server stores the token's SHA-256 and never the token.
  `X-TTL-Seconds` is the share's lifetime: 3600 to 31536000, or 0 for a share without an end
  date; without the header it is 2592000 (30 days). The share ends at the first whole UTC
  hour at or after its lifetime has passed, so up to an hour later than asked. 409 means the
  id is taken: the client draws another token, which gives another id, and seals again. The
  201 carries the `ETag` and `X-Share-*` headers a read does.
- **Replace** swaps the blob for the holder of the token, sent as base64url in
  `Authorization: Bearer`. The size may change. `X-TTL-Seconds` restarts the lifetime from
  now, rounded up the same way; without it the share ends when it would have. A replace counts as a view. A missing
  or malformed token is 401. A well-formed one is 404 when the id has no share and 401 when
  it is not that share's.
- **Read** answers the blob as `application/octet-stream` with `Cache-Control: no-store` and:
  `ETag`, a hash of the blob; `X-Share-Updated`, the UTC hour in which the blob was last
  written; and either `X-Share-Expires`, the hour the share ends, or for a share without an
  end date `X-Share-Idle-Expires`, the midnight it would end at if nobody opened it again.
  All three are Unix seconds. With the blob's
  `ETag` in `If-None-Match` the answer is 304 with the same headers and no body, which is how
  an open page polls a live session. Both count as a view.
- **404** has no body, and is the same for an id that never existed, one that ended, one that
  was deleted and one that was taken down.
- **Proof of work.** A create asks for a challenge, finds a string of 1 to 20 decimal digits
  such that `SHA-256(challenge ":" id ":" solution)` starts with `bits` zero bits, and sends
  both. A challenge is good for 120 seconds, for any number of ids; a solution is good for the
  one id it was found for, which can be created once. 400 `{"error":"challenge"}` means the
  challenge is unknown or expired (after a restart, every earlier one is): ask for a new one.
  400 `{"error":"proof of work"}` means the solution falls short. With `powBits` 0 the two
  headers are not read.
- **Retry.** Any request under `/api/s/` can be 429. It carries `Retry-After`, the seconds
  until the limit that refused has room. 503 carries it too: 300 when storage is full, 5 when
  the server is busy.
- **Errors** are `{"error":"…"}` in words for a person. Only the two proof-of-work strings
  above are meant to be compared.
- **Every answer** carries `Content-Security-Policy: default-src 'none'; script-src 'self';
  style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none';
  frame-ancestors 'none'; require-trusted-types-for 'script'; trusted-types 'none'`,
  `Cross-Origin-Opener-Policy: same-origin`, `Cross-Origin-Resource-Policy: same-origin`,
  `Referrer-Policy: no-referrer`, `X-Robots-Tag: noindex, nofollow, noarchive` and
  `X-Content-Type-Options: nosniff`. The page and its files are sent with an `ETag`. The page
  has `Cache-Control: no-store`, so Back loads it again and a deleted link shows as gone; its
  files have `Cache-Control: no-cache`.
- **No CORS headers.** The API is for the app and for the page this server serves. A page on
  another site cannot read from it.

### Limits

| | |
|---|---|
| API requests | A burst of 300, then 300 a minute, per address. The page and its files do not count |
| Creates | 10 an hour and 30 a UTC day per address |
| Replaces | 60 an hour per address |
| Stored per address per UTC day | 4 MiB: a create is charged its blob, a replace what it grows by |
| Uploads | 2 bodies at once per address; a body arrives within 5 s plus its length at 16 KiB/s |
| Reads | 16 at once per address |
| Lifetime | 1 hour to 365 days, ending on the next whole hour; without an end date, 30 days from the last day opened |
| The database | `-store-budget`, and `-min-free` left on the disk |

An address is an IPv4 address or an IPv6 /48. Its network, the IPv4 /24 or IPv6 /40, gets four
times each rate and daily amount, and twice the uploads and reads at once. A request that
stores nothing is not charged against the day. The counters live in memory, so a restart
starts them again.

## Tests

```bash
go test -race ./...
deploy/install_test.sh
node --test web/test/*.test.mjs
```

The server tests run a real server over HTTP with an injectable clock; `security_test.go`
holds a test for each claim under [What the server sees](#what-the-server-sees) and
[Limits](#limits). The viewer's tests need Node and no packages; its browser tests
run with Playwright (`npm run e2e` in `web/test`).

## License

The program is GPL-3.0-only, like Piru. The protocol description in `docs/protocol` is
CC BY 4.0 and its test vectors are CC0, and anyone may implement the protocol under any
license ([details](docs/protocol/README.md#license)).
