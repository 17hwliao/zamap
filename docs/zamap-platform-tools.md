# Zamap platform tools

The running standalone gateway exposes authenticated `POST /mcp` JSON-RPC
(`initialize`, `ping`, `tools/list`, `tools/call`). Initialize advertises MCP
`2024-11-05`. Notifications return HTTP 202 without executing tools. Use a Zamap
client key in `Authorization: Bearer ...`, as for the model API.

Tools: `web_search`, `web_fetch`, `generate_image`, `memory_save`,
`memory_search`, `memory_delete`. `tools/list` returns their JSON schemas.
Memories are deliberately shared among authenticated agents; they are stored
in `catalog.db`, included in encrypted backups, and never included in telemetry.

## Configure search and images

All admin routes use the existing admin login cookie and, for mutations, the
`X-CSRF-Token` returned by `POST /admin/session`. No new auth bypass is added.

`PUT /admin/tools/config`:

```json
{"sources":[{"kind":"tavily","keys":["key-one","key-two"],"strategy":"rotate"}]}
```

Sources are tried in array order. Supported kinds are `tavily`, `brave`, `exa`,
`firecrawl`, `jina`, `searxng`, `custom`. The first five have default endpoints;
`searxng` and `custom` require an exact `endpoint`. SearXNG endpoints normally
end in `/search`. Keys support `rotate` and `order` (default). Authentication,
rate limit, server and connection failures cool down the affected key for one
minute before falling back to another key/source. Search has an overall 20s
deadline and bounded responses. Custom JSON endpoints accept POST
`{"query":"..."}` with Bearer authentication and return
`{"results":[{"title":"...","url":"...","content":"..."}]}`.

Search keys are encrypted through the local keyring. GET returns masks;
replace source configuration with actual keys when changing it.

`web_fetch` has a 10s deadline, 1 MiB body limit and at most three redirects.
It rejects private/local/metadata addresses, validates every DNS answer, and
dials a validated IP directly with proxies disabled. Every redirect and dial
is revalidated. There is no administrator switch to disable this protection.

`generate_image` takes a configured, enabled public model ID, `prompt`, and
optional `size`, `n` (1–4), `response_format`. It honors the calling key's model
allowlist. It uses that model's OpenAI-compatible provider and encrypted
credential, calls `/images/generations`, and returns `url` or `b64_json` results.

## Memory, prices and estimated bills

`/admin/memory` supports GET (`q`, `project`, `agent` filters), POST/PUT (save
or update by ID), DELETE (`id` query parameter). Search matches literal
keywords, including tags. Empty and oversized content is rejected.

`GET /admin/prices` returns the bundled reference price catalogue plus SQLite
overrides, in USD or CNY per million tokens. PUT saves one override:

```json
{"model":"my-model","currency":"USD","input":1,"output":2,"cache_read":0.1,"cache_write":1.25}
```

`GET /admin/bills?group_by=key|provider|model|all` aggregates persisted request
usage with separate input, output, cache read and cache write token counters.
Custom public-alias prices take precedence over upstream-model prices. Unknown
models are counted in `unpriced_requests`, rather than silently classified as
free. Prices apply at query time, so changing an override reprices history.

These are estimates, not provider invoices. The bundled catalogue is a
reference snapshot, not an automatically refreshed price feed. It assumes
standard text inference and short-context tiers. It excludes image generation,
search fees, batch/priority/long-context tiers, cache storage duration, taxes
and negotiated discounts. USD/CNY conversion is explicitly fixed at 7.2;
native-currency overrides allow local contract prices. Check current provider
pricing before using estimates for accounting:

- [OpenAI pricing](https://platform.openai.com/pricing/)
- [Anthropic pricing](https://claude.com/pricing)
- [Gemini pricing](https://ai.google.dev/gemini-api/docs/pricing)
- [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing/)

## OTLP

`PUT /admin/otlp` accepts `{"enabled":true,"endpoint":"http://collector:4318",
"timeout_ms":2000}`. GET returns configuration. Default is disabled. The
exporter posts OTLP/HTTP JSON to `/v1/metrics` and `/v1/traces`, with a bounded
256-event queue and batches of 32 or 250ms. Enqueue never waits for network I/O;
collector failures/timeouts do not fail gateway requests. Payloads contain
model/provider identifiers, result, timing and token counts, with no prompts,
memory, URLs, client keys or credentials. Traces are locally generated spans;
there is no distributed trace-context propagation in this exporter.

## Encrypted WebDAV / S3 synchronization

`PUT /admin/sync/config` accepts one of:

```json
{"backend":"webdav","endpoint":"https://dav.example/backups","username":"user","password":"secret","name":"zamap.zmb"}
```

```json
{"backend":"s3","endpoint":"https://s3.example","bucket":"backups","region":"us-east-1","access_key":"access","secret_key":"secret","name":"zamap.zmb"}
```

S3 supports an optional `session_token`, path-style S3-compatible endpoints,
and standard-library AWS Signature V4. WebDAV supports Basic authentication
with PUT/GET/HEAD. Configure an existing WebDAV collection or S3 bucket.
Use HTTPS for remote backends. GET masks all secrets; sending the mask on PUT
preserves the existing value. Credentials are persisted as authenticated
keyring ciphertext, never plaintext JSON.

POST `/admin/sync/push` or `/admin/sync/pull` takes
`{"passphrase":"your archive passphrase"}`. The passphrase is request-only and
is never persisted. Push transfers a consistent `.zmb` AES-256-GCM archive;
the backend receives ciphertext. Pull authenticates the archive and every
manifest hash before a transactional import. It imports providers, rekeys
provider credentials, models, routing groups, privacy/middleware settings,
prices, shared memories and search configuration. Existing portable rows are
replaced. Local client/admin authentication, usage/audit history, library file
bindings and sync/OTLP destinations stay local. Provider and search secrets
are encrypted again with the destination machine's existing master key.

## CLI

These commands connect to an already running gateway. They do not open or
lock its database. Keep flags before positional arguments:

```text
zamap search --url http://127.0.0.1:18080 your query
zamap tool memory_search '{"query":"project fact"}'
zamap sync push --admin-url http://127.0.0.1:18081
zamap sync pull --admin-url http://127.0.0.1:18081
```

`ZAMAP_API_KEY` supplies the data key; `ZAMAP_ADMIN_TOKEN` supplies an admin
token when explicit login is configured; `ZAMAP_BACKUP_PASSPHRASE` supplies
the sync passphrase. `--key-env`, `--admin-token-env`, `--passphrase-env` select
alternative variable names. Tool failures return a nonzero CLI exit code.

## WSL and session metadata

Windows agent enumeration starts WSL discovery in the background. Initial
results may omit WSL until the background refresh completes. Subsequent
enumerations use memory-cached results, refreshed after five minutes. One
shared three-second context covers WSL distribution enumeration, home/route
lookup and configuration probes. UNC discovery never performs synchronous
filesystem I/O on the List path. Failed probes silently omit unavailable
instances. Linux config probes reject symlinks and oversized files.

The four primary agent types appear as `wsl:<distro>:<agent>`. Gateway loopback
URLs are mapped to the Windows host route obtained in WSL. NAT mode needs a
reachable Windows data listener (the existing explicit LAN option); discovery
does not alter listener security or firewall settings. Missing host routing
fails configuration changes with `wsl_gateway_unavailable`. Codex gets a Linux
catalog path; backups use Windows-safe directory names and support rollback.

The read-only session index additionally supports Pi JSONL metadata,
Cline task-history metadata (VS Code/Insiders/VSCodium/Cursor roots), and Goose
SQLite session metadata. It never persists conversation bodies. Names are
redacted/truncated; reparse/symlink roots and files are rejected. Known model
and token counts get `estimated_usd` / `estimated_cny`, using the same price
overrides. Goose uses immutable read-only SQLite to prevent source-side WAL/SHM
creation; an existing nonempty WAL sets `partial` because the main-file view
can omit uncheckpointed sessions. Unknown model prices leave estimate fields
absent. Source-format changes may require parser updates; the current formats
were checked against [Pi session-manager](https://github.com/badlogic/pi-mono/blob/main/packages/coding-agent/src/core/session-manager.ts)
and [Goose session-manager](https://github.com/block/goose/blob/main/crates/goose/src/session/session_manager.rs).

All automated tests use fixtures and loopback HTTP collectors/providers.
There are no new Go module dependencies and no desktop/TUI or UI changes.
