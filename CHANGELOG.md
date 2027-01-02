# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/). Release notes on GitHub are generated from this file.

## [0.2.0] - 2027-01-02

Dependency update. No changes to tools, configuration or behaviour, and no breaking changes.

### Security
- `golang.org/x/sys` 0.41.0 -> 0.51.0 removes
  [CVE-2026-39824 / GO-2026-5024](https://pkg.go.dev/vuln/GO-2026-5024), an integer overflow in
  `NewNTUnicodeString` (severity low, Windows only). **v0.1.0 was not exploitable through it:**
  govulncheck shows that this server never calls the affected function. Image scanners report the
  module anyway, and updating it clears that finding.
- No other known vulnerabilities were found by govulncheck and Trivy, and gosec reports no issues.

### Changed
- Indirect dependencies: `golang.org/x/oauth2` 0.35.0 -> 0.38.0, `golang.org/x/sync` 0.20.0 -> 0.25.0,
  `golang.org/x/time` 0.15.0 -> 0.16.0, `github.com/segmentio/asm` 1.1.3 -> 1.2.1.
- CI uses govulncheck 1.11.0.
- The Compose example uses the image tag `0.2`.

### Unchanged, already current
- MCP Go SDK 1.9.1, Go 1.27.5, the Go base image and all GitHub Actions.

### Verification
- Unit tests with the race detector, vet and staticcheck, plus the image smoke test in CI.
- The end-to-end test against a real PatchMon was last run for v0.1.0 and not repeated, because no
  server code changed.

## [0.1.0] - 2027-01-01

First release: an MCP server for PatchMon's Integration API.

### Added
- Read tools: `get_patch_summary`, `list_hosts`, `get_host`, `list_host_packages`, `find_package`,
  `list_package_reports`, `get_agent_queue`.
- `delete_host`, off by default. It needs the host's UUID and matching name and supports a dry run.
- Transports: stdio, Streamable HTTP (`/mcp`) and legacy SSE (`/sse`), with bearer tokens for HTTP.
- `FROM scratch` image for amd64 and arm64, binaries for Linux, macOS and Windows, all with build provenance.

### Known limits
- Installing updates, patch runs and host group changes are not possible: PatchMon offers them only to
  logged-in users, not to API tokens.

[0.2.0]: https://github.com/virtualben89/patchmon-mcp-go/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/virtualben89/patchmon-mcp-go/releases/tag/v0.1.0
