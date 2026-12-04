# Changelog

All notable changes to this project will be documented in this file.

## [Unreleased]

## [4.8.0] - 2026-12-04

Full Caido 0.60.0 native integration: Out-of-Band (OOB) callback sessions with correlated canary tags, real-time GraphQL WebSocket subscriptions (`graphql-transport-ws`), unified batch traffic highlighting, environment-variable Match & Replace replacers, project compression, read-only mTLS client certificate visibility, and IPv6 scope matching parity. Works with Caido 0.57+; OOB, WebSocket message/stream highlighting, env-var tamper replacers, project compression, and client certificates target Caido 0.60+. 86 default MCP tools (2 in `--code-mode`), 6 resources.

### Added
- **Native Caido 0.60.0 Out-of-Band (`oob`) toolset (#96).** Four typed tools bring native blind vulnerability confirmation (SSRF, XXE, blind command injection, DNS/HTTP/HTTPS/SMTP/LDAP/SMB/FTP/RESPONDER callbacks) directly to the agent without external plugins or polling loops:
  - `caido_oob_session`: gets or creates the active Caido OOB callback domain, optionally mints up to 20 correlated DNS-safe canary endpoints (`<tag>-<4hex>.<hostname>` with `dns`, `http`, `https` forms), and returns a `since` Unix-ms timestamp for race-free waiting.
  - `caido_oob_list`: paginated interaction listing with `protocol` and case-insensitive `tag` filters, automatic `matchedTag`/`dnsQueryType`/`smtpFrom` extraction, and `httputil.RedactRawHeaders` + rune-safe truncation on HTTP/HTTPS payloads (`CAIDO_ALLOW_SENSITIVE_HEADERS` honored).
  - `caido_oob_wait`: race-free real-time callback waiting - subscribes to `createdOOBInteraction` over WebSocket first, runs a catch-up query when `since` is supplied, deduplicates by ID, and redacts HTTP/HTTPS headers.
  - `caido_oob_clear`: clears recorded OOB interactions in the active session.
  - All `oob` tools work under `--enforce-scope` (no outbound requests sent to target hosts); write tools (`caido_oob_session`, `caido_oob_clear`) are withheld under `--read-only`.
- **Authenticated `graphql-transport-ws` subscription client (`internal/gqlsub`) and `caido_wait_for_request` (#96).** Shared subscription client supporting `Origin`, HTTP `Authorization: Bearer`, `connection_init.payload.Authorization`, `ping`/`pong`, and prompt connection teardown on context cancellation, authenticating through the server's `TokenProvider` (serialized OAuth refresher or static token). New read-only `caido_wait_for_request` tool in `history` subscribes to `createdRequest(filter, scopeId)` to wait in real time for matching browser/proxy traffic without polling loops, redacting sensitive headers by default.
- **Unified batch traffic highlighting (`caido_highlight`) in `history` (#97).** Set or clear color highlights on up to 50 HTTP requests (`updateRequestMetadata`), WebSocket streams (`updateStream`), or WebSocket messages (`updateStreamWsMessage`) with bounded concurrency (8), supporting 7 readable presets (`red`, `orange`, `yellow`, `green`, `blue`, `purple`, `gray`), `#RRGGBB` hex colors, or empty/omitted to clear.
- **Environment variable replacers in Match & Replace (`operation.env_var`) (#97).** `caido_create_tamper_rule`, `caido_update_tamper_rule`, and `caido_test_tamper_rule` now accept `operation.env_var` (`TamperReplacerInput.environment`), mutually exclusive with `value` and `workflow_id`, enabling zero-secret token injection from Caido `SECRET` environment variables without exposing credentials in model context.
- **Project compression support (#97).** `caido_create_project` accepts optional `compressed: true` (keeping the pre-0.60 mutation when false), `caido_list_projects` reports `compressionState` (`NOT_COMPRESSED`, `TRAINING`, `APPLYING`, `COMPRESSED`, with automatic fallback on pre-0.60 servers), and new `caido_compress_project` in `admin` triggers background compression (`startProjectCompressTask`) and returns task progress.
- **Read-only mTLS client certificate listing (`caido_list_client_certificates`) in `admin` (#97).** Reports configured client certificates (`id`, `enabled`, `rank`, `allowlist`, `denylist`, subject, issuer, validity, fingerprint) - strictly read-only metadata, never private keys or passwords.

### Changed
- **Vendored Caido schema upgraded from `0.59.0` to `0.60.0` (#96).** All SDK operations, hand-written queries/mutations, and both new GraphQL subscription documents validate against the published Caido `0.60.0` schema in tests.
- **Advertised tool list size updated for 86 default tools (#96, #97).** Measured JSON sizes: `111.6 KB` default (86 tools), `72.2 KB` `--compact`, `48.9 KB` `--toolsets core` (33 tools), `27.8 KB` `--toolsets core --compact`. Opt-in `--code-mode` remains 2 tools (`3.4 KB` tool list + `5.1 KB` instructions, -92% vs default).

### Fixed
- **IPv6 scope matching parity (`internal/scope`) (#97).** `MatchGlob` now strips outer `[...]` brackets on both host and glob and compares non-wildcard IP addresses in canonical `net/netip.Addr` form (so `2001:0db8::1` matches `[2001:db8::1]`), with canonical fallback for IPv6 wildcard globs - matching Caido 0.60.0's IPv6 scope support.

## [4.7.0] - 2026-11-28

Sandboxed JavaScript Code Mode (`--code-mode` + `caido-cli exec`), WebSocket replay entry reads and draft staging (building on @DavidCarliez's #86), opt-in allowlisted plugin backend calls (`--plugins`, building on @DavidCarliez's #80), and a full security and reliability hardening sweep across auth refresh, credential redaction, replay pipelines, CLI, and the installer. Works with Caido 0.57+; WebSocket replay and plugin backend features target Caido 0.59+. 78 default MCP tools (2 in `--code-mode`), 6 resources.

### Added
- **Sandboxed Code Mode (`--code-mode` / `CAIDO_MCP_CODE_MODE=1`) and `caido-cli exec` (#90).** Opt-in JavaScript execution layer powered by QuickJS-NG on Wazero (`github.com/fastschema/qjs` v0.0.6 MIT, which embeds a prebuilt ~1 MB QuickJS-NG WebAssembly binary, plus `github.com/tetratelabs/wazero` Apache-2.0; zero CGO; server binary grows by ~4.9 MB) inside an isolated read-only WASI sandbox. `--code-mode` advertises 2 MCP tools (`caido_search` + `caido_execute`, 3.4 KB tool list + 5.1 KB instructions with Top-9 TypeScript signatures = 8.4 KB total vs 108.9 KB default) wrapping the inner server registered with the exact same operator options (`--enforce-scope`, `--read-only`, `--toolsets`, `--plugins`), plus pure-Go `util.*` (base64, url, hex, sha256, jwtDecode) and bounded 2 MiB `store.*` scratchpad (auto-cleared on `selectProject`). All guardrails are operator-only (`--exec-max-calls`, weighted `--exec-max-requests`, `--exec-timeout`, `--exec-max-memory-mb`, `--exec-max-output-bytes`, optional `--exec-audit-log`). Because one MCP approval covers a whole script, pair `--code-mode` with `--enforce-scope`. `caido-cli exec` runs the same sandboxed scripts from `-c`, a file, or `-` stdin, and supports offline `--search`.
- **Opt-in plugin backend calls (`--plugins` / `CAIDO_MCP_PLUGINS`) and richer `caido_list_plugins` (#89, building on #80 by @DavidCarliez).** `caido_list_plugins` now reports each package's `manifestId` and backend state (`id`, `enabled`, `running`, `error`). A new `caido_call_plugin` tool calls registered plugin backend functions (`POST /plugin/backend/{id}/function`), strictly **off by default** unless the operator explicitly opts in with `--plugins` / `CAIDO_MCP_PLUGINS` (e.g. `quickssrf` or function-scoped `quickssrf:createSession,quickssrf:getInteractions`). Always withheld under `--read-only` and `--enforce-scope`, reuses the server's serialized token refresher, blocks HTTP redirects, checks `backend.enabled`, and caps output at 1 MiB (default 20 KB).
- **WebSocket replay entries can be read and drafted (#88, building on #86 by @DavidCarliez).** `caido_get_replay_entry` now reads WebSocket replay entries (`sessionKind`: `auto`/`HTTP`/`WS`; auto tries HTTP and falls back to WS on not-found) and returns the kind, redacted handshake request/response, pending draft, recorded frames (`messageLimit`, default 20, max 100) and `streamId` for paging via `caido_list_ws_messages`. Binary frames return base64 and truncated UTF-8 text frames keep whole runes. Two new write tools in the `websocket` toolset - `caido_set_ws_message_draft` (fetches only `draft.editorState` and caps the echoed preview at 2000 bytes) and `caido_clear_ws_message_draft` - manage the staged draft.

### Fixed & Hardened (#87)
- **Auth & token storage:** mutex-serialized, cached `auth.NewTokenRefresher` using a bare client (fixes recursive refresh crash), atomic `os.CreateTemp` token writes, and OAuth WebSocket handshake cancellation + `connection_ack` check.
- **Credential redaction:** `caido_get_replay_entry` now redacts sensitive request headers (HTTP and WS handshakes), added 7 more sensitive header names (`X-Amz-Security-Token`, `X-Access-Token`, `X-Session-Token`, `Private-Token`, `Api-Key`, `X-Secret-Key`, `X-Functions-Key`), and unified `SplitHeadersBody` across `\r\n\r\n` and `\n\n`.
- **Replay, diff, and nil-safety:** nil-pointer guards in `caido_automate_task_control` and `caido_create_finding`, single-decode full-body `marker`/`HashBody`/`SetCookies` pipeline, `bodyLimit <= 0` / `bodyOffset < 0` clamps across all read/send tools, `PollForEntry` early short-circuit on `entry.Error`, project/session state cleanup on `select_project`/`delete_replay_sessions`, `export_findings` write annotation + mutual-exclusion guard, and `caido-cli` shared auth/body/query fixes.
- **Installer & CI:** `install.sh` now verifies SHA-256 checksums against `sha256sums.txt` and installs atomically; GitHub Actions in `release.yml` SHA-pinned.

### Security
- **The v4.7.0 binaries were rebuilt with a patched Go toolchain.** The release job built with the `go.mod` minimum (Go 1.25.0) while the CI vulnerability check ran on stable Go, so the check did not cover the standard library that shipped; Go 1.25.0 is inside the affected range of GO-2026-6859. The release job now sets up stable Go with `check-latest` and runs `govulncheck` on that toolchain before it builds (#91). The v4.7.0 assets were rebuilt from the same tag with Go 1.27.4 on 2026-11-28 at 19:45 UTC, and `sha256sums.txt` was replaced with them. If you downloaded a binary before then, download it again. Installing with `go install` was not affected: it builds with your own toolchain.

## [4.6.0] - 2026-11-24

Four contributions from David Carliez that make captured traffic easier for an agent to read: binary bodies that survive the round trip, regex snippets that find a value without loading the body, a sitemap that can be walked in one call, and WebSocket listings that fill the page. Plus a dependency fix for a WebSocket advisory. Works with Caido 0.57+. Checked against a live Caido 0.59.0 server. 76 MCP tools, 6 resources.

### Added
- **Binary bodies survive `caido_get_request` and `caido_get_replay_entry`.** Bodies that are not valid UTF-8 came back as a string where every invalid sequence had been replaced with U+FFFD, so an 8,008-byte PNG was unusable. They now return base64 in `bodyBase64` with `bodyEncoding: "base64"`, the full byte `bodySize` and the slice's `bodyOffset`. A new `bodyEncoding` parameter (`auto` default, `text`, `base64`) forces the representation; `text` output is identical to previous releases for UTF-8 bodies. `bodyOffset`/`bodyLimit` count bytes, and text slices keep whole characters: one cut by `bodyLimit` is returned complete with the page it starts in (up to three bytes over the limit), so paging by `bodyOffset += bodyLimit` returns every character exactly once.
- **`caido_list_requests` can show a regex hit without returning the body.** The new `snippet` option (`{regex, context, maxPerRequest, parts}`) reads the raw message of each returned row and reports up to 3 matches per row by default, each with the part, the match's byte offset and a context excerpt (40 bytes each side by default). Searching `responseBody` for `AKIA[0-9A-Z]{16}` finds a key inside a 150 KB script without paging bodies through the model. `httpql` still selects the rows; the scan only annotates them, one request per row with 8 fetches in flight, 1 MiB searched per part (flagged as `scanTruncated`). Header parts are searched after credential redaction, so a snippet cannot return an `Authorization`, `Cookie` or `Set-Cookie` value that `caido_get_request` withholds. A new `fields` option adds `createdAt`, `host`, `path`, `query`, `source`, `responseLength` and `roundtripTime` to each row, and rows that did not come from the proxy carry their `source` (`REPLAY`, `AUTOMATE`, `WORKFLOW`, `PLUGIN`, `IMPORT`) without asking.
- **`caido_get_sitemap` gains depth, a limit and request counts.** `depth` adds `all` for the whole subtree, and `limit` truncates locally with `totalEntries`/`truncated` because Caido accepts no cursor on these connections. Root domains now carry `port` and `isTls`: a root entry is one host on one port and scheme, so the same label can appear many times. `includeRequestCounts` adds each entry's own `requestCount` and, on root domains, `capturedRequests`: the number of captured requests for that host, port and scheme from the request history. The tree cannot supply that number, because one request appears under its directory, its path and its query. Counts are off by default and run after `limit`, 8 at a time: they cost one count per entry.

### Changed
- **The advertised tool list is larger.** The new parameters put it at 96.4 KB by default (92.0 KB in 4.5.0), 64.9 KB with `--compact` (62.0), 43.8 KB with `--toolsets core` (39.4) and 26.1 KB with both (23.3).

### Fixed
- **`caido_list_ws_streams` returned short pages on projects that mix WebSocket and SSE streams.** Caido 0.57 removed the `protocol` query argument, so the tool filtered a single upstream page client-side: a page of 20 streams holding one WebSocket returned one row with `hasMore:true`, and an agent had to page many times to collect a screenful. It now reads upstream pages of 100 until the requested count is met (at most 20 pages per call), keeps `nextCursor` on the last consumed edge so a truncated page resumes exactly there, and returns as soon as the response is full.

### Security
- **`gorilla/websocket` bumped past GO-2026-6278.** v1.5.3 generated WebSocket mask keys with a weak random source; the login flow dials Caido over a WebSocket through this library. Pinned to the upstream commit that carries the fix (`v1.5.4-0.20240701034025-d67f41855da4`), since no tagged release includes it yet.

## [4.5.0] - 2026-11-16

Safety modes for handing the server to an agent, WebSocket replay, and a tool list that can shrink to a quarter of its size. Scope enforcement, read-only mode and secret redaction decide what an agent is able to do instead of trusting it to behave. Works with Caido 0.57+; the WebSocket replay tools need 0.59. Verified against a live Caido 0.59.1 server. 76 MCP tools, 6 resources.

### Added
- **Scope enforcement.** `serve --enforce-scope` (or `CAIDO_MCP_ENFORCE_SCOPE=1`) refuses any target host outside the project scope for `caido_send_request`, `caido_edit_request`, `caido_batch_send`, `caido_race_pipeline`, `caido_race_window_send` and `caido_ws_connect`, before any Replay session is created. The tools that create, change or delete scopes or switch projects are withheld, so an agent cannot widen its own boundary. It fails closed when scopes cannot be read or no scope has an allowlist. Not covered: forwarding intercepted requests, starting Automate sessions and running workflows.
- **Read-only mode.** `serve --read-only` (or `CAIDO_MCP_READ_ONLY=1`) registers only the tools annotated read-only. Tools that send traffic or change the Caido project are removed from the server, not just hidden, and the server instructions switch to a read-only version that names no withheld tool. A `CAIDO_MCP_READ_ONLY` value that is not a boolean stops the server rather than starting it with every tool.
- **Toolsets and compact mode.** `serve --toolsets` (or `CAIDO_MCP_TOOLSETS`) registers only the named toolsets: `history`, `replay`, `websocket`, `race`, `scopes`, `findings`, `automate`, `intercept`, `tamper`, `workflows`, `environments`, `admin`, or the shorthand `core`. `serve --compact` (or `CAIDO_MCP_COMPACT=1`) leaves output schemas out of the advertised tool list. Together `--toolsets core --compact` takes the list from 92.0 KB (76 tools) to 23.3 KB (31 tools). A test holds each configuration to a byte budget. Both combine with read-only mode and scope enforcement.
- **WebSocket replay: `caido_ws_connect`, `caido_ws_send`, `caido_ws_read`, `caido_ws_close`** (Caido 0.59+). Open a socket through a WS Replay session from a URL (with headers and sub-protocols), a raw upgrade request, or a captured history request; send frames; long-poll pushed frames with `untilContains` / `untilCount`, keep-alive skipping and a resume cursor; close. Traffic lands in WS history and the named replay tab. `sessionId` reuses a session with a new handshake, for plans that allow a single WS session. Verified against a live 0.59.1 server with a graphql-ws style endpoint.
- **`caido_list_requests` can sort, and reports the total.** New `orderBy` (`id`, `createdAt`, `host`, `method`, `path`, `query`, `fileExtension`, `source`, `statusCode`, `roundtripTime`, `responseLength`) and `order` (`asc`/`desc`) parameters map onto Caido's `requests(order:)`, so the newest N is one call (`{"limit": 5, "order": "desc"}`) instead of paging from the oldest row. The response gains `totalCount`, the number of requests matching `httpql`, taken from the `count` the query already returned and the tool was discarding; `{"limit": 1}` plus `totalCount` counts matches without paging. Cursors keep the requested order, so `after` continues where `nextCursor` left off. Calls that pass neither parameter send the same query as before.
- **Server instructions.** The server now sends MCP `instructions` in the initialize result: how the tools chain (find, send, record), and the credential contract that spans them (`[REDACTED]` header values are present, not missing, and must never be sent back literally; `caido_edit_request` and the per-session cookie jar are how an agent acts as a captured user). A test checks every tool they name against the registered set and caps their size.
- **`caido_update_scope`** - change an existing scope's name, allowlist or denylist. `addAllow` / `addDeny` append host patterns without restating the lists; omitted fields keep their stored value. Until now a scope could be created, renamed and deleted but its lists could not be changed.
- **`caido_update_environment`** - set, overwrite or delete environment variables by name, or rename the environment. Variables not mentioned are kept with their stored value and kind, and the write carries the version that was read, so a concurrent change is reported instead of overwritten. The output lists variable names and kinds, not values. Until now an environment could be created but never given a variable.
- **`caido_list_requests` accepts `scopeId`** to list and count only the requests inside one scope.

### Changed
- **`caido_list_environments` redacts `SECRET` variable values** as `[REDACTED]` by default; `PLAIN` values are still shown. Set `CAIDO_ALLOW_SENSITIVE_HEADERS` to reveal them, the same opt-out as for sensitive headers. An agent that needs a secret in a request should reference the variable from a Replay placeholder instead of copying its value.
- `caido_batch_send`: the request cap and the concurrency default and cap are named constants with one owner each; behaviour is unchanged.

### Fixed
- **`caido_create_replay_session kind=WS` failed with "create replay session returned no session".** sdk-go dropped the error union; the real cause was the Caido plan's cap on WS sessions (`PermissionDeniedUserError (ENTITLEMENT)`). The tool now reports it, with how to reuse a session.
- **`caido_race_pipeline` start refusals named no reason.** Starting a pipeline run now reports the permission or cloud reason Caido gives, as creating one already did.
- **An unknown scope ID is refused instead of silently ignored.** Caido answers a listing filtered by a scope that does not exist with the unscoped listing (seen live on 0.59.1), so a stale ID made out-of-scope traffic look in scope. `caido_list_requests` (`scopeId`) and `caido_list_ws_streams` (`scope_id`) now check the scope exists first.

## [4.4.0] - 2026-10-29

Caido 0.58/0.59 support: native race testing through Replay Pipelines, TLS pass-through control, cURL input, and fixes found by testing against a live 0.59.0 server. Works with Caido 0.57+; `caido_race_pipeline` and `caido_passthrough_options` need 0.59.

### Added
- **Match & Replace: all four operation modes** on `caido_create_tamper_rule` / `caido_update_tamper_rule` via `operation.kind`: `updateRaw`, `updateValue`, `add`, `remove` (headers and query params by `name`). `updateRaw` gains `match_kind` (`regex`, `value` literal, `full` section) and a `workflow_id` replacer; `caido_list_tamper_rules` now reports each rule's `section`. Omitting `operation` keeps the old match/replace behaviour (#53).
- **`caido_test_tamper_rule`** - dry-run a Match & Replace rule against a raw request and get the transformed request plus a `changed` flag. Persists nothing and sends no traffic (#53).
- **`caido_race_pipeline`** - race-condition testing through Caido Replay Pipelines (Caido 0.59+): last-byte synchronization (default), single-packet attack (needs Caido's v2 network stack) or sequential, with the run filed as a Replay session and every request in history. Returns a status-code tally (`statusCounts`) and per-request results. `caido_race_window_send` stays for older Caido and raw-socket control.
- **`caido_passthrough_options`** - read or update Caido 0.59 TLS pass-through: hosts on `passthroughList` are tunneled without interception or recording, and `outOfScope: true` does the same for everything outside the current scope. Omitted fields are left unchanged.
- **`caido_send_request` accepts `curl`** - paste a cURL command (bash form, as from a browser's "Copy as cURL") instead of `raw`; host, port and TLS come from its URL. Unsupported options (multipart `-F`, `@file` bodies, unknown flags) are rejected instead of silently dropped.
- **HTTPQL `header`/`body` fields** documented in `caido_list_requests` (Caido 0.58+), so agents match headers and bodies directly instead of scanning `raw`.
- **`caido_send_request` can file a request as a titled session in a collection.** New `collectionId` and `name` params create a fresh replay session seeded with the request, place it in the collection, title it, and send it in one call. Cannot be combined with `sessionId`.
- **`caido_rename_replay_session`** - retitle a replay session, e.g. one already filed under its numeric ID.

### Changed
- **Credentials are stored per Caido instance** (`~/.caido-mcp/tokens/<host>_<port>-<hash>.json`) instead of one global `token.json`, so switching between instances no longer forces a fresh login. Equivalent URL spellings map to the same file, and an existing `token.json` is migrated to the first instance used (#60, closes #57).
- **Test mocks validate against the Caido 0.59.0 server schema** instead of the older copy bundled with sdk-go, and `TestSDKOperationsMatchSchema` fails if a Caido release breaks an sdk-go operation. The schema is introspected from a live 0.59.0 server by `scripts/caido-schema-sdl.py`: the file `caido/schemas` publishes for 0.59.0 does not match the released server (`HttpOnePipeline` vs `HttpPipeline`, `allowlist`/`denylist` vs `captureList`/`passthroughList`).

### Fixed
- **Tamper rules on `requestMethod`, `responseStatusCode` and `requestSNI` always failed.** The tools sent a `matcher` field those inputs do not declare, so Caido rejected every call; `remove` now rejects a replacement value locally with a clear message (#53).
- **`caido_rename_replay_session` and `caido_move_replay_session` failed on Pipeline sessions.** Same sdk-go decoder limit as the list tools; both now use tolerant mutations. Found on a live 0.59.0 server, where renaming a new pipeline session failed even though Caido had applied it.
- **`caido_create_project` reported `create project returned nil` when Caido refused.** It now says why, e.g. `PermissionDeniedUserError (ENTITLEMENT): the Caido plan's project limit is reached`.
- **`caido_create_replay_session` left an unnamed session behind when the rename failed.** It is now deleted before the error is returned.
- **Request bodies were altered before sending.** `NormalizeCRLF` rewrote the whole message: it appended `\r\n\r\n` after any body that did not already end that way (so `qty=2` went out as `qty=2\r\n\r\n`, 4 bytes past `Content-Length`) and turned every bare LF inside the body into CRLF (JSON, multipart, binary). Only the request line and headers are normalized now; the body is sent byte for byte. Affects `caido_send_request`, `caido_edit_request`, `caido_batch_send`, `caido_race_window_send` and the CLI.
- **`caido_list_replay_sessions` and `caido_list_replay_collections` failed outright once a project held a Caido Pipeline session (0.58+).** The sdk-go decoders reject session kinds they were not generated for. Both tools now use tolerant queries that page through every result, and sessions report a `kind` (`http`, `ws`, `pipeline`) plus their collection. Reading a pipeline session or entry through the other tools now says what it is instead of surfacing the raw decoder error.
- **Requests sent to a session from `caido_create_replay_session` ended up in an unnamed session in the default collection.** Caido 0.57 creates such sessions with no entry, so the send fell back to a brand-new session that dropped the name and collection and left the named session empty. The replacement session now inherits the original's collection and name, and the empty original is deleted. The same applies to `caido_edit_request`.
- **Sending to a missing session silently created an unnamed session in the default collection.** A stale `sessionId` (deleted, or replaced by an earlier send to an empty session) now returns an error instead. The cached default session still falls back as before.
- **A failed rename left a stray replay session.** When the replacement session was created but could not be renamed, it was never deleted. It is now removed before the error is returned.
- **A failed task start on the fallback session deleted the original first.** The task now starts on the replacement before the original is deleted, and the error names the replacement session ID.
- **A busy default replay session was deleted on fallback, breaking concurrent calls.** Only an empty default is deleted now, and the cached default is replaced with a compare-and-swap so a concurrent call that already replaced it is not overwritten.
- **Cookie jar and response diff were lost when a request moved to a replacement session.** `caido_send_request` and `caido_edit_request` now carry the session's cookie jar and diff baseline to the new session, and drop the old ones only when the old session was deleted.
- **`caido_send_request` with `collectionId`/`name` gave no reason for injecting no cookies.** `cookieJar.skipped` now reads `new session (empty jar)` (an explicit `Cookie` header still takes precedence).
- **`caido_edit_request` hid response headers on a body-identical response.** Headers are kept, as in `caido_send_request`; only the repeated body is cleared.
- **`caido_race_window_send` ignored cancellation and dialed serially.** The TLS dial now honours the context, connections dial in parallel, and cancelling the context closes live connections so reads return promptly.
- **Manually dispatched Release built the branch head, not the requested tag.** The `workflow_dispatch` run now checks out the `tag` input, so assets match the tag they are published under.

## [4.3.0] - 2026-07-31

### Added
- **MCP 2026-07-28 protocol conformance test.** `TestProtocolVersionNegotiation` asserts the server negotiates protocol version `2026-07-28` (the go-sdk v1.7.0 default; the server pins no version), guarding against a future SDK downgrade or an accidental version pin. No behavior change.
- **Human-friendly `title` on all 66 MCP tools.** The `2026-07-28` spec first-classes a display `title` distinct from the machine `name`; clients that render titles now show readable labels (e.g. `Send HTTP Request`, `List WebSocket Streams`). A `schema_test` guard enforces a non-empty title on every tool. Additive, no behavior change.

### Changed
- **Static-token env var renamed to `CAIDO_ACCESS_TOKEN`.** This variable holds the local Caido app's GraphQL **access token** (from your login session), not a Caido Cloud Personal Access Token - the old `CAIDO_PAT` name was misleading. README now documents how to grab the access token from the Caido GUI.
- **Trimmed `caido_send_request` / `caido_batch_send` tool descriptions** (~375 chars/call off every API call). The verbose response-fingerprint field reference now lives in the README "Response fingerprinting" section, pointed to from both descriptions. No behavior change.
- **Declared input size/count limits in tool JSON Schemas** for 11 tools that already enforced them in handler code (e.g. `create_finding` title ≤500, `create_scope` allowlist ≤100, `batch_send`/`race_window_send` ≤50 requests, `send_request` raw ≤1MB). Clients now see the limit up front and oversized calls fail at the schema boundary with the same outcome as before - **no newly-rejected input** (bounds mirror the existing checks exactly; a new `schemaFor` helper sets them via explicit `InputSchema` since Go struct tags can't express constraints). Params that are clamped rather than rejected (e.g. `list_requests.limit`) and `edit_request` (no raw-size check) were intentionally left unconstrained.
- **Declared `enum` on closed-set parameters** whose handlers already reject unknown values case-sensitively: `automate_task_control.action`, `intercept_control.action`, `run_workflow.type`, and `create_tamper_rule`/`update_tamper_rule.section`. Clients get the valid values up front and typo'd values fail at the schema boundary with the same outcome as before - **no newly-rejected input**. Params handled case-insensitively (`create_replay_session.kind`), passed through unvalidated to the backend (tamper `sources`), or accepted verbatim (`edit_request.method`) were intentionally left unconstrained.

### Deprecated
- **`CAIDO_PAT` is deprecated** in favor of `CAIDO_ACCESS_TOKEN`. It still works as a fallback, but the MCP server now prints a deprecation warning to stderr when it is used. It will be removed in a future release. (Supersedes the `CAIDO_PAT` guidance in [1.4.0].)

## [4.2.1] - 2026-07-08

### Changed
- Bump `modelcontextprotocol/go-sdk` v1.4.1 -> v1.6.1. Tool and input-validation errors now surface as spec-compliant MCP `isError` results instead of transport (Go) errors; server-side required-field enforcement is unchanged (still validated against the tool's input schema). No API changes to this server's tools.

## [4.2.0] - 2026-07-08

### Security
- **Bumped `modelcontextprotocol/go-sdk` v1.2.0 -> v1.4.1**, fixing 4 govulncheck-reported advisories (GO-2026-5771, GO-2026-4773, GO-2026-4770, GO-2026-4569). Requires Go 1.25+.
- **Raw-HTTP credential redaction is now enforced everywhere output leaves the server.** The `caido://requests/{id}` resource and `caido_get_automate_session` previously emitted base64-decoded raw requests/responses (and fuzz templates) with `Authorization`, `Cookie`, and `Set-Cookie` in cleartext, bypassing the redaction that only lived inside `ParseRaw`. A new `httputil.RedactRawHeaders` choke-point redacts sensitive header values in any raw dump (still honoring the `CAIDO_ALLOW_SENSITIVE_HEADERS` opt-out).

### Fixed
- **Response diff no longer hides real changes.** Two responses that shared the first `bodyLimit` bytes but differed in total size were reported "identical to previous response" (the hash is computed over the truncated body); the diff now also compares full body size.
- **Replay `send_request` no longer orphans an empty session.** The first send of each process auto-created a default replay session that was replaced but never deleted; the fallback now best-effort deletes it (and pool cleanup logs, rather than discards, delete errors).
- **OAuth login is context-cancellable.** The WebSocket token read could hang past a cancelled/expired context; a watcher now closes the connection on cancellation.
- **`caido_race_window_send` no longer stalls on keep-alive targets.** The response read was `io.ReadFull` on a fixed buffer with a 10s deadline, blocking ~10s per request against keep-alive servers; it is now EOF/idle-aware.

### Added
- **MCP tool annotations** on all tools (`readOnlyHint` / `destructiveHint` / `idempotentHint` / `openWorldHint`), so clients can distinguish read-only, destructive, and external-network tools (roadmap Chunk 5).
- **`caido_is_in_scope`** - check whether a host/URL is in the project scope, returning the matching rule (roadmap Chunk 8).
- **`caido_diff_responses`** - structural diff (status/size/body) of two Caido-native request IDs (roadmap Chunk 4).
- **`caido://scopes`** and **`caido://project`** read-only resources (roadmap Chunks 8 and 3). Tool/resource totals: 64 -> 66 tools, 4 -> 6 resources.
- **Richer response fingerprint** - `send_request`/`batch_send` now surface status, title, redirect target, Set-Cookie names, and word count; `includeBody` (default true single / false batch) and a `marker` reflected-in-response check (roadmap Chunk 4).
- Opt out of sensitive-header redaction via the `CAIDO_ALLOW_SENSITIVE_HEADERS` env var (#29).

### Changed
- `caido_create_replay_session` exposes the required `kind` field (#28).
- Internal DRY refactors (shared `clampLimit`/`pageCursor`/`DefaultPort` helpers, one `maxRawRequestBytes` constant) and new test coverage for `edit_request`, the replay-session `kind` GraphQL contract, the CLI token/request builders, and the `auth` package.

## [4.1.0] - 2026-06-16

### Fixed
- **Caido 0.57.0 compatibility** - 0.57.0 reshaped the replay and filter GraphQL contracts, breaking `caido_send_request`, `caido_edit_request`, batch send, and `caido_create_filter`. Adapted to the new API:
  - **Replay is now a draft-then-start flow.** `startReplayTask` dropped its `input` arg. Sending updates the active entry's draft on an existing session, or seeds a fresh session via `requestSource.raw` and then starts the task. A 0.57 session created with no request source has no entry, so an empty cached session transparently falls back to a seeded one.
  - **`ReplaySession` / `ReplayEntry` are now GraphQL interfaces** (HTTP/WS variants). The SDK unwraps them into stable domain structs, so tool/resource code reads plain fields.
  - **`@oneOf` inputs are strictly enforced** ("exactly one field"). This also broke `caido_create_filter` since `QueryInput` is `@oneOf`; fixed via hand-written `MarshalJSON` on the `@oneOf` inputs in sdk-go.
  - `streams` swapped its `protocol` arg for a StreamQL `filter`, so `caido_list_ws_streams` now filters to WS client-side.

### Changed (SDK alignment)
- Bumped `caido-community/sdk-go` to the 0.57-aware build (`f03a805`): regenerated against the 0.57 schema, replay SDK unwraps the interface types into stable domain structs, added the draft/start methods, and the `@oneOf` marshaling fix.

### Tests
- Test fixtures updated to the 0.57 interface shape (`__typename` on session/entry, seeded-create, update-draft). Added a live MCP-level send test (gated on `CAIDO_IT_URL`) verified end-to-end against a `caido/caido:0.57.0` instance.

## [4.0.0] - 2026-06-02

### Added
- **WebSocket history (read)** - exposes the WebSocket tab (the Go SDK did not wrap stream queries; see SDK alignment below):
  - `caido_list_ws_streams` - list WebSocket streams (connections), filterable by scope
  - `caido_list_ws_messages` - list frames of a stream with direction (CLIENT/SERVER), format (TEXT/BINARY), and decoded body (base64 `Blob` decoded, truncated to `body_limit`)
- **`caido_convert_body`** - convert a request body between JSON, form-urlencoded, XML, and multipart/form-data. Pure stdlib; flat objects are lossless, nested JSON uses bracket notation (`a[b]=c`).
- **`caido_race_window_send`** - fire multiple raw HTTP/1.1 requests with a synchronized last-byte send (single-packet / race-window style) for race-condition testing. Dials targets directly with raw sockets and parks all connections at a barrier before writing final bytes. NOTE: bypasses the Caido proxy, so these requests do not appear in Caido history.

### Changed
- Tool count 62 -> 64.

### CI
- **Release workflow** (`.github/workflows/release.yml`) - on a `v*` tag push, cross-compiles both binaries for 6 platforms via `scripts/build.sh`, generates `sha256sums.txt`, and publishes a GitHub Release with assets named to match `install.sh`.

### Tests
- Test coverage for the `internal/tools` package raised from ~23% to ~70%: new table-driven suites for Findings, Intercept, Workflows, Tamper, Projects/Scopes, Environments/Filters, Replay collections, Automate/Tasks, misc reads, and WebSocket tools. New `internal/httputil/bodyconvert` (92.9%) and `internal/raceattack` (88.0%) suites.

### Internal
- Documented the genqlient v0.8.1 oneof/omitempty limitation in `create_tamper_rule.go` as an upstream constraint (the `delete_findings`/`export_findings` tools use clean typed structs and need no workaround).

### Changed (SDK alignment)
- Added WebSocket/stream read queries to `caido-community/sdk-go` (new `StreamSDK`: `List`, `Get`, `ListWsMessages`) and bumped this server to that SDK build. `caido_list_ws_streams` and `caido_list_ws_messages` now use the typed SDK wrappers instead of hand-rolled raw GraphQL.

## [3.0.0] - 2026-05-21

### Added
- **`caido_edit_request` MCP tool** - modify an existing request (method, path, headers, body) while preserving all auth cookies and session state, then send it. The most-requested feature for AI-driven pentesting.
- **`caido_export_curl` MCP tool** - convert any request to a ready-to-use curl command for PoC reports.
- **Replay Collections** - full CRUD:
  - `caido_list_replay_collections` - list all collections
  - `caido_create_replay_collection` - create a named collection
  - `caido_rename_replay_collection` - rename a collection
  - `caido_delete_replay_collection` - delete a collection
- **`caido_delete_replay_sessions`** - bulk delete replay sessions by ID
- **`caido_move_replay_session`** - move a session between collections
- **Scope management** - full lifecycle:
  - `caido_rename_scope` - rename a scope
  - `caido_delete_scope` - delete a scope
- **Project management** - full CRUD:
  - `caido_create_project` - create a new project
  - `caido_rename_project` - rename a project
  - `caido_delete_project` - delete a project
- **Environment management**:
  - `caido_create_environment` - create a new environment
  - `caido_delete_environment` - delete an environment
- **Filter presets**:
  - `caido_create_filter` - save an HTTPQL query as a named preset
  - `caido_delete_filter` - delete a filter preset
- **Install script auto-version** - `install.sh` now auto-detects the latest release via GitHub API (fixes #19, #20)

### Changed
- Tool count: 42 -> 60 (18 new tools)
- Full CRUD coverage across all Caido resources (scopes, projects, environments, filters, replay collections)
- Every Caido SDK operation is now exposed as an MCP tool

## [2.0.0] - 2026-05-05

### Added
- **`caido_create_replay_session` MCP tool** - create named replay sessions with optional request seeding and collection assignment. Two-step flow: CreateSession then RenameSession.
- **MCP Resources** - expose Caido data as read-only resources for zero-tool-call context:
  - `caido://requests/{id}` - full request/response content
  - `caido://replay-sessions/{id}` - session details with entry list
  - `caido://sitemap` - root domains from sitemap
  - `caido://findings` - security finding summaries
- **Response fingerprinting** - responses include content kind (json/html/xml/text/binary) and content-type detection
- **Adaptive body limits** - auto-scale response body limits by content type (4KB JSON, 3KB HTML, 200B binary) when no explicit limit set
- **Response diff mode** - repeated identical responses in the same session return a compact diff summary instead of full body, saving agent tokens
- **`caido_list_hosted_files` MCP tool** - list hosted files for payload serving
- **`caido_list_tasks` MCP tool** - list running background tasks
- **`caido_cancel_task` MCP tool** - cancel a running task by ID
- **`caido_list_plugins` MCP tool** - list installed plugin packages
- **`caido_update_tamper_rule` MCP tool** - update an existing Match & Replace rule without deleting and recreating it
- **Windows binaries** - build pipeline now produces windows/amd64 and windows/arm64 .exe binaries
- **Test infrastructure** - 115 tests with race detection, mock GraphQL server, MCP in-memory transport testing, schema contract tests, GitHub Actions CI

### Changed
- Upgraded to sdk-go v0.5.0 (Caido 0.56 Query union types, HTTPQL/StreamQL split)
- Tool count: 37 -> 42 (5 new tools)
- Build targets: 8 -> 12 binaries (added Windows amd64/arm64)

## [1.5.0] - 2026-04-09

### Added
- **`caido_batch_send` MCP tool** - send multiple HTTP requests in parallel via session pool. Supports BAC token sweeps, parameter fuzzing, endpoint sweeps. Max 50 requests per batch, configurable concurrency (default 5, max 20). One tool call replaces N sequential `caido_send_request` calls.
- **`caido batch` CLI subcommand** - parallel HTTP through Caido Replay API. Four modes: `sweep` (same endpoint, N tokens), `fuzz` (same endpoint, N values), `ep` (N URLs, same auth), `file` (JSON batch spec). Drop-in replacement for `burp-batch` with identical interface.
- **Session pool** (`internal/replay/pool.go`) - manages N replay sessions for concurrent sends. Pre-creates sessions in parallel, acquire/release pattern with channel-based semaphore.
- **Batch engine** (`internal/replay/batch.go`) - shared by MCP tool and CLI. Handles session acquisition, CRLF normalization, host resolution, parallel polling.
- Auth mode support in CLI batch: `bearer` (default), `cookie:NAME`, `header:NAME` - matches `burp-batch` interface.

### Changed
- Upgraded sdk-go to v0.4.0 (`use_struct_references: false`) -- fixes 53 NON_NULL fields across generated types, removes manual GraphQL workarounds for `delete_findings`, `export_findings`, and `create_tamper_rule`.

### Fixed
- `caido_create_tamper_rule` -- nested oneof serialization for section, operation, matcher, and replacer fields now correct at all 4 levels of nesting.
- `caido_create_tamper_rule` -- `sources` field sent as `[]` (empty array) instead of omitted -- Caido API requires non-null.
- `caido_get_sitemap` -- null entries in sitemap response no longer cause a panic.
- `caido_run_workflow` -- Blob-encoded workflow output decoded correctly.
- `caido_list_environments` -- description field populated correctly.

## [1.4.0] - 2026-04-09

### Added
- **PAT authentication** - set `CAIDO_PAT` env var to skip OAuth device flow entirely (recommended for automation)
- **14 new MCP tools** (20 -> 34 total):
  - `caido_run_workflow` - execute active or convert workflows
  - `caido_toggle_workflow` - enable/disable automation workflows
  - `caido_list_tamper_rules` - list Match & Replace rule collections
  - `caido_create_tamper_rule` - create tamper rules with HTTPQL conditions
  - `caido_toggle_tamper_rule` - enable/disable tamper rules
  - `caido_delete_tamper_rule` - delete tamper rules
  - `caido_intercept_status` - get intercept status (PAUSED/RUNNING)
  - `caido_intercept_control` - pause or resume intercept
  - `caido_list_intercept_entries` - list queued intercept entries with HTTPQL filtering
  - `caido_forward_intercept` - forward intercepted request with optional modifications
  - `caido_drop_intercept` - drop intercepted request
  - `caido_list_environments` - list environments and variables
  - `caido_select_environment` - switch active environment
  - `caido_list_filters` - list saved HTTPQL filter presets
- Sensitive header redaction (Authorization, Cookie, Set-Cookie, API keys) in all tool output
- Input length validation on all string parameters
- Request ID batch cap (max 20 per call)
- Test coverage for header redaction

### Changed
- Bumped sdk-go to v0.3.0 (tamper rules SDK, workflow execution, WebSocket fix)
- Removed WebSocket endpoint workaround (fixed upstream in sdk-go)
- README rewritten with PAT auth as recommended setup, security section added

## [1.1.0] - 2026-03-06

### Added
- `send_request` returns response inline (status code, headers, body) - no extra tool calls needed
- Response body polling with 10s timeout and fallback to `get_replay_entry`
- `get_replay_entry` now supports `bodyLimit` and `bodyOffset` parameters
- Token auto-refresh mid-session via callback (no more expired token failures)
- Replay session reuse - single session per server lifetime with automatic fallback
- IPv6 host support (`[::1]:8080`)

### Changed
- `send_request` output now includes `requestId`, `entryId`, `statusCode`, `roundtripMs`, parsed `request`/`response`
- `get_replay_entry` defaults to 2KB body limit (matching `get_request`)
- `ParsedHTTPMessage` and `parseHTTPMessage` extracted to shared `http_utils.go`

### Removed
- Unused `urlEncode` function from send_request
- Unused `RequestSummary` struct from types
- `TaskID` field from send_request output (not useful to LLM callers)

## [1.0.0] - 2026-01-30

### Added
- Initial release
- OAuth authentication with automatic token refresh
- 14 MCP tools for Caido integration:
  - `caido_list_requests` - List proxied requests with HTTPQL filtering
  - `caido_get_request` - Get request details with field selection
  - `caido_send_request` - Send HTTP requests via Replay
  - `caido_list_replay_sessions` - List Replay sessions
  - `caido_get_replay_entry` - Get Replay entry details
  - `caido_list_automate_sessions` - List Automate fuzzing sessions
  - `caido_get_automate_session` - Get Automate session details
  - `caido_get_automate_entry` - Get fuzzing results
  - `caido_list_findings` - List security findings
  - `caido_create_finding` - Create new findings
  - `caido_get_sitemap` - Browse sitemap hierarchy
  - `caido_list_scopes` - List target scopes
  - `caido_create_scope` - Create new scopes
- Pre-built binaries for macOS, Linux, Windows (amd64/arm64)
