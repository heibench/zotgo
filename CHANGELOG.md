# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Planned and outstanding work is tracked in the
[issue tracker](https://github.com/heibench/zotgo/issues), not here.

## [Unreleased]

### Changed

- **Breaking for scripts.** Exit codes follow a documented table
  ([Exit codes](docs/exit-codes.md)) instead of `1` for every failure (#144).
  A mistake on the command line (an unknown command, subcommand or flag, or a
  missing, malformed or contradictory argument) now exits `64`; an unknown
  command used to exit `3`. A missing environment (Zotero not running or
  unreachable, the Local API off, no write-capable build, a missing or
  rejected key, no active write lease, Web API rate limiting, and `zot doctor`
  reporting not ready) now exits `4`. A request refused on its merits, and a
  write that comes back `partial` or `failed`, still exits `1`. A mistyped
  flag no longer prints the full help text after the error.

### Fixed

- `zot doctor` says what its ping found instead of guessing (#151). It used to
  report "Zotero not running" for any failed ping and "Zotero running" for any
  HTTP answer. It now sorts the ping by what is known to have happened. If the
  connection was refused, it lists the causes in order: Zotero not running,
  Zotero on another port, or `zot` in a container or other network namespace
  where `localhost` is not Zotero's machine. If a connection was made and no
  HTTP response came back before the timeout, it says something is listening
  and did not answer, or that no answer came through the proxy. The ping no
  longer follows redirects, so a redirect reads as an answer from something
  other than Zotero. If a server answered
  without Zotero's `X-Zotero-Version` header, it says something other than
  Zotero is answering. Any other failure, such as
  a dial that timed out, a DNS failure, a hang-up, a `--url` with no scheme, a
  rejected TLS handshake, a response that is not HTTP or a proxy refusing, is
  reported with its error.
  When the ping goes through a proxy from `HTTP_PROXY`, doctor names it and
  points at `NO_PROXY`. All of these still exit `4`.
- **Changed meaning, without a schema bump.** `zot --json doctor` reports
  `zoteroRunning: false` when a server other than Zotero answers; it used to be
  `true`, and the field was documented as "the Connector HTTP server accepted a
  connection". It now means Zotero itself answered, and `reachable` still says
  whether anything did. A script that read `zoteroRunning` as "something
  answered" should read `reachable`. `zot --json doctor` also gains
  `unresponsive`, `probeError` and `proxy`.
- A request that times out after connecting is now an environment fault,
  exiting `4` with a message that points at `zot doctor`, rather than exiting
  `1` with Go's raw "context deadline exceeded". zotgo had treated its own
  request timeout (five seconds locally, thirty on the Web API) as if the caller
  had cancelled. A write that was sent and got no response instead reports
  that it may have succeeded, since a retry could duplicate it, and exits `1`
  like any write whose outcome is unknown.

## [1.0.0-rc.2] - 2026-11-15

The second release candidate, and the first from heibench/zotgo. It adds
`zot item copy`, the module path moved with the repository, and `zot grant`
asks before replacing a live lease. Schema 3 gains the `item-copy` and `item-copies` kinds; no existing
field changed.

### Added

- `zot item copy --from <lib> --to <lib> <item-key>...` copies whole items
  between libraries: the item, its notes and attachments, the bytes of managed
  files, and the annotations on those attachments. Each object reports its own
  status, an item with a failed child reports `partial` rather than created,
  and nothing is rolled back. Both libraries must be named, and the target's
  file editability is checked before anything is written. `--dry-run` shows
  the plan. A copy between two real libraries has not yet been run end to end;
  the plan, tree walk and executor are tested against a fake (#130).

### Changed

- **Breaking for `go install`.** zotgo moved to the heibench organization, so the
  module path is now `github.com/heibench/zotgo`. Install with
  `go install github.com/heibench/zotgo/cmd/zot@latest`. The old path gets no
  further releases: `go install` against it installs an older release or fails
  with a module-path mismatch. Release downloads and git URLs redirect, and the
  documentation is now at <https://heibench.com/zotgo/>.

### Fixed

- `zot grant` no longer replaces a live write lease silently. There is one lease,
  so a new grant displaces the old one, and a short grant could quietly replace a
  long one a running job depended on, which then began failing authorization
  when the short lease expired. Minting over a live lease now names it (id,
  scope, expiry) and replaces it only on an explicit yes; declining leaves it
  untouched and never opens Zotero's authorize prompt. No lease, or an expired
  one, is replaced without asking, as before (#136).

## [1.0.0-rc.1] - 2026-09-11

The first release candidate. Nothing new is added; what changed is that the
schema-3 output contract has now been used on real work rather than only tested,
and the two defects that surfaced are fixed.

Both are safety defaults on `zot grant`, and both are **breaking**. They come
from the same discovery: a lease is authority granted once and spent later, by
something that is not watching, so a default that is merely convenient for every
other command is not good enough here.

The rc period is the wider version of that exercise. Schema 3 is intended to
freeze at 1.0, so the useful thing to report is any field name you would not want
to script against for a year — additions stay cheap after 1.0, renames do not.

### Changed

- **Breaking.** `item.replace` is no longer in the default `zot grant` scope and
  must be named with `--operations`. A full replace resets every field the
  payload omits, so it loses data by the same definition the delete operations
  are withheld under — the design document had already called it "a destructive
  full overwrite" while the default granted it anyway. A lease minted for a
  single `item.create` carried the ability to overwrite any item in the library
  wholesale.

- **Breaking.** `zot grant` now requires an explicit library: pass `--library`
  (`me`, a group name, or a group id) or set `ZOTGO_LIBRARY` for the session. A
  bare `zot grant` previously defaulted to My Library, so the command combined
  the three most expensive choices available — the largest library, the whole of
  it, and every non-destructive operation — behind no arguments at all. Typed
  after a session spent in a group library, it silently offered write authority
  over a library the user was not working in. Every other command's My Library
  default is self-correcting; a lease's is not.

### Fixed

- `creatorSummary` no longer carries Unicode directional isolates into `--json`
  output. Zotero wraps each name in a multi-creator summary with U+2068/U+2069,
  which render as nothing in a terminal and reach a script as unseen control
  characters — so a string comparison against `"Lee and Baranowski"` failed for
  a reason that was invisible on screen. Confirmed identical on Zotero 7.0 and
  10.0.2. `--raw` still passes them through. Thanks to @ump45nose.

- `--file -` now reads stdin on `item create`, `item patch` and `item replace`,
  rather than being treated as a filename. A pipeline written the conventional
  way failed with `open -: no such file or directory`, which sends the reader
  looking for a missing file instead of at the flag. Thanks to @team-humaki.

### Documentation

- `zot item create` now states in `--help` that children are never carried:
  attachments and notes on a source item are not copied and the result does not
  say so. Composing a cross-library copy out of `show` and `create` produced a
  correct metadata record and left the files behind, with `numChildren: 0` the
  only sign.

- `docs/machine-output.md` records that the `--json` DTO is a **read contract,
  not a write schema** — it does not feed the write commands, and `--raw` is the
  round-trippable form.

- `docs/zotero-api.md` records the observed `/connector/import` contract, and
  `AGENTS.md` the version floor (reads and connector ingestion work on Zotero
  7.0; writes need a build with the local write API) and how to isolate a test
  instance.

## [0.12.0] - 2026-08-27

One change, from a contributor report: the write-lease ceiling sat below the
period of the recurring jobs a lease is meant to serve, so a nightly sync failed
closed every day until a human was back at a terminal. Leases may now run up to
30 days, with new friction above the old 24h mark. There is still **no
unexpiring lease** — what the design guarantees is that authority ends on a date
you set, whether or not anyone remembers to revoke it.

### Changed

- `zot grant --ttl` now accepts up to **30 days** (was 24h), so a recurring job
  can hold one lease across its whole cycle instead of failing closed daily until
  a human is at a terminal. A TTL above 24h is long-lived: `zot grant` takes a
  second confirmation naming the concrete end date, and `zot grant status` marks
  the lease `LONG-LIVED` and shows the time it has left. Leases of 24h or less
  behave exactly as before, and the machine-output schema is unaffected.
  ([#93](https://github.com/heibench/zotgo/issues/93))

## [0.11.0] - 2026-08-23

Two threads toward 1.0: CLI-surface ergonomics — renames and a new argument
form, each keeping the old form as a deprecated alias so nothing breaks — and a
**breaking machine-output change**: the write-failure schema is unified and the
schema version bumps to 3.

### Added

- Read aliases under the write nouns: `zot item list`, `item show`, and
  `item search` mirror the top-level `list`/`show`/`search`, and
  `zot collection list` mirrors `collections`. The top-level commands stay
  primary; the aliases share their flags and output verbatim.

### Changed

- `zot tag add` / `tag remove` now take the item key as the first argument
  (`zot tag add KEY urgent todo`); `--item` remains as a deprecated alias.
- The library-wide `zot tag delete` is now `zot tag purge`; `tag delete` remains
  as a deprecated alias. Machine output is unchanged — the `operation` field and
  the `tag.delete` lease operation keep their names.
- `zot attachment import`'s binary-file flag is now `--path`; `--file` remains as
  a deprecated alias. (The `--file` on `item create`/`patch`/`replace`, which
  reads JSON, is unaffected.)
- `zot grant --operations` no longer has an `-o` shorthand; use the long flag.
- **Machine-output schema is now 3** (`--json`/`--jsonl`). The write-failure
  object is unified across every mutation and attachment import: its `code` is
  now a documented string category (`invalid`, `conflict`, `precondition-failed`,
  `too-large`, `not-found`, `rate-limited`, `server-error`, `unknown` for batch
  writes; phase codes for import) instead of an HTTP integer, and the exact HTTP
  status moved to a new optional `httpStatus`. A consumer that read the old
  integer `code` should read `httpStatus`; one that switched on the import phase
  codes is unaffected. Mutation `status` and `operation` are now documented closed
  vocabularies. See [the machine-output contract](machine-output.md).

## [0.10.0] - 2026-08-21

### Fixed

- `zot attachment import` no longer fails on a populated library. Its
  duplicate-detection scan queried the unscoped `/items` route with
  `itemKey`+`itemType`, but Zotero drops the `itemKey` scope once `itemType` is
  added — so the scan walked the entire library and aborted on the first
  attachment under a different parent (it failed on essentially every real
  library, `--dry-run` included). It now reads the parent's children directly
  (the `/items/KEY/children` route, the same transport `zot show` uses) and
  skips any foreign record instead of aborting.
- `zot doctor`'s **Libraries** section now prints before the closing summary, so
  "Ready." reads as genuinely last instead of appearing mid-report.
- A bare key after a grouping noun (`zot attachment KEY`, `note`, `relation`,
  `annotation`) now suggests the right subcommand — e.g. `did you mean "show"?`
  — instead of a bare "No help topic for '…'".
- `zot attachment import --yes` no longer echoes the plan block; on a preflight
  failure that duplicated the outcome's `Parent`/`MD5` lines. The plan block now
  prints only for the interactive confirmation it informs.
- Interactive writes now confirm the endpoint can write *before* prompting, so
  you are no longer asked to approve an operation a Zotero build without the
  local write API cannot perform (the write-capability check moved ahead of the
  confirmation across every write command).

### Added

- Root help now groups commands by task, points newcomers to the first useful
  workflows, and suggests likely commands, nested subcommands, and flags after
  typos. Every command keeps authoritative leaf help under
  `zot <command> --help`.
- Item records in machine output now carry `dateAdded` and `dateModified`
  (Zotero's own timestamps, always present) as the stable primitive for change
  detection and recency, and a `parentKey` on child items surfaced by
  `list --all`. All three are additive; no schema bump.

## [0.9.0] - 2026-08-21

### Added

- `zot doctor` now reports per-library attachment-file editability under a
  **Libraries** section (local endpoint; `data.libraries` in `--json`). A group
  library can be writable yet refuse files, which `local-file-access` alone
  cannot show — so a library that silently never gains attachments is now
  diagnosable. It costs one `POST /connector/getSelectedCollection` and carries
  no ingestion semantics.

- `zot grant` mints a human-approved **write lease** so non-interactive writes
  (from a script, CI job, or agent) are bounded, time-boxed, and audited instead
  of unrestricted. Non-interactive writes (`--yes` or machine output) now require
  an active lease and otherwise fail closed with an actionable message; interactive
  writes you confirm yourself are unchanged. `zot grant status` and
  `zot grant revoke` inspect and end the lease, and every allowed or refused write
  is recorded to the lease's audit log. `zot grant` must run in an interactive
  terminal (a human approves Zotero's authorize modal), so automation cannot mint
  its own lease. See [the design doc](docs/design/write-authority.md).
- `zot annotation list ATTACHMENT_KEY` lists every direct annotation child in
  document order with compact privacy-preserving metadata; `--raw` retains the
  complete paginated Zotero envelopes.
- `zot attachment show KEY` reports stable attachment metadata without reading
  or resolving attachment files; JSON/JSONL use the additive `attachment` DTO
  kind, while `--raw` preserves the complete Zotero item envelope after key and
  item-type validation.
- `zot note show KEY` returns one note's metadata and exact rich-text HTML;
  `--raw` preserves the complete Zotero item envelope.
- `zot relation list KEY` reports one item's outgoing relations with stable
  predicate and target records; `--raw` preserves the complete parent envelope.
- `zot collection path KEY...` resolves complete root-to-leaf collection
  ancestry while preserving requested key order and duplicates.
- `zot attachment import --parent KEY --file PATH` stages and verifies a local
  file, creates a managed child attachment, uploads it through Zotero's Local
  API, and reports duplicate, imported, or partial outcomes without automatic
  rollback. Like other writes, a non-interactive import needs a write lease that
  permits the `attachment.import` operation.

### Changed

- Generic item updates now protect stored and embedded attachments from unsafe
  storage metadata changes: `patch` rejects `filename`, `path`, and `linkMode`,
  updates cannot transition attachment storage modes or convert items across the
  attachment boundary, and `replace` is unavailable when the current or
  resulting attachment is managed.

### Fixed

- `zot tag add` / `tag remove` now fail closed if the item's existing tags
  cannot be decoded, instead of silently overwriting the item with only the
  spliced tags — a tag write is a full-array replace, so the old behavior could
  wipe every existing tag on a decode error.
- Write, transport, and rate-limit failures now carry actionable messages: an
  unreadable-but-accepted write ("may have succeeded — verify before retrying"),
  a connection lost mid-request, and Web API `429`/`503` throttling no longer
  surface as bare sentinels or raw HTTP status lines.
- `go install …@vX.Y.Z` builds now report the module version for
  `zot --version` instead of `dev`; release archives already stamped it via
  ldflags, but `go install` does not.
- Write commands now fail fast on a Zotero build without the local write API,
  with the same actionable explanation `doctor` gives, instead of printing an
  untrue "approve the prompt in the app…" line followed by a bewildering
  `HTTP 404: No endpoint found`. `--dry-run` still works on such a build, so
  payloads remain checkable against a read-only Zotero.
- `zot item create` with no `--file` and no piped input no longer blocks
  silently waiting on the terminal; it explains that it needs `--file` or JSON
  on stdin.
- `zot show KEY` now follows every child page. Its raw mode preserves each
  complete item envelope inside the documented `{item, children}` composition
  instead of re-encoding modeled fields.

## [0.8.0] - 2026-08-13

A symmetric machine-readable contract across every write, streaming reads for
large libraries, two more local write operations, and a hosted documentation
site.

### Added

- `zot item replace KEY` — overwrite an item with a complete JSON object (PUT).
  Fields you omit are reset to their defaults (except `tags`, which Zotero
  preserves unless you send `"tags": []`), so it complements `patch`. Same safety
  rails and machine output as the other writes (`replaced` status).
- `zot collection move KEY --to PARENT` (or `--to-top`) — reparent a collection,
  with machine output (`moved` status).
- Machine-readable output for collection and tag writes: `collection create`,
  `rename`, `delete` emit `collection-mutations`, and `tag add`, `remove`,
  `delete` emit `tag-mutations`, matching the item write contract (stable
  `--json`/`--jsonl` records, dry-run `planned` outcomes, `--yes` required for
  non-dry-run machine writes, and `--raw` refused). Completes the machine-output
  parity started in #30.
- Hosted documentation site at <https://cameronbrooks11.github.io/zotgo/>, built
  from `docs/` with mdBook and deployed to GitHub Pages on every push to `main`.

### Changed

- `list` and `search` with `--limit 0 --jsonl` now stream results page by page
  instead of buffering the whole library before writing, so a very large library
  is no longer held in memory all at once. Successful output is unchanged; an
  error partway through now leaves the already-streamed lines on stdout (with a
  non-zero exit) rather than nothing.

## [0.7.0] - 2026-08-12

Machine-readable item writes plus two local-write correctness fixes — the
project's first external contributions
([@schmidma](https://github.com/schmidma)).

### Added

- Stable JSON/JSONL mutation records for item create, patch, and delete,
  including dry runs and ordered partial outcomes.

### Fixed

- Accept the empty version some Zotero 10 beta builds return for untouched
  migrated objects, instead of rejecting the entire response
  ([zotero/zotero#6016](https://github.com/zotero/zotero/issues/6016)).
- Single-object patches (item, tag, collection) now guard on the object's own
  version, so an unrelated library change no longer rejects a valid edit with a
  version conflict.

## [0.6.0] - 2026-07-29

Local writes, against Zotero's official local write API
([zotero/zotero#5015](https://github.com/zotero/zotero/pull/5015)). Requires a
Zotero build that has that API; builds without it remain read-only.

### Added

- Item writes: `zot item create`, `patch`, `delete`, and `template` (a blank
  skeleton built from the local field endpoints).
- Collection writes: `zot collection create`, `rename`, `delete`.
- Tag writes: `zot tag add` / `remove` on an item, and `zot tag delete` to remove
  a tag from every item in the library.
- `doctor` derives the `write` capability from the `Zotero-Server-ID` header.
- Local write authorization via `/api/local/authorize`; an approved key persists
  to `~/.config/zotgo/` (override with `ZOTGO_CONFIG_DIR`).

Every write surfaces its target, previews with `--dry-run`, and confirms before
writing (`--yes` to skip). Writes carry the required `Zotero-Server-ID` and
`If-Unmodified-Since-Version` preconditions, so a concurrent edit is reported
rather than silently lost.

## [0.5.0] - 2026-07-28

The hosted Web API as an explicit, opt-in read profile.

### Added

- `--web` runs the read commands and `export` against `api.zotero.org`, with an
  API key in `ZOTGO_API_KEY`.
- Endpoint-aware `doctor` with probe-derived capabilities (from the key's own
  grants) and a `web`-shaped health report.
- Web API rate-limit handling: `Retry-After` retries on 429/503, and `Backoff`
  between paginated pages.

### Fixed

- `export csljson` over the Web API, which wraps each page as `{"items":[…]}`
  rather than the Local API's bare array; both now merge to one bare array.

## [0.3.0] - 2026-07-10

Hardened the read and transport foundation, and fixed the machine-output
contract before scripts could depend on it.

### Added

- Versioned machine-output contract: `--json`, `--jsonl`, and `--raw`, a stable
  `Document` envelope, and integer schema versioning.
- Capability-oriented `doctor` and an endpoint-profile skeleton.
- Generic Zotero-native exports over a format registry; hardened pagination and
  error handling; atomic file output; race, `govulncheck`, and `staticcheck` CI.

### Fixed

- `export csv` failing on Zotero's BOM-prefixed native CSV.

### Changed

- **Breaking:** `csv` now means Zotero's own translator; zotgo's shaped outputs
  became `summary-csv` and `summary-md`.

### Removed

- **Breaking:** the endpoint-scoped `version` field from the machine-output DTOs
  (schema 2) — an object version is meaningful only within its issuing endpoint.

## [0.2.0] - 2026-07-07

### Added

- `export` via Zotero's translators (bibtex, biblatex, csljson, ris, csv, mods,
  tei, rdf_\*) plus zotgo's own summary shapes.

## [0.1.0] - 2026-07-07

### Added

- Read commands over the Local API: `doctor`, `list`, `show`, `search`,
  `collections`, `stats`. Zero-dependency static binary and a goreleaser release
  pipeline.

[Unreleased]: https://github.com/heibench/zotgo/compare/v1.0.0-rc.2...HEAD
[1.0.0-rc.2]: https://github.com/heibench/zotgo/compare/v1.0.0-rc.1...v1.0.0-rc.2
[1.0.0-rc.1]: https://github.com/heibench/zotgo/compare/v0.12.0...v1.0.0-rc.1
[0.12.0]: https://github.com/heibench/zotgo/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/heibench/zotgo/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/heibench/zotgo/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/heibench/zotgo/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/heibench/zotgo/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/heibench/zotgo/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/heibench/zotgo/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/heibench/zotgo/compare/v0.3.0...v0.5.0
[0.3.0]: https://github.com/heibench/zotgo/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/heibench/zotgo/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/heibench/zotgo/releases/tag/v0.1.0
