# patchmon-mcp-go

A [Model Context Protocol](https://modelcontextprotocol.io) server for [PatchMon](https://patchmon.net), written in Go with the official [go-sdk](https://github.com/modelcontextprotocol/go-sdk). Ask your AI agent which servers need security updates, which need a reboot, or where a package is installed.

One static binary, a small `FROM scratch` image, stdio and HTTP transports. Not affiliated with PatchMon.

## What it can and cannot do

It uses PatchMon's **Integration API** with an API token. That works with SSO-only installations, because no user login is involved.

| | |
|---|---|
| **Read** | hosts, updates, packages, system data, agent reports and jobs |
| **Write** | delete a host (off by default) |
| **Not possible** | install updates, trigger or approve patch runs, change host groups |

The last row is a limit of PatchMon's Integration API: those functions exist only for logged-in users, and API tokens have no scope for them.

## Tools

| Tool | Purpose |
|---|---|
| `get_patch_summary` | Overview: pending and security updates, reboots, silent agents |
| `list_hosts` | Hosts with update counts; filter by group, name, reboot, security updates, agent state |
| `get_host` | One host: info, stats, system, network, notes, integrations |
| `list_host_packages` | Packages of a host; filter by updates, security updates, name |
| `find_package` | Which hosts have a package, and in which version |
| `list_package_reports` | Newest reports of a host's agent |
| `get_agent_queue` | Job queue of a host's agent |
| `delete_host` | Delete a host from PatchMon; only registered when enabled |

Hosts can be given as UUID, friendly name or hostname. Only `delete_host` insists on the UUID plus the matching name.

## 1. Create an API token in PatchMon

1. In PatchMon's integration settings, create a token for the **API** integration.
2. Give it the scope `host: get`. Add `host: delete` only if you want `delete_host`.
3. Restrict it to the IP address of the machine that runs this server, and set an expiry date if you like.
4. Save the token key and the secret. The secret is shown only once.

## 2. Run it

### HTTP with Docker Compose

```bash
mkdir -p secrets
openssl rand -hex 24 > secrets/mcp_token        # bearer token for your MCP clients
printf '%s' 'TOKEN_KEY'    > secrets/patchmon_key
printf '%s' 'TOKEN_SECRET' > secrets/patchmon_secret
chmod 644 secrets/*                             # the container runs as UID 65532
chmod 700 secrets
```

Take [examples/docker-compose.yml](examples/docker-compose.yml), set `PATCHMON_URL` and run `docker compose up -d`. The endpoint is `http://127.0.0.1:8080/mcp`. Put a TLS reverse proxy in front before you expose it to a network.

If you run the binary without Docker and the proxy connects via `127.0.0.1`, set `MCP_ALLOWED_HOSTS` to the public host name (without port). Otherwise requests are refused with 403.

### stdio

Download a binary from the [releases](https://github.com/virtualben89/patchmon-mcp-go/releases), or use the image:

```bash
docker run -i --rm -e MCP_TRANSPORT=stdio -e PATCHMON_URL -e PATCHMON_TOKEN_KEY -e PATCHMON_TOKEN_SECRET \
  ghcr.io/virtualben89/patchmon-mcp-go:latest
```

## 3. Connect your client

**Claude Code**

```bash
claude mcp add --transport http patchmon https://mcp.example.com/mcp --header "Authorization: Bearer $MCP_TOKEN"
```

**Cursor** (`~/.cursor/mcp.json`)

```json
{
  "mcpServers": {
    "patchmon": {
      "url": "https://mcp.example.com/mcp",
      "headers": { "Authorization": "Bearer <MCP_AUTH_TOKEN>" }
    }
  }
}
```

**VS Code** (`.vscode/mcp.json`)

```json
{
  "servers": {
    "patchmon": {
      "type": "http",
      "url": "https://mcp.example.com/mcp",
      "headers": { "Authorization": "Bearer <MCP_AUTH_TOKEN>" }
    }
  }
}
```

**Claude Desktop** and other stdio clients

```json
{
  "mcpServers": {
    "patchmon": {
      "command": "/path/to/patchmon-mcp",
      "env": {
        "PATCHMON_URL": "https://patchmon.example.com",
        "PATCHMON_TOKEN_KEY": "<key>",
        "PATCHMON_TOKEN_SECRET": "<secret>"
      }
    }
  }
}
```

**Hermes Agent** (`config.yaml`)

```yaml
mcp_servers:
  patchmon:
    url: https://mcp.example.com/mcp
    headers:
      Authorization: "Bearer <MCP_AUTH_TOKEN>"
```

## Configuration

Environment variables only. Those marked with * also exist as `NAME_FILE`, which reads the value from a file.

| Variable | Default | Description |
|---|---|---|
| `PATCHMON_URL` | required | Address of PatchMon, e.g. `https://patchmon.example.com` |
| `PATCHMON_TOKEN_KEY` * | required | Key of the API token |
| `PATCHMON_TOKEN_SECRET` * | required | Secret of the API token |
| `PATCHMON_READ_ONLY` | `true` | Must be `false` to allow deletion |
| `PATCHMON_ALLOW_DELETE` | `false` | Registers `delete_host` |
| `PATCHMON_DRY_RUN` | `false` | `delete_host` only reports what it would delete |
| `PATCHMON_TIMEOUT` | `30s` | Timeout per request |
| `PATCHMON_CA_FILE` | | PEM file with an additional CA |
| `PATCHMON_INSECURE_SKIP_VERIFY` | `false` | Disables TLS verification; prefer `PATCHMON_CA_FILE` |
| `MCP_TRANSPORT` | `stdio` (image: `http`) | `stdio` or `http` |
| `MCP_AUTH_TOKEN` * | required for http | Bearer token, at least 16 characters; several separated by commas for rotation |
| `MCP_HTTP_ADDR` | `:8080` | Listen address |
| `MCP_HTTP_PATH` | `/mcp` | Streamable HTTP path |
| `MCP_HTTP_ENABLE_SSE` | `true` | Legacy SSE transport on `/sse` |
| `MCP_HTTP_STATELESS` | `false` | No sessions |
| `MCP_HTTP_JSON_RESPONSE` | `false` | Plain JSON instead of event streams |
| `MCP_HTTP_SESSION_TIMEOUT` | `30m` | Idle sessions are closed after this time |
| `MCP_ALLOW_NO_AUTH` | `false` | HTTP without a token; loopback address only, never with deletion |
| `MCP_ALLOWED_HOSTS` | | When set, only these `Host` headers and loopback are accepted |
| `LOG_LEVEL`, `LOG_FORMAT` | `info`, `text` | Logs go to stderr; format `text` or `json` |

`GET /healthz` (process is up) and `GET /readyz` (PatchMon accepts the token) need no authentication.

## Security

- **Read-only by default.** Deletion needs two switches here and the scope `host:delete` in PatchMon. Contradictory or unreadable settings stop the start.
- **Deletion is checked and sent once.** The expected name must match the live host and no other host may share it. If the outcome is unclear, the tool says so and does not retry.
- **Credentials stay put.** Redirects are not followed, and tokens appear neither in logs nor in error messages.
- **Everyone with the bearer token sees everything the API token sees.** An HTTP session is bound to the token that opened it.
- **Data from hosts is untrusted.** Notes, package descriptions and job output can contain text that tries to instruct the model. The server tells clients to treat it as data, but that is no guarantee, so keep the client's confirmation prompt for `delete_host` enabled.
- Use `https` for `PATCHMON_URL`. With `http` the API token crosses the network unencrypted, and the server logs a warning.

Images and binaries carry build provenance: `gh attestation verify oci://ghcr.io/virtualben89/patchmon-mcp-go:latest --owner virtualben89`

## Good to know

- Tested with PatchMon 2.1.8.
- PatchMon ignores unknown group names. The tools add a warning when a requested group has no hosts.
- `find_package` sends one request per host, because PatchMon has no package search for API tokens.

## Development

```bash
go test -race ./...
go build -o bin/patchmon-mcp ./cmd/patchmon-mcp
python3 scripts/smoke.py bin/patchmon-mcp --env-file test.env   # real PatchMon test instance
```

Design: [docs/superpowers/specs](docs/superpowers/specs/2027-01-01-patchmon-mcp-go-design.md). License: [MIT](LICENSE).
