# Design: patchmon-mcp-go v0.1

## Goal
Let MCP clients read the patch state of a PatchMon installation, and optionally delete hosts, over stdio or HTTP with a bearer token.

## Decisions
- **Integration API only.** An API token (HTTP Basic, scopes `host:get` and `host:delete`) also works when PatchMon allows only SSO logins. Patch runs and host groups need a user session and are out of scope.
- **Go and the official go-sdk.** Static binary, scratch image, no runtime.
- **Few tools built around questions**, not one tool per endpoint. Sections of a host are one tool; the fleet summary and the package search are computed in the server.
- **Filters and paging happen in the server**, because the API has neither for hosts and packages.
- **Upstream JSON passes through** instead of being mapped to structs, so new PatchMon fields appear without a release. Known noise is removed.

## Structure
- `cmd/patchmon-mcp`: start, HTTP handler, authentication, health probes
- `internal/config`: environment variables, validated once, fail closed
- `internal/patchmon`: HTTP client, retries, error hints
- `internal/tools`: the tools
- `internal/fakepatchmon`: in-memory API for tests

## Failure behaviour
- GET is retried twice on 429, 502, 503, 504 and transport errors. DELETE is never retried; a 5xx or transport error is reported as "may have been deleted".
- Partial failures (one section, one host in a search) are part of the result, never hidden.
- Results above 512 KiB are refused with a hint to narrow the query.

## Tests
Unit tests against the fake, including all tools with null arguments and a schema portability check. `scripts/smoke.py` runs the binary against a real PatchMon over both transports.
