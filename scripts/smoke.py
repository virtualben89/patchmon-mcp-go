#!/usr/bin/env python3
"""End-to-end check of a patchmon-mcp binary against a real PatchMon TEST instance, over stdio and HTTP.

  python3 scripts/smoke.py ./bin/patchmon-mcp --env-file test.env
  python3 scripts/smoke.py ./bin/patchmon-mcp --env-file test.env --delete throwaway

The env file needs PATCHMON_URL, PATCHMON_TOKEN_KEY and PATCHMON_TOKEN_SECRET (scope host:get).
Optional extra tokens, each as <NAME>_KEY and <NAME>_SECRET, enable more checks:
NOSCOPE_TOKEN, EXPIRED_TOKEN, OTHERIP_TOKEN and DELETE_TOKEN (host:get + host:delete).
--delete NAME permanently deletes that host and needs DELETE_TOKEN. Never use it on production.
"""
import argparse
import http.client
import json
import os
import secrets
import socket
import subprocess
import sys
import time

ap = argparse.ArgumentParser()
ap.add_argument("binary")
ap.add_argument("--env-file", required=True)
ap.add_argument("--delete", metavar="NAME")
args = ap.parse_args()

conf = {}
for line in open(os.path.expanduser(args.env_file), encoding="utf-8"):
    if "=" in line and not line.startswith("#"):
        k, v = line.strip().split("=", 1)
        conf[k] = v
failures = []


def check(label, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + label + ("" if ok else "  -> " + str(detail)[:400]))
    if not ok:
        failures.append(label)


def server_env(token="PATCHMON_TOKEN", **extra):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("PATCHMON_", "MCP_"))}
    env.update(PATCHMON_URL=conf["PATCHMON_URL"], PATCHMON_TOKEN_KEY=conf[token + "_KEY"],
               PATCHMON_TOKEN_SECRET=conf[token + "_SECRET"], **extra)
    return env


class Session:
    """Common MCP calls; subclasses implement send()."""
    n = 0

    def rpc(self, method, params=None):
        self.n += 1
        return self.send({"jsonrpc": "2.0", "id": self.n, "method": method, "params": params or {}})

    def start(self):
        r = self.rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                                    "clientInfo": {"name": "smoke", "version": "1"}})
        self.send({"jsonrpc": "2.0", "method": "notifications/initialized"})
        return r["result"]

    def tools(self):
        return [t["name"] for t in self.rpc("tools/list")["result"]["tools"]]

    def call(self, tool, **arguments):
        """Returns (is_error, decoded JSON or text)."""
        r = self.rpc("tools/call", {"name": tool, "arguments": arguments})
        if "error" in r:
            return True, json.dumps(r["error"])
        text = r["result"]["content"][0]["text"]
        if r["result"].get("isError"):
            return True, text
        return False, json.loads(text)


class Stdio(Session):
    def __init__(self, env):
        self.p = subprocess.Popen([args.binary], env=env, text=True, bufsize=1, stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)

    def send(self, msg):
        self.p.stdin.write(json.dumps(msg) + "\n")
        if "id" not in msg:
            return None
        while True:
            line = self.p.stdout.readline()
            if not line:
                raise SystemExit("server exited")
            r = json.loads(line)  # also proves that stdout carries only JSON-RPC
            if r.get("id") == msg["id"]:
                return r

    def close(self):
        self.p.stdin.close()
        return self.p.wait(10)


class Http(Session):
    session = None

    def __init__(self, port, token):
        self.port, self.token = port, token

    def raw(self, method, path, body=None, token=None):
        c = http.client.HTTPConnection("127.0.0.1", self.port, timeout=60)
        h = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
        if token:
            h["Authorization"] = "Bearer " + token
        if self.session:
            h["Mcp-Session-Id"] = self.session
        c.request(method, path, body, h)
        r = c.getresponse()
        self.session = r.getheader("Mcp-Session-Id") or self.session
        return r.status, r.read().decode()

    def send(self, msg):
        status, body = self.raw("POST", "/mcp", json.dumps(msg), self.token)
        if "id" not in msg:
            return None
        if status != 200:
            raise SystemExit(f"HTTP {status}: {body[:200]}")
        for line in body.splitlines():
            if line.startswith("data:") and line[5:].strip():
                r = json.loads(line[5:])
                if r.get("id") == msg["id"]:
                    return r
        return json.loads(body)


def reads(s, label):
    info = s.start()
    check(label + " initialize", info["serverInfo"]["name"] == "patchmon-mcp", info)
    names = s.tools()
    check(label + " read-only tool set", len(names) == 7 and "delete_host" not in names, names)

    err, out = s.call("list_hosts")
    check(label + " list_hosts", not err and out["total"] >= 2, out)
    hosts = out["hosts"]
    full = [h for h in hosts if h.get("total_packages")]
    check(label + " hosts carry stats", bool(full), hosts)
    h = full[0]
    err, out = s.call("list_hosts", limit=1)
    check(label + " paging", not err and len(out["hosts"]) == 1 and out["next_offset"] == 1, out)
    err, out = s.call("list_hosts", group="No Such Group")
    check(label + " unknown group warns", not err and out["total"] == 0 and out.get("warnings"), out)
    group = next((g["name"] for x in hosts for g in x.get("host_groups") or []), None)
    if group:
        err, out = s.call("list_hosts", group=group)
        check(label + " group filter", not err and out["total"] >= 1 and "warnings" not in out, out)
    err, out = s.call("list_hosts", has_security_updates=True)
    check(label + " security filter", not err and all(x["security_updates_count"] > 0 for x in out["hosts"]), out)

    err, out = s.call("get_host", host=h["friendly_name"],
                      sections=["info", "stats", "system", "network", "notes", "integrations"])
    check(label + " get_host by name, all sections", not err and out["id"] == h["id"] and "errors" not in out and len(out) == 7, out)
    err, out = s.call("get_host", host="no-such-host")
    check(label + " get_host unknown", err and "list_hosts" in out, out)
    err, out = s.call("get_host", host="00000000-0000-4000-8000-000000000000")
    check(label + " get_host unknown UUID", err and "404" in out, out)
    err, out = s.call("list_package_reports", host="00000000-0000-4000-8000-000000000000")
    check(label + " reports of unknown UUID", err and "404" in out, out)

    err, out = s.call("list_host_packages", host=h["id"], limit=5)
    check(label + " list_host_packages", not err and out["total"] == h["total_packages"] and len(out["packages"]) == 5, out)
    err, out = s.call("list_host_packages", host=h["id"], updates_only=True)
    check(label + " updates_only matches host stats", not err and out["total"] == h["updates_count"], out)
    err, out = s.call("list_host_packages", host=h["id"], security_only=True)
    check(label + " security_only matches host stats", not err and out["total"] == h["security_updates_count"], out)
    err, out = s.call("list_package_reports", host=h["id"], limit=1)
    check(label + " list_package_reports", not err and len(out["reports"]) == 1, out)
    err, out = s.call("get_agent_queue", host=h["id"])
    check(label + " get_agent_queue", not err and "queue_status" in out, out)
    err, out = s.call("get_patch_summary")
    check(label + " get_patch_summary", not err and out["updates"] == sum(x["updates_count"] for x in hosts), out)
    err, out = s.call("find_package", name="tar", exact=True)
    check(label + " find_package", not err and out["matches_total"] >= len(full) and "incomplete" not in out, out)
    err, out = s.call("find_package", name="no-such-package-xyz")
    check(label + " find_package without match", not err and out["matches"] == [], out)


s = Stdio(server_env())
reads(s, "stdio")
check("stdio clean exit", s.close() == 0)

for name, want in (("NOSCOPE_TOKEN", "host:get"), ("EXPIRED_TOKEN", "expired"), ("OTHERIP_TOKEN", "allowlist")):
    if name + "_KEY" in conf:
        s = Stdio(server_env(name))
        s.start()
        err, out = s.call("list_hosts")
        check(f"{name}: helpful error", err and want in out and conf[name + "_SECRET"] not in out, out)
        s.close()

with socket.socket() as sock:
    sock.bind(("127.0.0.1", 0))
    port = sock.getsockname()[1]
bearer, second = secrets.token_hex(24), secrets.token_hex(24)
env = server_env(MCP_TRANSPORT="http", MCP_HTTP_ADDR=f"127.0.0.1:{port}", MCP_AUTH_TOKEN=f"{bearer},{second}")
srv = subprocess.Popen([args.binary], env=env, stderr=subprocess.PIPE, text=True)
try:
    s = Http(port, bearer)
    for _ in range(50):
        try:
            if s.raw("GET", "/healthz")[0] == 200:
                break
        except OSError:
            time.sleep(0.1)
    check("http readyz", s.raw("GET", "/readyz")[0] == 200)
    check("http healthcheck command", subprocess.run([args.binary, "healthcheck"], env=env).returncode == 0)
    check("http without token is 401", s.raw("POST", "/mcp", "{}")[0] == 401)
    check("http with wrong token is 401", s.raw("POST", "/mcp", "{}", "x" * 48)[0] == 401)
    check("sse without token is 401", s.raw("GET", "/sse")[0] == 401)
    reads(s, "http")
    ping = json.dumps({"jsonrpc": "2.0", "id": 999, "method": "ping"})
    check("http session is bound to its token", s.raw("POST", "/mcp", ping, second)[0] == 403)
finally:
    srv.terminate()
    log = srv.communicate(timeout=15)[1]
check("http clean shutdown", srv.returncode == 0, log)
check("no secrets in the log", not any(x in log for x in (bearer, second, conf["PATCHMON_TOKEN_SECRET"])))

if args.delete:
    write = {"PATCHMON_READ_ONLY": "false", "PATCHMON_ALLOW_DELETE": "true"}
    s = Stdio(server_env(**write))
    s.start()
    err, out = s.call("list_hosts", search=args.delete)
    target = next(h for h in out["hosts"] if h["friendly_name"] == args.delete)
    err, out = s.call("delete_host", id=target["id"], expected_name=args.delete)
    check("delete without scope is refused", err and "host:delete" in out, out)
    s.close()
    s = Stdio(server_env("DELETE_TOKEN", PATCHMON_DRY_RUN="true", **write))
    s.start()
    err, out = s.call("delete_host", id=target["id"], expected_name=args.delete)
    check("delete dry run", not err and out["dry_run"], out)
    s.close()
    s = Stdio(server_env("DELETE_TOKEN", **write))
    s.start()
    err, out = s.call("delete_host", id=target["id"], expected_name="wrong-name")
    check("delete with wrong name is refused", err and "nothing was deleted" in out, out)
    err, out = s.call("get_host", host=target["id"], sections=["info"])
    check("host still exists", not err, out)
    err, out = s.call("delete_host", id=target["id"], expected_name=args.delete)
    check("delete", not err and out["deleted"]["id"] == target["id"], out)
    err, out = s.call("get_host", host=target["id"], sections=["info"])
    check("host is gone", err and "404" in out, out)
    s.close()

print(f"{len(failures)} failed" if failures else "all checks passed")
sys.exit(bool(failures))
