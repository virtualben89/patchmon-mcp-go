# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/). Release notes on GitHub are generated from this file.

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

[0.1.0]: https://github.com/virtualben89/patchmon-mcp-go/releases/tag/v0.1.0
