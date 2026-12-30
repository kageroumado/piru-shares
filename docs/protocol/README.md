# Piru public share links

How [Piru](https://github.com/kageroumado/piru) turns one session into a link that opens in a
browser, written so that another program can make such links, open them, or serve them, and
interoperate with Piru. It describes protocol 1: what Piru 1.20 seals, what a share server
stores, and what the viewer in [`web/static`](../../web/static) opens.

A share is a session's JSON, compressed, padded and sealed on the device under a key that
exists only in the link. A share server stores the sealed bytes under an id and never
sees the key. Its own interface, limits and flags are in the
[server README](../../README.md#interface); this page has the formats.

This is a reference to skim: the formats, the constants, and the rules each side has to
follow. [`wire/`](../../wire) is the same contract as Go, and [`vectors/`](vectors/) holds
worked examples.

| Section | Defines |
|---|---|
| [Conventions](#conventions) | encodings and names |
| [The link](#the-link) | the id, the key, where each travels |
| [The sealed blob](#the-sealed-blob) | compression, the frame and its padding, the seal, opening |
| [The manage token](#the-manage-token) | replacing and deleting without an account |
| [The share server](#the-share-server) | the requests a client makes, in order; the proof of work |
| [The session](#the-session) | every field of the JSON inside a share |
| [The offline link](#the-offline-link) | a link that carries the session itself |
| [A viewer](#a-viewer) | what a page that opens links must and must not do |
| [Test vectors](#test-vectors) | the worked examples |

## Conventions

- **base64url** is RFC 4648 §5 without padding. A value has one accepted spelling: no `=`,
  no whitespace, no `+` or `/`, and no stray bits after the last byte.
- **hex** is lower-case.
- `‖` joins byte strings. `uint32_be` is four bytes, most significant first.
- **Times** are Unix seconds, UTC. A **day** is a UTC day.
- `shares.example.org` stands for a share server's host.

## The link

```
https://shares.example.org/s/<id>#<key>
```

| Part | Is | Length |
|---|---|---|
| `id` | The first 12 bytes of a hash of the [manage token](#the-manage-token), base64url | 16 characters, `^[A-Za-z0-9_-]{16}$` |
| `key` | 32 random bytes, base64url: an AES-256-GCM key used for this one share | 43 characters |

- **The id is the share's address on the server.** It is in the path of every request.
- **The key is in the fragment,** the part after `#`. A browser keeps the fragment to
  itself: it is in no request, so no server, proxy or CDN receives it. Whoever has the whole
  link can read the share, and nobody else can.
- The path is `/s/` on every share server, and the API is under `/api/s/` on the same origin,
  so a link's origin is all a viewer needs.
- A client draws a fresh manage token, and so a fresh id, and a fresh key for every link. It
  never reuses a key under another id.

## The sealed blob

What the server stores and a reader fetches, called the wire blob:

```
deflated = raw-DEFLATE(json)                               RFC 1951, no zlib or gzip wrapper
frame    = uint32_be(len(deflated)) ‖ deflated ‖ zeros     as long as the smallest bucket it fits
aad      = UTF8("piru-public-share/1|" + id)
wire     = 0x01 ‖ nonce ‖ AES-256-GCM(frame, key, nonce, aad) ‖ tag
```

| | Bytes |
|---|---|
| Version byte | 1, always `0x01` |
| Nonce | 12 |
| Tag | 16 |
| Buckets, the only frame lengths | 4,096 · 16,384 · 65,536 |
| Wire blob, so exactly one of | 4,125 · 16,413 · 65,565 |
| Largest `deflated` | 65,532 |
| Largest inflated JSON | 2,097,152 (2 MiB) |

**Sealing**

1. Encode the [session](#the-session) as UTF-8 JSON.
2. Compress it as raw DEFLATE. Two deflate implementations give different bytes for the same
   text, which is fine: nothing compares deflated bytes.
3. Build the frame: the four-byte length, the deflated bytes, then zero bytes up to the
   smallest bucket that holds them. A session whose deflated bytes pass 65,532 does not fit a
   share: the client says so and offers to leave something out.
4. Draw 12 fresh random bytes as the nonce, **for every seal**: the first, and every later
   update of the same share. A nonce used twice under one key gives up both plaintexts.
5. Seal the frame with AES-256-GCM under the key, with the nonce and with `aad`.
6. Put the version byte and the nonce in front of the ciphertext and its tag.

- **Padding hides the length.** A server, and anyone watching the transfer, learns which of
  three sizes a share is and nothing finer: not how many doses or notes, not how long a note.
- **The id is in the associated data,** so a blob opens only under the id it was sealed for.
  A server cannot answer one link with another link's blob, even between two links that
  shared a key.
- **Padding is zeros.** It is inside the seal, so its value tells an observer nothing, and
  zeros make the vectors reproducible. An opener ignores it.

**Opening**

1. Check that the id matches `^[A-Za-z0-9_-]{16}$` and the key decodes to exactly 32 bytes.
2. Fetch `GET /api/s/<id>`. Refuse a body that is not 4,125, 16,413 or 65,565 bytes or does
   not start with `0x01`.
3. Open bytes 13 onward with AES-256-GCM: the key, the nonce in bytes 1…12, and `aad`. A
   failure means a wrong key, a wrong id or a changed blob; an opener cannot tell which and
   says the link does not open.
4. Read the first four bytes of the frame as `n`. Refuse `4 + n` past the frame's length.
5. Inflate the next `n` bytes as raw DEFLATE, stopping with an error past 2 MiB of output.
   Refuse a stream that ends early or leaves bytes of the `n` unread.
6. Decode strict UTF-8, parse JSON, and read it as [the session](#the-session).

Every primitive is in a platform's own library: AES-GCM and SHA-256 in Web Crypto, CryptoKit
and `javax.crypto`; raw DEFLATE as `DecompressionStream("deflate-raw")`, Apple's `Compression`
(`COMPRESSION_ZLIB`) and `java.util.zip.Inflater(true)`.

## The manage token

A share has no owner account. What lets the device that made it replace or delete it is a
token only that device holds.

- At creation the client draws 32 random bytes, the manage token, and keeps them with the
  link. The token names the share:

  ```
  id = base64url(SHA-256(UTF8("piru-public-share/1|id|") ‖ token)[0…12])
  ```

- Every request that writes sends `Authorization: Bearer <base64url(token)>`: the create, each
  replace and the delete. On a create the server derives the id from the token, refuses a path
  that names another (403), and stores `SHA-256(token)`. On a replace or a delete it hashes
  what it is given and compares with what it stored, in constant time, for a missing share
  too.
- **Why the id comes from the token.** Everyone who reads a share holds its key. If a client
  chose its id freely, a reader could wait for the share to end or be deleted, create a new
  one at the same id, and the old link would open a session the reader wrote. An id that only
  its token creates stays with the device that made the link.
- The server holds the hash and never the token, so its database opens no share for
  management. The token is not the key and is never in a link: someone who reads a share
  cannot change it.
- A client that loses the token can no longer replace or delete the share. It ends on its
  own at its end date, or 30 days after it was last opened or updated.

## The share server

The requests a client makes, in the order it makes them. Status codes, headers and limits are
in the [server README](../../README.md#endpoints).

**Before the first upload to a host:** `GET /api/s/health`. A share server answers

```json
{"version":1,"release":"1.0.0","maxBytes":65565,"powBits":16,"defaultTTLSeconds":2592000,"maxTTLSeconds":31536000,"allowsIndefinite":true,"inactivityExpirySeconds":2592000}
```

| Field | Is |
|---|---|
| `version` | The protocol this page describes: 1. A client refuses a number it does not know |
| `release` | The server program's version, for a person to read |
| `maxBytes` | The largest wire blob it stores: 65,565 |
| `powBits` | The proof of work a create needs; 0 for none |
| `defaultTTLSeconds` | The lifetime of a share created without `X-TTL-Seconds` |
| `maxTTLSeconds` | The longest lifetime it accepts |
| `allowsIndefinite` | Whether `X-TTL-Seconds: 0`, a share without an end date, is accepted |
| `inactivityExpirySeconds` | How long after its last opened day such a share ends |

**To create a share**

1. `GET /api/s/challenge` → `{"challenge":"…","bits":16,"expires":1766700000}`.
2. Find a solution ([Proof of work](#proof-of-work)).
3. `PUT /api/s/<id>` with the wire blob as the body and

   ```
   If-None-Match: *
   Authorization: Bearer <base64url(token)>
   X-TTL-Seconds: <0, or 3600…31536000>          optional
   X-PoW-Challenge: <challenge>
   X-PoW-Solution: <digits>
   ```

   201 means stored. The share ends at the first whole UTC hour at or after its lifetime
   has passed. 409 means the id is taken: draw a new token, which gives a new id, seal again
   (the id is in the associated data) and solve again (the id is in the proof). 403 means the
   token does not create the id in the path. 400 with
   `{"error":"challenge"}` means the challenge is unknown or has expired: start at step 1.

**To update it,** while a live session changes: seal the new JSON under the same id and key
with a fresh nonce, and `PUT /api/s/<id>` with `Authorization: Bearer <token>`. No proof of
work. The blob may be of another size. `X-TTL-Seconds`, when sent, restarts the lifetime.

**To read it:** `GET /api/s/<id>`. The answer carries an `ETag`; a reader that polls sends
it back in `If-None-Match` and gets 304 while nothing changed. Three headers say when, each as Unix seconds:

| Header | Is | Unit |
|---|---|---|
| `X-Share-Updated` | When the blob was last written | The whole UTC hour it happened in: a write at 14:37:12 reads 14:00:00 |
| `X-Share-Expires` | When the share ends, for one with an end date | A whole UTC hour, the first at or after the lifetime has passed |
| `X-Share-Idle-Expires` | When a share without an end date would end if nobody opened it again | A UTC midnight |

A share server keeps and tells the time of a write to the hour, which is what
`publishedHourEpoch` inside the share already says, and no finer. Its `ETag` is a function
of the blob alone, and it sends no `Last-Modified`.

**To delete it:** `DELETE /api/s/<id>` with `Authorization: Bearer <token>`. 204 means gone,
and so does 404: a client treats both as done.

**A share that is gone answers 404** with no body, whether it never existed, ended, was
deleted or was taken down. A reader shows one message for all of them.

### Proof of work

A create costs its sender a little computation, so that filling a server costs more than
asking it to.

```
digest = SHA-256(UTF8(challenge) ‖ ":" ‖ UTF8(id) ‖ ":" ‖ UTF8(solution))
```

- `solution` is 1 to 20 ASCII digits. It is valid when `digest` starts with at least `bits`
  zero bits, counted from the most significant bit of the first byte.
- A client counts up from 0 in decimal until one works: about 2^`bits` hashes, so 65,000 at
  the usual 16.
- A challenge is an opaque string, valid until `expires` (120 seconds). The server keeps no
  list of them; a restarted server refuses all earlier ones.
- The id is hashed with the solution, so a solution is worth nothing for another id, and an
  id can be created once.

## The session

The JSON inside a share: one session, resolved on the device into exactly what a page
draws. A reader computes nothing pharmacological from it. Its `kind` is
`piru-public-session` and its version `v` is 1.

**Rules for a reader**

- Refuse `v` greater than 1 as made by a newer Piru, and anything else that is not `v` 1 of
  this `kind` as unreadable.
- Ignore keys this page does not name.
- Treat every value as untrusted: check its type, clamp its numbers, and apply the caps
  below. A share is opened by whoever has the link, and a link can be made by any program.
- **Caps:** `doses` 200, `lanes` 100, `eliminations` 100, `classWarnings` 200, `pkFindings`
  200, `notes` 500, `descriptors` 40 per note, `samples` 256 per curve. Past a list's cap the
  rest is dropped; a curve with more than 256 samples or fewer than 2 is no curve. Free text
  is cut at 4,000 characters for display, a one-line label at 200.

**Times.** Every `…Sec` field is whole seconds. `tSec`, `endSec`, `startSec`, `t50Sec`,
`t90Sec` and `clearedSec` count from the session's first included dose, which is at 0.
`durSec` is a length. The five fields of `phases` count from their own dose's `tSec`.

**Curves.** `samples` are integers 0…255, evenly spaced over `durSec` from the curve's start:
sample `i` of `n` sits at `i / (n − 1)` of the way. For a dose's `curve` and for a lane, 255
is the top of the one intensity axis every curve of the session shares, the axis Piru's own
timeline uses, so a dose's strength is already in its height. For an elimination, sample
`s` is `s / 255 × peakAmount` in `unit`.

**Colors.** `color` is three Display P3 components, each 0…1. No color string is ever in the
JSON.

### Top level

| Field | Type | Is |
|---|---|---|
| `v` | integer | 1 |
| `kind` | string | `piru-public-session` |
| `app` | string | The Piru version that made it, such as `1.20` |
| `lang` | string | The language tag the text was written in (`en`, `zh-Hans`): route names, phase text, interaction text and descriptor names are in it |
| `timeMode` | string | `relative`: only times from the start are shown. `clock`: `startEpoch` is set and a reader may show clock times |
| `startEpoch` | integer or null | The Unix second of the first included dose, with `timeMode` `clock`; otherwise null. Published only when the owner chose clock times |
| `publishedHourEpoch` | integer | When this blob was sealed, truncated to the whole hour. Rewritten on every update |
| `isLive` | boolean | The session was still going when this was sealed |
| `autoUpdate` | boolean | The owner's device replaces the share as the session changes. A reader polls only when this and `isLive` are true |
| `title` | string or null | The session's title, as the owner chose to publish it |
| `summary` | string or null | The session's summary text, when the owner included notes |
| `doses` | array | [Doses](#doses), in the order logged |
| `lanes` | array | [Lanes](#lanes): one stacked curve per substance |
| `eliminations` | array | [Eliminations](#eliminations): the modeled amount in the body per substance |
| `classWarnings` | array | [Class warnings](#class-warnings) between the session's substances |
| `pkFindings` | array | [Pharmacokinetic findings](#pharmacokinetic-findings) from the literature |
| `notes` | array | [Notes](#notes), when the owner included them |

### Doses

| Field | Type | Is |
|---|---|---|
| `name` | string | The substance as the owner sees it on their own screen, a relabel included |
| `amount` | number or null | The amount, in `unit` |
| `unit` | string or null | `mg`, `µg`, `mL`, `drinks`, … |
| `amountText` | string or null | The amount as Piru writes it (`150 mg`, `~2 drinks`). A reader shows this, and falls back to `amount` and `unit` |
| `unknown` | boolean | The amount was logged as unknown |
| `approximate` | boolean | The amount was logged as approximate |
| `route` | string or null | `oral`, `sublingual`, `buccal`, `insufflation`, `inhalation`, `intravenous`, `intramuscular`, `subcutaneous`, `transdermal`, `topical`, `rectal`, `other` |
| `routeText` | string or null | The route's name in `lang` |
| `tSec` | integer | When it was taken |
| `endSec` | integer or null | When it ended, for a dose taken over a while; null for one taken at once |
| `color` | [r, g, b] | The substance's color |
| `background` | boolean | A daily medication, included because the owner chose to include those |
| `endsInSleep` | boolean | The substance is one whose effect on sleep the app speaks of (a stimulant, for example), so its "ended" is drawn as the moon rather than the plain end mark |
| `phases` | object or null | `onsetEnd`, `comeupEnd`, `peakEnd`, `offsetEnd`, `afterEnd`: seconds from this dose's `tSec` at which each phase ends, in that order. null for a dose Piru cannot model |
| `curve` | object or null | `durSec`, `samples`, and `shapeOnly`: true when the height carries no dose information and only the shape is meant. null for a dose Piru cannot model |

A dose without `phases` and `curve` is still a dose: it is in the list with its time and
amount.

### Lanes

One curve per substance with every redose stacked in, as Piru's timeline draws it. A reader
draws lanes as given and never adds curves together itself. A modeled dose whose substance
has no lane is drawn from its own `curve`.

| Field | Type | Is |
|---|---|---|
| `name` | string | The substance |
| `color` | [r, g, b] | Its color |
| `doseCount` | integer | How many doses are stacked in it |
| `startSec`, `durSec` | integer | Where the curve starts and how long it runs |
| `samples` | array | The stacked intensity |

### Eliminations

| Field | Type | Is |
|---|---|---|
| `name`, `color`, `doseCount` | | As in a lane |
| `model` | string | `firstOrder`, `zeroOrder`, or `unknown` when Piru has no kinetics for the substance. With `unknown`, every field below is null |
| `halfLifeMin` | number or null | The half-life used, in minutes, with `firstOrder` |
| `unit` | string or null | The unit of `peakAmount` |
| `startSec`, `durSec` | integer or null | Where the curve starts and how long it runs |
| `peakAmount` | number or null | The largest modeled amount in the body |
| `t50Sec`, `t90Sec`, `clearedSec` | integer or null | When the modeled amount in the body falls to 50%, 10% and the cleared level of the total dosed in the group. First-order groups search from the moment the amount peaks and call 3% cleared; zero-order groups (alcohol) count what is still to clear after the last dose starts, including what is in the gut or still being drunk, and call 2% cleared. A level not reached within the model's horizon reads as the horizon. null for `model: unknown` |
| `samples` | array or null | The amount over time, as a fraction of `peakAmount` |

### Class warnings

Interactions between classes of substances in the session, from Piru's interaction rules.

| Field | Type | Is |
|---|---|---|
| `severity` | string | `caution`, `unsafe` or `dangerous` |
| `a`, `b` | string | The two substances, by the names in `doses` |
| `detail` | string | The rule's sentence, in `lang` |

### Pharmacokinetic findings

What a study measured when two things were taken together. They carry no severity.

| Field | Type | Is |
|---|---|---|
| `subject` | string | The substance whose levels change |
| `with` | string | The counterpart in the source's own words, often a class (`CYP2D6 inhibitors`) |
| `mechanism` | string or null | Why, such as `CYP2D6 inhibition` |
| `effect` | string | What was measured |
| `source` | object or null | `label` (such as `pmid:15784655`) and `url`. A reader makes `url` a link only when it parses as `https:` with a host and no credentials, and shows the label as text otherwise |

### Notes

| Field | Type | Is |
|---|---|---|
| `tSec` | integer | The moment the note is about |
| `kind` | string | `observation` (written unprompted), `checkIn` (written from a check-in) or `summary` |
| `text` | string or null | The note's text |
| `shulgin` | integer or null | 0…4: ±, +, ++, +++, ++++ on Shulgin's scale |
| `mood`, `energy`, `social` | integer or null | −3…+3 each |
| `worked` | integer or null | −1, 0, +1: less than usual, about right, more than usual |
| `descriptors` | array | Effects the owner picked: `name`, and `domain` (the group it belongs to), both in `lang` |
| `heartRate` | number or null | Beats a minute near the note's time, when the owner included heart rate |

### What is never in a session

Piru leaves these out whatever the owner chooses: the profile's name and picture, body
weight, places and coordinates, the time zone, any internal identifier, a dose's own private
note and tags, product names beyond the displayed title, injection sites, inventory, anyone
else's side of a shared session, and raw health samples. Notes, daily medications, heart rate
and clock times are in only when the owner turned each on for that link.

A program that makes links holds itself to the same: the server cannot check it, since it
cannot read a share.

## The offline link

```
https://shares.example.org/s/#v1:<base64url(raw-DEFLATE(json))>
```

A link with no id and no key: the fragment holds the session itself, compressed. Opening it
asks the server for the page and for nothing else, and the page asks for no data.

- **Nothing in it is encrypted.** It needs no key because it is stored nowhere: whoever has
  the link has the session, exactly as with a sealed link, and nothing else exists to protect.
- It cannot be updated or deleted. It is the session as it was when the link was made.
- A reader inflates it under the same 2 MiB bound and reads it as [the session](#the-session).
- Piru offers it when the whole link is at most 6,000 characters. A reader accepts longer.

## A viewer

The page in [`web/static`](../../web/static) is the reference viewer. Any page that opens
these links follows the same rules, because the JSON it draws was written by a stranger:

- **Text goes in as text.** Every string from a session reaches the page through
  `textContent` or its equivalent, never as markup.
- **Colors are numbers.** Check three finite numbers, clamp them, and write
  `color(display-p3 r g b)` yourself.
- **Links are `https:` only,** opened without a referrer.
- **Load nothing from another origin and send nothing to one.** The key is in the page's
  address; a script or a request from elsewhere is a way out for it. The reference server
  sends a Content-Security-Policy that enforces this, and a viewer served any other way
  needs its own.
- **Keep nothing.** No cookie, no storage: the link is the only copy of the key a browser
  should hold.
- **Poll gently.** Only a share with `isLive` and `autoUpdate`, at most once a minute, with
  `If-None-Match`, and no longer than 19 hours after `publishedHourEpoch`.
- **A share that fails says one thing.** A wrong key, a changed blob and a truncated one get
  the same message, and it holds nothing from the link.

## Test vectors

[`vectors/public-share-vectors.json`](vectors/public-share-vectors.json) holds worked
examples. Piru's tests, the viewer's tests and this repository's `wire` tests read the same
file, so a value there is one every implementation computes or accepts.
`node docs/protocol/vectors/generate.mjs` writes it from fixed inputs.

| Key | Covers |
|---|---|
| `aadPrefix`, `buckets`, `wireLengths` | the constants above |
| `seal[]` | two sessions, one per bucket up to 16,384: `manageTokenBase64URL`, the `id` it creates, `key`, `nonceHex`, the `json`, its `deflatedBase64`, the `bucket`, and the wire blob as `wireBase64` with its `wireLength` and `wireSHA256`. Opening `wireBase64` with `key` and `id` gives a frame whose deflated bytes inflate to `json` |
| `manage` | a token as base64url, the `id` it creates, and its SHA-256 as hex, which the server stores |
| `pow` | a challenge, an id, `bits` 16, the smallest decimal `solution` and its `digestHex` |
| `offline` | a session's `json` and its offline `link` |

A test opens `wireBase64` and compares the JSON. Sealing the vector's frame with its key and
nonce gives `wireBase64` byte for byte; deflating `json` yourself need not give
`deflatedBase64`.

## When this and Piru disagree

Piru is the reference. If a client or viewer built from this page and Piru disagree about a
byte, that is an error in the page: please open an issue on this repository.

## License

The text in this folder is licensed under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). The files in `vectors/` are
dedicated to the public domain under
[CC0 1.0](https://creativecommons.org/publicdomain/zero/1.0/).

Anyone may implement this protocol, in any program, under any license. Piru and piru-shares
are GPL-3.0; a client, a server or a viewer written from this page is not a derivative of
either.
